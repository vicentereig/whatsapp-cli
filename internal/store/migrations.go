package store

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"
)

// New side tables and indexes use one canonical CREATE statement each.
// SQLite stores these statements in sqlite_schema. Keep them immutable,
// with a plain CREATE TABLE/INDEX prefix and no IF NOT EXISTS.
type archiveMigration struct {
	apply func(context.Context, *sql.Conn) error
	ddl   []string
}

// Append only. Entry i upgrades user_version i to i+1. Return a fresh list
// so a caller cannot change the migrations used by another opener.
func archiveMigrations() []archiveMigration {
	return []archiveMigration{
		{apply: adoptLegacyArchive}, // v1
		{ddl: []string{ // v2
			`CREATE TABLE message_details (
				id TEXT NOT NULL, chat_jid TEXT NOT NULL,
				kind TEXT NOT NULL CHECK (kind IN ('event','poll','text')),
				revision_us INTEGER NOT NULL, source_id TEXT NOT NULL,
				start_us INTEGER, canceled BOOLEAN,
				details TEXT NOT NULL, revisions TEXT NOT NULL,
				PRIMARY KEY (id, chat_jid),
				FOREIGN KEY (id, chat_jid) REFERENCES messages(id, chat_jid) ON DELETE CASCADE
			)`,
			`CREATE INDEX details_by_start ON message_details(kind, start_us, id, chat_jid)`,
			`CREATE INDEX details_by_chat ON message_details(chat_jid, kind, start_us, id)`,
			// A patch can arrive before its target. Keep only the merged
			// normalized fields, without inventing a sender or sent time.
			`CREATE TABLE pending_edits (
				id TEXT NOT NULL, chat_jid TEXT NOT NULL, patch TEXT NOT NULL,
				PRIMARY KEY (id, chat_jid)
			)`,
		}},
		{ddl: []string{ // v3
			// Only the latest response per participant is needed. Keep the
			// public aggregate separate from private replay state.
			`CREATE TABLE response_state (
				id TEXT NOT NULL, chat_jid TEXT NOT NULL,
				state TEXT NOT NULL, summary TEXT NOT NULL,
				PRIMARY KEY (id, chat_jid),
				FOREIGN KEY (id, chat_jid) REFERENCES message_details(id, chat_jid)
					ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED
			)`,
			`CREATE TABLE pending_responses (
				id TEXT NOT NULL, chat_jid TEXT NOT NULL,
				kind TEXT NOT NULL CHECK (kind IN ('event','poll')), state TEXT NOT NULL,
				PRIMARY KEY (id, chat_jid, kind)
			)`,
		}},
	}
}

func archiveVersion(ctx context.Context, conn *sql.Conn, latest int) (int, error) {
	var v int
	if err := conn.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v); err != nil {
		return 0, fmt.Errorf("read schema version: %w", err)
	}
	if v < 0 || v > latest {
		return 0, fmt.Errorf("unsupported schema version %d (latest supported is %d)", v, latest)
	}
	return v, nil
}

func migrateArchive(db *sql.DB, steps []archiveMigration) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()

	v, err := archiveVersion(ctx, conn, len(steps))
	if err != nil {
		return err
	}
	if v == len(steps) {
		return checkArchiveSchema(ctx, conn, steps[:v])
	}

	// Reserve the writer before deciding which migrations to run. Another
	// process may have upgraded the database since the read above.
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return fmt.Errorf("begin schema upgrade: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			// A busy COMMIT leaves the transaction open. The startup context
			// may already have expired when we need to release the lock.
			conn.ExecContext(context.Background(), "ROLLBACK")
		}
	}()
	v, err = archiveVersion(ctx, conn, len(steps))
	if err != nil {
		return err
	}
	if v > 0 {
		if err := checkArchiveSchema(ctx, conn, steps[:v]); err != nil {
			return err
		}
	}
	for i := v; i < len(steps); i++ {
		if apply := steps[i].apply; apply != nil {
			if err := apply(ctx, conn); err != nil {
				return fmt.Errorf("migrate schema to v%d: %w", i+1, err)
			}
		}
		for _, stmt := range steps[i].ddl {
			if _, err := conn.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("create schema v%d: %w", i+1, err)
			}
		}
		if err := checkArchiveSchema(ctx, conn, steps[:i+1]); err != nil {
			return fmt.Errorf("validate schema v%d: %w", i+1, err)
		}
		if _, err := conn.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", i+1)); err != nil {
			return fmt.Errorf("record schema v%d: %w", i+1, err)
		}
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return fmt.Errorf("commit schema upgrade: %w", err)
	}
	committed = true
	if v < len(steps) {
		fmt.Fprintf(os.Stderr, "messages.db schema upgraded from v%d to v%d\n", v, len(steps))
	}
	return nil
}

