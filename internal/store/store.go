package store

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3"
	"github.com/vicentereig/whatsapp-cli/internal/sqliteuri"
)

type Message struct {
	ID        string    `json:"id"`
	ChatJID   string    `json:"chat_jid"`
	ChatName  string    `json:"chat_name,omitempty"`
	Sender    string    `json:"sender"`
	Content   string    `json:"content"`
	Timestamp time.Time `json:"timestamp"`
	IsFromMe  bool      `json:"is_from_me"`
	MediaType string    `json:"media_type,omitempty"`
}

type Chat struct {
	JID             string    `json:"jid"`
	Name            string    `json:"name"`
	LastMessageTime time.Time `json:"last_message_time"`
	LastMessage     *string   `json:"last_message,omitempty"`
	LastSender      *string   `json:"last_sender,omitempty"`
	LastIsFromMe    *bool     `json:"last_is_from_me,omitempty"`
}

type Contact struct {
	PhoneNumber string `json:"phone_number"`
	Name        string `json:"name"`
	JID         string `json:"jid"`
}

type MessageStore struct {
	db          *sql.DB
	lidResolver *LIDResolver
}

// LIDResolver resolves LID JIDs to phone-number JIDs using whatsmeow's lid_map table.
type LIDResolver struct {
	db *sql.DB
}

// NewLIDResolver opens the whatsmeow database and provides LID<->phone resolution.
func NewLIDResolver(whatsmeowDBPath string) (*LIDResolver, error) {
	db, err := sql.Open("sqlite3", sqliteuri.File(whatsmeowDBPath)+"?_foreign_keys=on&mode=ro")
	if err != nil {
		return nil, fmt.Errorf("failed to open whatsmeow db: %w", err)
	}
	return &LIDResolver{db: db}, nil
}

// LIDToPhone resolves a LID to a phone-number JID (e.g. "123@lid" -> "12025551234@s.whatsapp.net").
// Returns the original JID if no mapping is found or the JID is not a LID.
func (r *LIDResolver) LIDToPhone(jid string) string {
	if r == nil || !strings.HasSuffix(jid, "@lid") {
		return jid
	}
	lid := strings.TrimSuffix(jid, "@lid")
	var pn string
	err := r.db.QueryRow("SELECT pn FROM whatsmeow_lid_map WHERE lid = ?", lid).Scan(&pn)
	if err != nil || pn == "" {
		return jid
	}
	return pn + "@s.whatsapp.net"
}

// PhoneToLID resolves a phone-number JID to a LID JID (e.g. "12025551234@s.whatsapp.net" -> "123@lid").
// Returns empty string if no mapping is found.
func (r *LIDResolver) PhoneToLID(jid string) string {
	if r == nil || !strings.HasSuffix(jid, "@s.whatsapp.net") {
		return ""
	}
	pn := strings.TrimSuffix(jid, "@s.whatsapp.net")
	var lid string
	err := r.db.QueryRow("SELECT lid FROM whatsmeow_lid_map WHERE pn = ?", pn).Scan(&lid)
	if err != nil || lid == "" {
		return ""
	}
	return lid + "@lid"
}

func (r *LIDResolver) Close() error {
	if r == nil {
		return nil
	}
	return r.db.Close()
}

type MessageDownloadInfo struct {
	ID            string
	ChatJID       string
	ChatName      *string
	MediaType     string
	Filename      string
	DirectPath    string
	MimeType      string
	URL           string
	MediaKey      []byte
	FileSHA256    []byte
	FileEncSHA256 []byte
	FileLength    uint64
	LocalPath     *string
	DownloadedAt  *time.Time
	Sender        string
	Content       string
	MessageTime   time.Time
	IsFromMe      bool
}

type ListMessagesParams struct {
	After   *time.Time
	Before  *time.Time
	Sender  *string
	ChatJID *string
	Query   *string
	Limit   int
	Page    int
}

type ListChatsParams struct {
	Query *string
	Limit int
	Page  int
}

func NewMessageStore(dbPath string) (*MessageStore, error) {
	// 0700: messages.db holds the full plaintext message archive — contents,
	// contact names and phone numbers. Not world-readable.
	dir := filepath.Dir(dbPath)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("failed to create directory: %v", err)
	}

	db, err := sql.Open("sqlite3", sqliteuri.File(dbPath)+"?_foreign_keys=on&_busy_timeout=2000")
	if err != nil {
		return nil, fmt.Errorf("failed to open database: %v", err)
	}

	if err := migrateArchive(db, archiveMigrations()); err != nil {
		db.Close()
		return nil, fmt.Errorf("failed to initialize messages.db: %w", err)
	}

	return &MessageStore{db: db}, nil
}

// SetLIDResolver attaches a LID resolver for transparent LID<->phone JID mapping.
func (s *MessageStore) SetLIDResolver(r *LIDResolver) {
	s.lidResolver = r
}

