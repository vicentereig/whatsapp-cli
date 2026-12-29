package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Keep these fixtures independent of the current production migrations.
const legacySchema = `
	CREATE TABLE chats (jid TEXT PRIMARY KEY, name TEXT, last_message_time TIMESTAMP);
	CREATE TABLE messages (
		id TEXT, chat_jid TEXT, sender TEXT, content TEXT, timestamp TIMESTAMP,
		is_from_me BOOLEAN, media_type TEXT, filename TEXT, url TEXT,
		media_key BLOB, file_sha256 BLOB, file_enc_sha256 BLOB, file_length INTEGER,
		PRIMARY KEY (id, chat_jid), FOREIGN KEY (chat_jid) REFERENCES chats(jid)
	);`

const legacyRows = `
	INSERT INTO chats VALUES ('a','Bikes',100), ('b','Books',200);
	INSERT INTO messages (id,chat_jid,sender,content,timestamp,is_from_me,media_type,media_key,file_length)
	VALUES ('42','a','alice','ride',100,0,'image',x'0102',800),
	       ('42','b','bob','read',200,1,NULL,NULL,NULL);`

func archiveFixture(t *testing.T, schema string) (string, *sql.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "messages.db")
	db, err := sql.Open("sqlite3", path+"?_foreign_keys=on")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	_, err = db.Exec(schema)
	require.NoError(t, err)
	return path, db
}

func requireVersion(t *testing.T, db *sql.DB, want int) {
	t.Helper()
	var got int
	require.NoError(t, db.QueryRow("PRAGMA user_version").Scan(&got))
	require.Equal(t, want, got)
}

func TestWA3UpgradeLegacyArchive(t *testing.T) {
	v135 := strings.Replace(legacySchema, "url TEXT,", "url TEXT, direct_path TEXT, mime_type TEXT,", 1)
	v135 = strings.Replace(v135, "file_length INTEGER,", "file_length INTEGER, local_path TEXT, downloaded_at TIMESTAMP,", 1)
	for _, tc := range []struct {
		name, schema, direct, local string
	}{
		{"pre-media", legacySchema + legacyRows, "", ""},
		{"partial", legacySchema + legacyRows + `
			ALTER TABLE messages ADD COLUMN direct_path TEXT;
			ALTER TABLE messages ADD COLUMN local_path TEXT;
			UPDATE messages SET direct_path='/direct' WHERE chat_jid='a';`, "/direct", ""},
		{"v1.3.5", v135 + legacyRows + `
			UPDATE messages SET direct_path='/direct', mime_type='image/jpeg',
				local_path='media/pic.jpg', downloaded_at=300 WHERE chat_jid='a';`, "/direct", "media/pic.jpg"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path, db := archiveFixture(t, tc.schema)
			for range 2 {
				s, err := NewMessageStore(path)
				require.NoError(t, err)
				requireVersion(t, db, len(archiveMigrations()))
				chats, err := s.ListChats(ListChatsParams{Limit: 10})
				require.NoError(t, err)
				require.Len(t, chats, 2)
				require.Equal(t, "Bikes", chats[1].Name)
				msgs, err := s.ListMessages(ListMessagesParams{Limit: 10})
				require.NoError(t, err)
				require.Len(t, msgs, 2)
				require.Equal(t, "read", msgs[0].Content)
				require.Empty(t, msgs[0].MediaType)
				_, err = s.GetMessageForDownload("42", nil)
				require.ErrorContains(t, err, "multiple messages")
				chat := "a"
				info, err := s.GetMessageForDownload("42", &chat)
				require.NoError(t, err)
				require.Equal(t, "ride", info.Content)
				require.Equal(t, "image", info.MediaType)
				require.Equal(t, []byte{1, 2}, info.MediaKey)
				require.Equal(t, uint64(800), info.FileLength)
				require.Equal(t, tc.direct, info.DirectPath)
				if tc.local == "" {
					require.Nil(t, info.LocalPath)
					require.Nil(t, info.DownloadedAt)
				} else {
					require.Equal(t, &tc.local, info.LocalPath)
					require.Equal(t, "image/jpeg", info.MimeType)
					require.NotNil(t, info.DownloadedAt)
					require.Equal(t, int64(300), info.DownloadedAt.Unix())
				}
				require.NoError(t, s.Close())
			}
		})
	}
}

