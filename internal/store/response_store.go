package store

import (
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/vicentereig/whatsapp-cli/internal/types"
)

func pendingResponses(tx *sql.Tx, d types.MessageDetails, kind string) (string, error) {
	var raw string
	err := tx.QueryRow("SELECT state FROM pending_responses WHERE id=? AND chat_jid=? AND kind=?", d.ID, d.ChatJID, kind).Scan(&raw)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return raw, err
}

func mergeResponses(d types.MessageDetails, kind, raw string) (responseState, string, error) {
	state := responseState{}
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &state); err != nil || state == nil {
			return nil, "", errors.New("invalid response state")
		}
	}
	if b := d.Responses; b != nil && b.Kind == kind {
		state.apply(d.ChatJID, d.ID, b.Updates)
	}
	if len(state) == 0 {
		return nil, "", nil
	}
	data, err := json.Marshal(state)
	return state, string(data), err
}

func queueResponses(tx *sql.Tx, d types.MessageDetails) error {
	kind := d.Responses.Kind
	prev, err := pendingResponses(tx, d, kind)
	if err != nil {
		return err
	}
	_, raw, err := mergeResponses(d, kind, prev)
	if err != nil || prev == raw {
		return err
	}
	_, err = tx.Exec(`INSERT INTO pending_responses(id,chat_jid,kind,state) VALUES (?,?,?,?)
	ON CONFLICT(id,chat_jid,kind) DO UPDATE SET state=excluded.state`, d.ID, d.ChatJID, kind, raw)
	return err
}

// Called inside the parent's write transaction. Re-evaluate the selected
// hashes against the merged options even on edits with no response data.
func updateResponses(tx *sql.Tx, d types.MessageDetails, p patch) (string, bool, error) {
	var prev, summary string
	err := tx.QueryRow("SELECT state,summary FROM response_state WHERE id=? AND chat_jid=?", d.ID, d.ChatJID).Scan(&prev, &summary)
	if err == sql.ErrNoRows {
		prev, err = pendingResponses(tx, d, p.kind())
		if err == nil && prev != "" {
			_, err = tx.Exec("DELETE FROM pending_responses WHERE id=? AND chat_jid=?", d.ID, d.ChatJID)
		}
	}
	if err != nil {
		return "", false, err
	}
	state, raw, err := mergeResponses(d, p.kind(), prev)
	if err != nil || len(state) == 0 {
		return "", false, err
	}
	s := state.summarize(p)
	data, err := json.Marshal(s)
	if err != nil {
		return "", false, err
	}
	changed := prev != raw || summary != string(data)
	if changed {
		_, err = tx.Exec(`INSERT INTO response_state(id,chat_jid,state,summary) VALUES (?,?,?,?)
			ON CONFLICT(id,chat_jid) DO UPDATE SET state=excluded.state,summary=excluded.summary`, d.ID, d.ChatJID, raw, string(data))
	}
	return responseText(p, s), changed, err
}