func (s *MessageStore) Close() error {
	if s.lidResolver != nil {
		s.lidResolver.Close()
	}
	return s.db.Close()
}

// resolveLID resolves a @lid JID to a @s.whatsapp.net JID if a mapping exists.
func (s *MessageStore) resolveLID(jid string) string {
	if s.lidResolver == nil {
		return jid
	}
	return s.lidResolver.LIDToPhone(jid)
}

func (s *MessageStore) StoreChat(jid, name string, lastMessageTime time.Time) error {
	jid = s.resolveLID(jid)
	_, err := s.db.Exec(
		`INSERT INTO chats (jid, name, last_message_time) VALUES (?, ?, ?)
		ON CONFLICT(jid) DO UPDATE SET
			name = CASE
				WHEN excluded.name IS NOT NULL AND excluded.name != '' AND (excluded.name != chats.jid OR chats.name IS NULL OR chats.name = '' OR chats.name = chats.jid) THEN excluded.name
				WHEN chats.name IS NULL OR chats.name = '' THEN excluded.name
				ELSE chats.name
			END,
			last_message_time = excluded.last_message_time`,
		jid, name, lastMessageTime,
	)
	return err
}

func (s *MessageStore) StoreMessage(id, chatJID, sender, content string, timestamp time.Time, isFromMe bool,
	mediaType, filename, url, directPath, mimeType string, mediaKey, fileSHA256, fileEncSHA256 []byte, fileLength uint64) error {
	chatJID = s.resolveLID(chatJID)
	intFileLength := int64(0)
	if fileLength > 0 {
		intFileLength = int64(fileLength)
	}

	_, err := s.db.Exec(
		`INSERT INTO messages
		(id, chat_jid, sender, content, timestamp, is_from_me, media_type, filename, url, direct_path, mime_type, media_key, file_sha256, file_enc_sha256, file_length)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id, chat_jid) DO UPDATE SET
			sender = excluded.sender,
			content = excluded.content,
			timestamp = excluded.timestamp,
			is_from_me = excluded.is_from_me,
			media_type = excluded.media_type,
			filename = COALESCE(NULLIF(excluded.filename, ''), messages.filename),
			url = excluded.url,
			direct_path = COALESCE(NULLIF(excluded.direct_path, ''), messages.direct_path),
			mime_type = COALESCE(NULLIF(excluded.mime_type, ''), messages.mime_type),
			media_key = CASE WHEN excluded.media_key IS NOT NULL AND length(excluded.media_key) > 0 THEN excluded.media_key ELSE messages.media_key END,
			file_sha256 = CASE WHEN excluded.file_sha256 IS NOT NULL AND length(excluded.file_sha256) > 0 THEN excluded.file_sha256 ELSE messages.file_sha256 END,
			file_enc_sha256 = CASE WHEN excluded.file_enc_sha256 IS NOT NULL AND length(excluded.file_enc_sha256) > 0 THEN excluded.file_enc_sha256 ELSE messages.file_enc_sha256 END,
			file_length = CASE WHEN excluded.file_length > 0 THEN excluded.file_length ELSE messages.file_length END`,
		id, chatJID, sender, content, timestamp, isFromMe, mediaType, filename, url, directPath, mimeType, mediaKey, fileSHA256, fileEncSHA256, intFileLength,
	)
	return err
}

func (s *MessageStore) ListMessages(params ListMessagesParams) ([]Message, error) {
	query := `SELECT m.id, m.chat_jid, c.name, m.sender, m.content, m.timestamp, m.is_from_me, COALESCE(m.media_type, '')
	          FROM messages m JOIN chats c ON m.chat_jid = c.jid WHERE 1=1`
	args := []interface{}{}

	if params.After != nil {
		query += " AND m.timestamp > ?"
		args = append(args, params.After)
	}
	if params.Before != nil {
		query += " AND m.timestamp < ?"
		args = append(args, params.Before)
	}
	if params.Sender != nil {
		query += " AND m.sender = ?"
		args = append(args, *params.Sender)
	}
	if params.ChatJID != nil {
		resolvedJID := s.resolveLID(*params.ChatJID)
		if s.lidResolver != nil {
			// Also match the LID variant so queries by phone JID find LID-stored messages
			lidJID := s.lidResolver.PhoneToLID(resolvedJID)
			if lidJID != "" {
				query += " AND m.chat_jid IN (?, ?)"
				args = append(args, resolvedJID, lidJID)
			} else {
				query += " AND m.chat_jid = ?"
				args = append(args, resolvedJID)
			}
		} else {
			query += " AND m.chat_jid = ?"
			args = append(args, resolvedJID)
		}
	}
	if params.Query != nil {
		query += " AND LOWER(m.content) LIKE LOWER(?)"
		args = append(args, "%"+*params.Query+"%")
	}

	query += " ORDER BY m.timestamp DESC LIMIT ? OFFSET ?"
	args = append(args, params.Limit, params.Page*params.Limit)

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var messages []Message
	for rows.Next() {
		var m Message
		err := rows.Scan(&m.ID, &m.ChatJID, &m.ChatName, &m.Sender, &m.Content, &m.Timestamp, &m.IsFromMe, &m.MediaType)
		if err != nil {
			return nil, err
		}
		messages = append(messages, m)
	}

	return messages, nil
}