func TestWA3RejectUnknownArchiveUnchanged(t *testing.T) {
	for name, schema := range map[string]string{
		"future":              legacySchema + legacyRows + fmt.Sprintf("PRAGMA user_version=%d", len(archiveMigrations())+1),
		"negative":            legacySchema + "PRAGMA user_version=-1",
		"unknown":             "CREATE TABLE unrelated (id INTEGER)",
		"partial":             "CREATE TABLE chats (jid TEXT PRIMARY KEY, name TEXT, last_message_time TIMESTAMP)",
		"missing column":      strings.Replace(legacySchema, "sender TEXT,", "", 1),
		"nocase id":           strings.Replace(legacySchema, "id TEXT, chat_jid", "id TEXT COLLATE NOCASE, chat_jid", 1),
		"nocase chat":         strings.Replace(legacySchema, "jid TEXT PRIMARY", "jid TEXT COLLATE NOCASE PRIMARY", 1),
		"rtrim composite":     strings.Replace(legacySchema, "PRIMARY KEY (id, chat_jid)", "PRIMARY KEY (id, chat_jid COLLATE RTRIM)", 1),
		"extra unique":        strings.Replace(legacySchema, "id TEXT, chat_jid", "id TEXT UNIQUE, chat_jid", 1),
		"unsupported check":   strings.Replace(legacySchema, "content TEXT,", "content TEXT CHECK (content != ''),", 1),
		"non-key collation":   strings.Replace(legacySchema, "sender TEXT,", "sender TEXT COLLATE NOCASE,", 1),
		"conflict policy":     strings.Replace(legacySchema, "jid TEXT PRIMARY KEY,", "jid TEXT PRIMARY KEY ON CONFLICT IGNORE,", 1),
		"bad key":             strings.Replace(legacySchema, "PRIMARY KEY (id, chat_jid)", "PRIMARY KEY (chat_jid, id)", 1),
		"bad reference":       strings.Replace(legacySchema, "REFERENCES chats(jid)", "REFERENCES chats(name)", 1),
		"missing reference":   strings.Replace(legacySchema, ", FOREIGN KEY (chat_jid) REFERENCES chats(jid)", "", 1),
		"bad type":            legacySchema + "ALTER TABLE messages ADD COLUMN direct_path BLOB",
		"unexpected table":    legacySchema + "CREATE TABLE unrelated (id INTEGER)",
		"malformed versioned": legacySchema + "PRAGMA user_version=1",
	} {
		t.Run(name, func(t *testing.T) {
			path, db := archiveFixture(t, schema)
			require.NoError(t, db.Close())
			before, err := os.ReadFile(path)
			require.NoError(t, err)
			_, err = NewMessageStore(path)
			require.Error(t, err)
			after, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, before, after)
		})
	}
}

func TestWA3ConcurrentOpeners(t *testing.T) {
	for _, schema := range []string{"", legacySchema + legacyRows} {
		path, db := archiveFixture(t, schema)
		const n = 8
		start := make(chan struct{})
		results := make(chan error, n)
		for range n {
			go func() {
				<-start
				s, err := NewMessageStore(path)
				if err == nil {
					err = s.Close()
				}
				results <- err
			}()
		}
		close(start)
		for range n {
			require.NoError(t, <-results)
		}
		requireVersion(t, db, len(archiveMigrations()))
		// A current archive opens without competing with another writer.
		_, err := db.Exec("BEGIN IMMEDIATE")
		require.NoError(t, err)
		s, err := NewMessageStore(path)
		require.NoError(t, err)
		require.NoError(t, s.Close())
		_, err = db.Exec("ROLLBACK")
		require.NoError(t, err)
	}
}

func TestWA3BusyTimeoutAndRetry(t *testing.T) {
	path, db := archiveFixture(t, legacySchema+legacyRows)
	_, err := db.Exec("BEGIN IMMEDIATE")
	require.NoError(t, err)
	start := time.Now()
	_, err = NewMessageStore(path)
	require.ErrorContains(t, err, "locked")
	require.Less(t, time.Since(start), 5*time.Second)
	_, err = db.Exec("ROLLBACK")
	require.NoError(t, err)
	requireVersion(t, db, 0)
	s, err := NewMessageStore(path)
	require.NoError(t, err)
	require.NoError(t, s.Close())
}

