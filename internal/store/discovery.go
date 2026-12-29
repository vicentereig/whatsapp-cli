package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/vicentereig/whatsapp-cli/internal/types"
)

// Compare instants across UTC offsets and legacy Unix timestamps. Message
// IDs are unique only within a chat, so both columns must break ties.
const newestMessageFirst = `CASE WHEN typeof(m.timestamp)='integer'
	THEN julianday(m.timestamp,'unixepoch') ELSE julianday(m.timestamp) END DESC, m.id, m.chat_jid`

func (s *MessageStore) chatFilter(chat *string) (string, []any) {
	if chat == nil {
		return "", nil
	}
	alias := s.resolveLID(*chat)
	if alias == *chat {
		alias = s.lidResolver.PhoneToLID(*chat)
	}
	if alias == "" {
		return " AND m.chat_jid = ?", []any{*chat}
	}
	return " AND m.chat_jid IN (?, ?)", []any{*chat, alias}
}

type StructuredMessage struct {
	Message
	Event     *types.Event          `json:"event,omitempty"`
	Poll      *types.Poll           `json:"poll,omitempty"`
	Responses types.ResponseSummary `json:"responses"`
}

type ListStructuredParams struct {
	Kind          string
	ChatJID       *string
	After, Before *time.Time
	Limit, Page   int
}

// Bounds are compared against integer microseconds. Round both upward so
// even a fractional bound immediately after a start preserves [after,before).
func boundMicros(t time.Time) int64 {
	return t.Add(time.Microsecond - time.Nanosecond).UnixMicro()
}

func (s *MessageStore) ListStructured(p ListStructuredParams) ([]StructuredMessage, error) {
	query := `SELECT m.id, m.chat_jid, COALESCE(c.name,''), COALESCE(m.sender,''),
		COALESCE(m.content,''), m.timestamp, COALESCE(m.is_from_me,0), d.details, r.summary
		FROM message_details d JOIN messages m USING (id,chat_jid)
		LEFT JOIN response_state r USING (id,chat_jid)
		JOIN chats c ON m.chat_jid=c.jid WHERE d.kind=?`
	filter, jids := s.chatFilter(p.ChatJID)
	query += filter
	args := append([]any{p.Kind}, jids...)
	switch p.Kind {
	case "event":
		if p.After != nil {
			query += " AND d.start_us >= ?"
			args = append(args, boundMicros(*p.After))
		}
		if p.Before != nil {
			query += " AND d.start_us < ?"
			args = append(args, boundMicros(*p.Before))
		}
		query += " ORDER BY d.start_us ASC NULLS LAST, d.id, d.chat_jid"
	case "poll":
		query += " ORDER BY " + newestMessageFirst
	default:
		return nil, errors.New("expected event or poll")
	}
	rows, err := s.db.Query(query+" LIMIT ? OFFSET ?", append(args, p.Limit, p.Page*p.Limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	result := []StructuredMessage{}
	for rows.Next() {
		var m StructuredMessage
		var details []byte
		var summary sql.NullString
		if err := rows.Scan(&m.ID, &m.ChatJID, &m.ChatName, &m.Sender, &m.Content, &m.Timestamp, &m.IsFromMe, &details, &summary); err != nil {
			return nil, err
		}
		options := 0
		if p.Kind == "event" {
			if err := json.Unmarshal(details, &m.Event); err != nil || m.Event == nil {
				return nil, errors.New("invalid archived event")
			}
		} else {
			if err := json.Unmarshal(details, &m.Poll); err != nil || m.Poll == nil {
				return nil, errors.New("invalid archived poll")
			}
			options = len(m.Poll.Options)
		}
		if !summary.Valid {
			m.Responses = types.UnavailableResponses(p.Kind, options)
		} else if err := json.Unmarshal([]byte(summary.String), &m.Responses); err != nil || m.Responses.Availability == "" {
			return nil, errors.New("invalid archived response summary")
		}
		result = append(result, m)
	}
	return result, rows.Err()
}