// The historical CREATE statements have none of these clauses. SQLite's
// table and index pragmas omit checks, conflict policies, column collations
// and foreign key deferral, all of which can change subsequent writes.
var nonLegacyClause = regexp.MustCompile(`(?i)\b(CHECK|CONFLICT|COLLATE|DEFERRABLE|MATCH|WITHOUT|STRICT)\b`)

// Validate the declared version before accepting writes or running a later
// migration. Legacy tables have several valid column orders, so inspect
// them structurally. Only accept additional objects created by our steps.
func checkArchiveSchema(ctx context.Context, conn *sql.Conn, steps []archiveMigration) error {
	expected := make(map[string]bool)
	for _, step := range steps {
		for _, stmt := range step.ddl {
			expected[strings.TrimSuffix(strings.TrimSpace(stmt), ";")] = true
		}
	}
	rows, err := conn.QueryContext(ctx, `SELECT type, name, sql FROM sqlite_schema WHERE name NOT GLOB 'sqlite_*'`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var kind, name, ddl string
		if err := rows.Scan(&kind, &name, &ddl); err != nil {
			return err
		}
		if kind == "table" && (name == "chats" || name == "messages") {
			if nonLegacyClause.MatchString(ddl) {
				return fmt.Errorf("incompatible archive declaration in %s", name)
			}
			continue
		}
		if !expected[ddl] {
			return fmt.Errorf("unexpected or incompatible archive object %q", name)
		}
		delete(expected, ddl)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(expected) != 0 {
		return fmt.Errorf("missing archive objects for schema v%d", len(steps))
	}
	return checkArchiveTables(ctx, conn, len(steps))
}

func adoptLegacyArchive(ctx context.Context, conn *sql.Conn) error {
	var objects, tables int
	err := conn.QueryRowContext(ctx, `
		SELECT count(*), count(*) FILTER (WHERE type='table' AND name IN ('chats','messages'))
		FROM sqlite_schema WHERE name NOT GLOB 'sqlite_*'`).Scan(&objects, &tables)
	if err != nil {
		return err
	}
	if objects == 0 {
		_, err := conn.ExecContext(ctx, `
			CREATE TABLE chats (
				jid TEXT PRIMARY KEY, name TEXT, last_message_time TIMESTAMP
			);
			CREATE TABLE messages (
				id TEXT, chat_jid TEXT, sender TEXT, content TEXT,
				timestamp TIMESTAMP, is_from_me BOOLEAN,
				media_type TEXT, filename TEXT, url TEXT, direct_path TEXT,
				mime_type TEXT, media_key BLOB, file_sha256 BLOB,
				file_enc_sha256 BLOB, file_length INTEGER,
				local_path TEXT, downloaded_at TIMESTAMP,
				PRIMARY KEY (id, chat_jid),
				FOREIGN KEY (chat_jid) REFERENCES chats(jid)
			);`)
		return err
	}
	if tables != 2 || objects != tables {
		return fmt.Errorf("unrecognized legacy archive schema")
	}
	return checkArchiveTables(ctx, conn, 0)
}

// Only the unversioned schema may lack the four media download columns.
// Check the complete table layout and both keys before making any repairs.
func checkArchiveTables(ctx context.Context, conn *sql.Conn, version int) error {
	type column struct {
		name, kind string
		pk         int
		optional   bool
	}
	chats := []column{
		{"jid", "TEXT", 1, false}, {"name", "TEXT", 0, false},
		{"last_message_time", "TIMESTAMP", 0, false},
	}
	messages := []column{
		{"id", "TEXT", 1, false}, {"chat_jid", "TEXT", 2, false},
		{"sender", "TEXT", 0, false}, {"content", "TEXT", 0, false},
		{"timestamp", "TIMESTAMP", 0, false}, {"is_from_me", "BOOLEAN", 0, false},
		{"media_type", "TEXT", 0, false}, {"filename", "TEXT", 0, false},
		{"url", "TEXT", 0, false}, {"media_key", "BLOB", 0, false},
		{"file_sha256", "BLOB", 0, false}, {"file_enc_sha256", "BLOB", 0, false},
		{"file_length", "INTEGER", 0, false},
		{"direct_path", "TEXT", 0, true}, {"mime_type", "TEXT", 0, true},
		{"local_path", "TEXT", 0, true}, {"downloaded_at", "TIMESTAMP", 0, true},
	}
	var missing []column
	for table, want := range map[string][]column{"chats": chats, "messages": messages} {
		// table_xinfo omits collations and additional UNIQUE constraints.
		// Either can collapse distinct WhatsApp IDs during an upsert.
		var validKey bool
		if err := conn.QueryRowContext(ctx, `
            SELECT count(*) = 1 AND count(*) FILTER (WHERE origin='pk'
                AND NOT EXISTS (SELECT 1 FROM pragma_index_xinfo(idx.name)
                                WHERE "key" AND coll != 'BINARY' COLLATE NOCASE)) = 1
            FROM pragma_index_list(?) AS idx WHERE "unique"`, table).Scan(&validKey); err != nil {
			return err
		}
		if !validKey {
			return fmt.Errorf("incompatible archive key in %s", table)
		}
		rows, err := conn.QueryContext(ctx, `
			SELECT name,type,pk,"notnull",dflt_value,hidden FROM pragma_table_xinfo(?)`, table)
		if err != nil {
			return err
		}
		defer rows.Close()
		expected := make(map[string]column, len(want))
		for _, c := range want {
			expected[c.name] = c
		}
		for rows.Next() {
			var c column
			var notNull, hidden int
			var def sql.NullString
			if err := rows.Scan(&c.name, &c.kind, &c.pk, &notNull, &def, &hidden); err != nil {
				return err
			}
			spec, ok := expected[c.name]
			if !ok {
				return fmt.Errorf("unexpected column in %s", table)
			}
			if notNull != 0 || hidden != 0 || def.Valid || !strings.EqualFold(c.kind, spec.kind) || c.pk != spec.pk {
				return fmt.Errorf("incompatible column %s.%s", table, spec.name)
			}
			delete(expected, c.name)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, c := range want {
			if _, absent := expected[c.name]; !absent {
				continue
			}
			if version != 0 || !c.optional {
				return fmt.Errorf("missing column %s.%s", table, c.name)
			}
			missing = append(missing, c)
		}
	}

	var keysOK bool
	if err := conn.QueryRowContext(ctx, `
		SELECT NOT EXISTS (SELECT 1 FROM pragma_foreign_key_list('chats'))
			AND count(*) = 1 AND count(*) FILTER (
				WHERE "from"='chat_jid' AND "table"='chats' AND "to"='jid'
					AND on_update='NO ACTION' AND on_delete='NO ACTION'
			) = 1 FROM pragma_foreign_key_list('messages')`).Scan(&keysOK); err != nil {
		return err
	}
	if !keysOK {
		return fmt.Errorf("incompatible archive foreign keys")
	}
	for _, c := range missing {
		if _, err := conn.ExecContext(ctx, "ALTER TABLE messages ADD COLUMN "+c.name+" "+c.kind); err != nil {
			return fmt.Errorf("add messages.%s: %w", c.name, err)
		}
	}
	return nil
}