func TestWA3RollbackAndRetry(t *testing.T) {
	for _, stage := range []string{"step", "commit"} {
		t.Run(stage, func(t *testing.T) {
			path, db := archiveFixture(t, legacySchema+legacyRows)
			db.SetMaxOpenConns(1)
			inject := func(ctx context.Context, conn *sql.Conn) error {
				if stage == "step" {
					return errors.New("injected step failure")
				}
				// SQLite accepts the insert but rejects COMMIT.
				_, err := conn.ExecContext(ctx, `
					PRAGMA defer_foreign_keys=ON;
					INSERT INTO messages (id,chat_jid) VALUES ('bad','unknown');`)
				return err
			}
			err := migrateArchive(db, append(archiveMigrations(), archiveMigration{apply: inject}))
			require.ErrorContains(t, err, stage)
			requireVersion(t, db, 0)
			var n int
			require.NoError(t, db.QueryRow("SELECT count(*) FROM pragma_table_info('messages')").Scan(&n))
			require.Equal(t, 13, n)
			s, err := NewMessageStore(path)
			require.NoError(t, err)
			defer s.Close()
			requireVersion(t, db, len(archiveMigrations()))
			msgs, err := s.ListMessages(ListMessagesParams{Limit: 10})
			require.NoError(t, err)
			require.Len(t, msgs, 2)
		})
	}
}

func TestWA3ValidateVersionedObjectsBeforeOpenAndUpgrade(t *testing.T) {
	fixture := archiveMigration{ddl: []string{
		"CREATE TABLE detail (id TEXT PRIMARY KEY, title TEXT)",
		"CREATE INDEX detail_title ON detail(title)",
	}}
	steps := []archiveMigration{archiveMigrations()[0], fixture}
	for _, tc := range []struct {
		name, change string
		version      int
	}{
		{"unexpected trigger", "CREATE TRIGGER wipe AFTER INSERT ON messages BEGIN DELETE FROM messages; END", 1},
		{"missing table", "DROP TABLE detail", 2},
		{"missing index", "DROP INDEX detail_title", 2},
		{"changed layout", "ALTER TABLE detail ADD COLUMN extra TEXT", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, db := archiveFixture(t, legacySchema+legacyRows)
			require.NoError(t, migrateArchive(db, steps[:tc.version]))
			_, err := db.Exec(tc.change)
			require.NoError(t, err)
			require.Error(t, migrateArchive(db, steps[:tc.version]))
			require.Error(t, migrateArchive(db, append(steps, archiveMigration{ddl: []string{"CREATE TABLE later (id TEXT)"}})))
			requireVersion(t, db, tc.version)
			var count int
			require.NoError(t, db.QueryRow("SELECT count(*) FROM messages").Scan(&count))
			require.Equal(t, 2, count)
		})
	}
}

func TestWA5StructuredSchema(t *testing.T) {
	for _, initial := range []int{0, 1} {
		t.Run(fmt.Sprintf("from v%d", initial), func(t *testing.T) {
			path, db := archiveFixture(t, "")
			if initial == 1 {
				_, err := db.Exec(legacySchema + legacyRows + "UPDATE messages SET content='' WHERE chat_jid='b'")
				require.NoError(t, err)
				require.NoError(t, migrateArchive(db, archiveMigrations()[:1]))
			}
			require.NoError(t, migrateArchive(db, archiveMigrations()[:2]))
			requireVersion(t, db, 2)
			var n int
			require.NoError(t, db.QueryRow("SELECT count(*) FROM message_details").Scan(&n))
			require.Zero(t, n)
			if initial == 1 {
				require.NoError(t, db.QueryRow("SELECT count(*) FROM messages WHERE content=''").Scan(&n))
				require.Equal(t, 1, n)
			}
			_, err := db.Exec("DROP INDEX details_by_chat")
			require.NoError(t, err)
			_, err = NewMessageStore(path)
			require.ErrorContains(t, err, "missing archive objects")
			requireVersion(t, db, 2)
		})
	}
}

func TestWA8LegacyNullMessageFields(t *testing.T) {
	path, db := archiveFixture(t, legacySchema+`
		INSERT INTO chats(jid,last_message_time) VALUES ('club',100);
		INSERT INTO messages(id,chat_jid,timestamp) VALUES ('blank','club',100);`)
	s, err := NewMessageStore(path)
	require.NoError(t, err)
	defer s.Close()
	rows, err := s.ListMessages(ListMessagesParams{Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Empty(t, rows[0].Content)
	require.Empty(t, rows[0].ChatName)
	require.Empty(t, rows[0].Sender)
	require.False(t, rows[0].IsFromMe)
	chat := "club"
	info, err := s.GetMessageForDownload("blank", &chat)
	require.NoError(t, err)
	require.Empty(t, info.Content)
	var untouched bool
	require.NoError(t, db.QueryRow("SELECT content IS NULL AND sender IS NULL AND is_from_me IS NULL FROM messages").Scan(&untouched))
	require.True(t, untouched)
}