func (s *MessageStore) SearchContacts(query string) ([]Contact, error) {
	rows, err := s.db.Query(`
		SELECT jid, name FROM chats
		WHERE (LOWER(name) LIKE LOWER(?) OR LOWER(jid) LIKE LOWER(?))
		AND jid NOT LIKE '%@g.us'
		ORDER BY name LIMIT 50
	`, "%"+query+"%", "%"+query+"%")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var contacts []Contact
	for rows.Next() {
		var c Contact
		var jid, name string
		if err := rows.Scan(&jid, &name); err != nil {
			return nil, err
		}
		c.JID = jid
		c.Name = name
		// Extract phone number from JID (before @)
		for idx := 0; idx < len(jid); idx++ {
			if jid[idx] == '@' {
				c.PhoneNumber = jid[:idx]
				break
			}
		}
		contacts = append(contacts, c)
	}

	return contacts, nil
}

func (s *MessageStore) GetMessageForDownload(id string, chatJID *string) (MessageDownloadInfo, error) {
	query := `
		SELECT
			m.id,
			m.chat_jid,
			c.name,
			m.sender,
			m.content,
			m.timestamp,
			m.is_from_me,
			COALESCE(m.media_type, ''),
			COALESCE(m.filename, ''),
			COALESCE(m.url, ''),
			COALESCE(m.direct_path, ''),
			COALESCE(m.mime_type, ''),
			m.media_key,
			m.file_sha256,
			m.file_enc_sha256,
			COALESCE(m.file_length, 0),
			m.local_path,
			m.downloaded_at
		FROM messages m
		LEFT JOIN chats c ON m.chat_jid = c.jid
		WHERE m.id = ?`
	args := []interface{}{id}
	if chatJID != nil {
		query += " AND m.chat_jid = ?"
		args = append(args, *chatJID)
	}

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return MessageDownloadInfo{}, err
	}
	defer rows.Close()

	var infos []MessageDownloadInfo
	for rows.Next() {
		var info MessageDownloadInfo
		var localPath sql.NullString
		var downloadedAt sql.NullTime
		var fileLength sql.NullInt64

		if err := rows.Scan(
			&info.ID,
			&info.ChatJID,
			&info.ChatName,
			&info.Sender,
			&info.Content,
			&info.MessageTime,
			&info.IsFromMe,
			&info.MediaType,
			&info.Filename,
			&info.URL,
			&info.DirectPath,
			&info.MimeType,
			&info.MediaKey,
			&info.FileSHA256,
			&info.FileEncSHA256,
			&fileLength,
			&localPath,
			&downloadedAt,
		); err != nil {
			return MessageDownloadInfo{}, err
		}

		if fileLength.Valid && fileLength.Int64 > 0 {
			info.FileLength = uint64(fileLength.Int64)
		}
		if localPath.Valid {
			path := localPath.String
			info.LocalPath = &path
		}
		if downloadedAt.Valid {
			t := downloadedAt.Time
			info.DownloadedAt = &t
		}

		infos = append(infos, info)
	}

	if err := rows.Err(); err != nil {
		return MessageDownloadInfo{}, err
	}

	if len(infos) == 0 {
		return MessageDownloadInfo{}, sql.ErrNoRows
	}
	if len(infos) > 1 && chatJID == nil {
		return MessageDownloadInfo{}, fmt.Errorf("multiple messages found with ID %s; specify chat JID", id)
	}

	return infos[0], nil
}

func (s *MessageStore) MarkMediaDownloaded(id, chatJID, localPath string, downloadedAt time.Time) error {
	_, err := s.db.Exec(
		`UPDATE messages
		 SET local_path = ?, downloaded_at = ?
		 WHERE id = ? AND chat_jid = ?`,
		localPath, downloadedAt, id, chatJID,
	)
	return err
}

func (s *MessageStore) ListChats(params ListChatsParams) ([]Chat, error) {
	query := "SELECT jid, name, last_message_time FROM chats WHERE 1=1"
	args := []interface{}{}

	if params.Query != nil {
		query += " AND (LOWER(name) LIKE LOWER(?) OR jid LIKE ?)"
		args = append(args, "%"+*params.Query+"%", "%"+*params.Query+"%")
	}

	query += " ORDER BY last_message_time DESC LIMIT ? OFFSET ?"
	args = append(args, params.Limit, params.Page*params.Limit)

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var chats []Chat
	for rows.Next() {
		var c Chat
		if err := rows.Scan(&c.JID, &c.Name, &c.LastMessageTime); err != nil {
			return nil, err
		}
		chats = append(chats, c)
	}

	return chats, nil
}
