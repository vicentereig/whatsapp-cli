package store

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"time"
)

type archiveMigration func(context.Context, *sql.Conn) error

// Append only. Entry i upgrades user_version i to i+1. Return a fresh list
// so a caller cannot change the migrations used by another opener.
func archiveMigrations() []archiveMigration {
	return []archiveMigration{
		adoptLegacyArchive, // v1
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
		return checkArchiveTables(ctx, conn, v)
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
		if err := checkArchiveTables(ctx, conn, v); err != nil {
			return err
		}
	}
	for i := v; i < len(steps); i++ {
		if err := steps[i](ctx, conn); err != nil {
			return fmt.Errorf("migrate schema to v%d: %w", i+1, err)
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
				// Later migrations may add columns to the v1 tables.
				if version > 1 {
					continue
				}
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
