package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"github.com/vicentereig/whatsapp-cli/internal/types"
)

// Written counts inserted or changed messages, excluding duplicates and
// pending edits. ChatJID is the actual archive key for subsequent downloads.
type IngestResult struct {
	ChatJID             string
	Written, QueueMedia bool
}

// IngestMessage reserves the SQLite writer before reading the current
// revision (_txlock=immediate), including across independent sync processes.
func (s *MessageStore) IngestMessage(name string, d types.MessageDetails) (IngestResult, error) {
	if d.ID == "" || d.ChatJID == "" || d.Timestamp.IsZero() {
		return IngestResult{}, errors.New("missing message key or timestamp")
	}
	if d.SourceID == "" {
		d.SourceID = d.ID
	}
	if name == d.ChatJID {
		name = ""
	}
	alias := d.ChatJID
	d.ChatJID = s.resolveLID(alias)
	if alias == d.ChatJID {
		alias = s.lidResolver.PhoneToLID(d.ChatJID)
	}
	if d.Responses != nil {
		batch := *d.Responses
		batch.Updates = slices.Clone(batch.Updates)
		for i, u := range batch.Updates {
			resolved := s.resolveLID(u.Actor)
			batch.Updates[i].Actor = resolved
			if resolved != u.Actor {
				batch.Updates[i].ActorAlias = u.Actor
			} else {
				batch.Updates[i].ActorAlias = s.lidResolver.PhoneToLID(resolved)
			}
		}
		d.Responses = &batch
	}
	tx, err := s.db.Begin()
	if err != nil {
		return IngestResult{}, fmt.Errorf("begin message write: %w", err)
	}
	defer tx.Rollback()

	// A mapping may have become available since the original was saved.
	// Keep the existing key (including any local media and pending patch).
	if alias != "" {
		var jid string
		err = tx.QueryRow(`SELECT chat_jid FROM (
			SELECT chat_jid FROM messages WHERE id=?1 AND chat_jid IN (?2,?3)
			UNION ALL SELECT chat_jid FROM pending_edits WHERE id=?1 AND chat_jid IN (?2,?3)
			UNION ALL SELECT chat_jid FROM pending_responses WHERE id=?1 AND chat_jid IN (?2,?3)
		) ORDER BY chat_jid=?2 DESC LIMIT 1`, d.ID, d.ChatJID, alias).Scan(&jid)
		if err == nil {
			d.ChatJID = jid
		} else if err != sql.ErrNoRows {
			return IngestResult{}, err
		}
	}
	if name == "" {
		name = d.ChatJID
	}
	result, err := ingest(tx, name, d)
	if err != nil {
		return IngestResult{}, fmt.Errorf("write message: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return IngestResult{}, fmt.Errorf("commit message: %w", err)
	}
	result.ChatJID = d.ChatJID
	return result, nil
}

// Keep the original JSON for cheap comparison after applying a patch.
type storedPatch struct {
	details, clocks, pending string
}

func (saved *storedPatch) load(tx *sql.Tx, d types.MessageDetails, old MessageDownloadInfo, exists bool) (patch, error) {
	var p patch
	var err error
	if !exists {
		err = tx.QueryRow("SELECT patch FROM pending_edits WHERE id=? AND chat_jid=?", d.ID, d.ChatJID).Scan(&saved.pending)
		if err == nil {
			err = json.Unmarshal([]byte(saved.pending), &p)
		}
	} else {
		var kind string
		err = tx.QueryRow("SELECT kind,details,revisions FROM message_details WHERE id=? AND chat_jid=?", d.ID, d.ChatJID).Scan(&kind, &saved.details, &saved.clocks)
		if err == nil {
			if err = json.Unmarshal([]byte(saved.clocks), &p.Revisions); err != nil {
				return patch{}, err
			}
			switch kind {
			case "event":
				err = json.Unmarshal([]byte(saved.details), &p.Event)
			case "poll":
				err = json.Unmarshal([]byte(saved.details), &p.Poll)
			case "text":
				p.Text = old.Content
			}
			if kind != p.kind() {
				return patch{}, errors.New("invalid message details")
			}
		}
	}
	if err != nil && err != sql.ErrNoRows {
		return patch{}, err
	}
	if len(p.Revisions.Added) > 0 && (p.Poll == nil || len(p.Revisions.Added) > len(p.Poll.Options)) {
		return patch{}, errors.New("invalid option revisions")
	}

	return p, nil
}

func ingest(tx *sql.Tx, name string, d types.MessageDetails) (IngestResult, error) {
	old, err := getMessageForDownload(tx, d.ID, &d.ChatJID)
	exists := err == nil
	if !exists && err != sql.ErrNoRows {
		return IngestResult{}, err
	}

	var saved storedPatch
	p, err := saved.load(tx, d, old, exists)
	if err != nil {
		return IngestResult{}, err
	}
	if d.Responses != nil && d.Responses.Only {
		if saved.clocks == "" {
			return IngestResult{}, queueResponses(tx, d)
		}
		if p.kind() != d.Responses.Kind {
			return IngestResult{}, nil
		}
		// Never create a message for the voter, touch the chat name or
		// change the original sender, revision or message timestamp.
		suffix, changed, err := updateResponses(tx, d, p)
		if err != nil {
			return IngestResult{}, err
		}
		content := p.content() + suffix
		if old.Content != content {
			_, err = tx.Exec("UPDATE messages SET content=? WHERE id=? AND chat_jid=?", content, d.ID, d.ChatJID)
			changed = true
		}
		return IngestResult{Written: changed}, err
	}
	// Do not treat delivery time on a replay as a new revision.
	if exists && !d.IsEdit && !old.MessageTime.IsZero() {
		d.Timestamp = old.MessageTime
	}
	incoming := patch{Event: d.Event, Poll: d.Poll}
	if d.AddedOption != nil {
		incoming.Poll = &types.Poll{}
	}
	if (saved.pending != "" || saved.clocks != "") && incoming.kind() != p.kind() {
		if saved.pending == "" || d.IsEdit {
			return IngestResult{}, nil
		}
		// An unrelated pending patch must never hide the real creation.
		p = patch{}
	}
	if exists && saved.clocks == "" && incoming.kind() != "text" && (old.MediaType != "" || old.Content != "") {
		return IngestResult{}, nil
	}
	if d.IsEdit && !exists {
		p.merge(d)
		if d.Responses != nil {
			if err := queueResponses(tx, d); err != nil {
				return IngestResult{}, err
			}
		}
		raw, err := json.Marshal(p)
		if err != nil {
			return IngestResult{}, err
		}
		if string(raw) != saved.pending {
			_, err = tx.Exec(`INSERT INTO pending_edits VALUES (?,?,?)
				ON CONFLICT(id,chat_jid) DO UPDATE SET patch=excluded.patch`, d.ID, d.ChatJID, string(raw))
		}
		return IngestResult{}, err
	}

	// Plain creations need no side row. Replays may enrich an incomplete
	// legacy media record, but cannot undo a text edit or replace a caption.
	track := incoming.kind() != "text" || d.IsEdit || saved.clocks != "" || p.Revisions.Fields != nil
	if track {
		p.merge(d)
		d.Content = p.content()
	} else if old.Content != "" {
		d.Content = old.Content
	}
	if saved.pending != "" {
		if _, err := tx.Exec("DELETE FROM pending_edits WHERE id=? AND chat_jid=?", d.ID, d.ChatJID); err != nil {
			return IngestResult{}, err
		}
	}
	media := mediaFrom(old)
	if d.Media != nil && !d.IsEdit {
		fillMedia(&media, *d.Media)
	}
	mediaChanged := !reflect.DeepEqual(media, mediaFrom(old))
	var body, revs string
	if track {
		body, revs, err = p.encode()
		if err != nil {
			return IngestResult{}, err
		}
	}
	var responsesChanged bool
	if p.Event != nil || p.Poll != nil {
		var suffix string
		suffix, responsesChanged, err = updateResponses(tx, d, p)
		if err != nil {
			return IngestResult{}, err
		}
		d.Content += suffix
	}
	if exists && !responsesChanged && !mediaChanged && old.Content == d.Content && body == saved.details && revs == saved.clocks {
		return IngestResult{}, nil
	}
	if exists {
		d.Timestamp = old.MessageTime
	}
	if err := storeChat(tx, d.ChatJID, name, d.Timestamp); err != nil {
		return IngestResult{}, err
	}
	_, err = tx.Exec(`INSERT INTO messages
		(id,chat_jid,sender,content,timestamp,is_from_me,media_type,filename,url,direct_path,mime_type,media_key,file_sha256,file_enc_sha256,file_length)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id,chat_jid) DO UPDATE SET
			content=excluded.content,media_type=excluded.media_type,filename=excluded.filename,
			url=excluded.url,direct_path=excluded.direct_path,mime_type=excluded.mime_type,
			media_key=excluded.media_key,file_sha256=excluded.file_sha256,
			file_enc_sha256=excluded.file_enc_sha256,file_length=excluded.file_length`,
		d.ID, d.ChatJID, d.Sender, d.Content, d.Timestamp, d.IsFromMe, media.Type, media.Filename, media.URL, media.DirectPath, media.MimeType, media.MediaKey, media.FileSHA256, media.FileEncSHA256, media.FileLength)
	if err != nil {
		return IngestResult{}, err
	}
	if track {
		if err := p.save(tx, d, body, revs); err != nil {
			return IngestResult{}, err
		}
	}
	return IngestResult{Written: true, QueueMedia: mediaChanged && old.LocalPath == nil && media.DirectPath != "" && len(media.MediaKey) > 0}, nil
}

func (p patch) save(tx *sql.Tx, d types.MessageDetails, body, revs string) error {
	var start *int64
	var canceled *bool
	if p.Event != nil {
		if p.Event.Start != nil {
			start = new(p.Event.Start.UnixMicro())
		}
		canceled = p.Event.Canceled
	}
	r := p.latest()
	_, err := tx.Exec(`INSERT INTO message_details (id,chat_jid,kind,revision_us,source_id,start_us,canceled,details,revisions)
			VALUES (?,?,?,?,?,?,?,?,?)
			ON CONFLICT(id,chat_jid) DO UPDATE SET
				revision_us=excluded.revision_us,source_id=excluded.source_id,start_us=excluded.start_us,
				canceled=excluded.canceled,details=excluded.details,revisions=excluded.revisions`,
		d.ID, d.ChatJID, p.kind(), r.US, r.Source, start, canceled, body, revs)
	return err
}

func (p patch) encode() (string, string, error) {
	var v any = struct{}{}
	if p.Event != nil {
		v = p.Event
	}
	if p.Poll != nil {
		v = p.Poll
	}
	body, err := json.Marshal(v)
	if err != nil {
		return "", "", err
	}
	revs, err := json.Marshal(p.Revisions)
	return string(body), string(revs), err
}

func mediaFrom(old MessageDownloadInfo) types.MediaInfo {
	return types.MediaInfo{Type: old.MediaType, Filename: old.Filename, URL: old.URL, DirectPath: old.DirectPath, MimeType: old.MimeType,
		MediaKey: old.MediaKey, FileSHA256: old.FileSHA256, FileEncSHA256: old.FileEncSHA256, FileLength: old.FileLength}
}

func fillMedia(m *types.MediaInfo, src types.MediaInfo) {
	if m.Type != "" && m.Type != src.Type {
		return
	}
	m.Type = src.Type
	if m.Filename == "" {
		m.Filename = src.Filename
	}
	if m.URL == "" {
		m.URL = src.URL
	}
	if m.DirectPath == "" {
		m.DirectPath = src.DirectPath
	}
	if m.MimeType == "" {
		m.MimeType = src.MimeType
	}
	if len(m.MediaKey) == 0 {
		m.MediaKey = src.MediaKey
	}
	if len(m.FileSHA256) == 0 {
		m.FileSHA256 = src.FileSHA256
	}
	if len(m.FileEncSHA256) == 0 {
		m.FileEncSHA256 = src.FileEncSHA256
	}
	if m.FileLength == 0 {
		m.FileLength = src.FileLength
	}
}
