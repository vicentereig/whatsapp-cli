package store

import (
	"encoding/json"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/vicentereig/whatsapp-cli/internal/types"
)

func wa5Message(chat string) types.MessageDetails {
	return types.MessageDetails{ID: "same", SourceID: "same", ChatJID: chat, Sender: "creator", Timestamp: time.Unix(1700000000, 0).UTC()}
}

func wa5Edit(base types.MessageDetails, id string, after time.Duration) types.MessageDetails {
	d := wa5Message(base.ChatJID)
	d.ID, d.SourceID, d.IsEdit, d.Sender = base.ID, id, true, "editor"
	d.Timestamp = base.Timestamp.Add(after)
	d.EditedAt = d.Timestamp
	d.IsFromMe = true
	return d
}

func wa5Ingest(t *testing.T, s *MessageStore, d types.MessageDetails) IngestResult {
	t.Helper()
	got, err := s.IngestMessage("Club", d)
	require.NoError(t, err)
	return got
}

func wa5Search(t *testing.T, s *MessageStore, q string) []Message {
	t.Helper()
	rows, err := s.ListMessages(ListMessagesParams{Query: &q, Limit: 100})
	require.NoError(t, err)
	return rows
}

func TestWA5EventRevisionsAndReplay(t *testing.T) {
	base := wa5Message("group")
	start := base.Timestamp.Add(time.Hour)
	base.Event = &types.Event{Title: new("Obsolete"), Description: new("Climb"), Canceled: new(false), Start: &start,
		Location: &types.Location{Name: new("Outdated"), Address: new("High Street")}}
	change := wa5Edit(base, "change", time.Second)
	change.Event = &types.Event{Title: new("Ride"), Location: &types.Location{Name: new("Museum")}}
	cancel := wa5Edit(base, "cancel", 2*time.Second)
	cancel.Event = &types.Event{Canceled: new(true)}
	stale := wa5Edit(base, "stale", time.Millisecond)
	stale.Event = &types.Event{Title: new("Stale"), Canceled: new(false)}
	tie := wa5Edit(base, "z", 2*time.Second)
	tie.Event = &types.Event{Canceled: new(false)}
	for _, order := range [][]types.MessageDetails{
		{base, stale, change, tie, cancel}, {cancel, change, tie, stale, base}, {base, cancel, change, stale, tie},
	} {
		s := setupTestDB(t)
		later := wa5Message("group")
		later.ID, later.Content, later.Timestamp = "later", "Hello", start
		wa5Ingest(t, s, later)
		for _, d := range order {
			wa5Ingest(t, s, d)
		}
		for _, d := range order {
			require.False(t, wa5Ingest(t, s, d).Written)
		}
		rows := wa5Search(t, s, "Museum")
		require.Len(t, rows, 1)
		require.Equal(t, "Ride\nClimb\nMuseum\nHigh Street\n"+start.Format(time.RFC3339)+"\ncanceled", rows[0].Content)
		require.Empty(t, rows[0].MediaType)
		require.Equal(t, base.Timestamp, rows[0].Timestamp.UTC())
		require.Equal(t, base.Sender, rows[0].Sender)
		require.False(t, rows[0].IsFromMe)
		for _, q := range []string{"Obsolete", "Outdated", "Stale"} {
			require.Empty(t, wa5Search(t, s, q))
		}
		chats, err := s.ListChats(ListChatsParams{Limit: 10})
		require.NoError(t, err)
		require.Len(t, chats, 1)
		require.Equal(t, start, chats[0].LastMessageTime.UTC())
		var rev, scheduled int64
		var src, raw string
		var canceled bool
		require.NoError(t, s.db.QueryRow("SELECT revision_us,source_id,start_us,canceled,details FROM message_details WHERE kind='event'").Scan(&rev, &src, &scheduled, &canceled, &raw))
		require.Equal(t, cancel.EditedAt.UnixMicro(), rev)
		require.Equal(t, cancel.SourceID, src)
		require.Equal(t, start.UnixMicro(), scheduled)
		require.True(t, canceled)
		var event types.Event
		require.NoError(t, json.Unmarshal([]byte(raw), &event))
		require.Equal(t, rows[0].Content, event.SearchText())
		var n int
		require.NoError(t, s.db.QueryRow("SELECT count(*) FROM pending_edits").Scan(&n))
		require.Zero(t, n)
		reopen := wa5Edit(base, "reopen", 3*time.Second)
		reopen.Event = &types.Event{Canceled: new(false), Description: new("")}
		require.True(t, wa5Ingest(t, s, reopen).Written)
		require.Empty(t, wa5Search(t, s, "canceled"))
		require.Empty(t, wa5Search(t, s, "Climb"))
	}
}

func TestWA5ConcurrentPollEditsAndCascade(t *testing.T) {
	path := filepath.Join(t.TempDir(), "messages.db")
	a, err := NewMessageStore(path)
	require.NoError(t, err)
	defer a.Close()
	b, err := NewMessageStore(path)
	require.NoError(t, err)
	defer b.Close()
	other := wa5Message("other")
	other.Event = &types.Event{Title: new("Ride")}
	wa5Ingest(t, a, other)
	base := wa5Message("group")
	base.Poll = &types.Poll{Question: new("Which route?"), Options: []types.PollOption{{Name: new("Obsolete")}}, HideParticipantName: new(true)}
	replace := wa5Edit(base, "edit", time.Second)
	replace.Poll = &types.Poll{Options: []types.PollOption{{Name: new("Hills")}, {Name: new("Bay")}}}
	add := wa5Edit(base, "a", 2*time.Second)
	add.AddedOption = &types.PollOption{Name: new("River"), Hash: new("hash")}
	last := wa5Edit(base, "b", 3*time.Second)
	last.AddedOption = &types.PollOption{Name: new("Park")}
	first := wa5Edit(base, "early", time.Millisecond)
	first.AddedOption = &types.PollOption{Name: new("Gone")}
	require.False(t, wa5Ingest(t, a, last).Written)
	require.Empty(t, wa5Search(t, a, "Park"))
	var wg sync.WaitGroup
	for _, s := range []*MessageStore{a, b} {
		for _, d := range []types.MessageDetails{base, replace, add, last, first} {
			wg.Go(func() {
				_, err := s.IngestMessage("Club", d)
				if err != nil {
					t.Error(err)
				}
			})
		}
	}
	wg.Wait()
	require.False(t, wa5Ingest(t, a, add).Written)
	require.Empty(t, wa5Search(t, a, "Obsolete"))
	require.Empty(t, wa5Search(t, a, "Gone"))
	rows := wa5Search(t, b, "River")
	require.Len(t, rows, 1)
	require.Equal(t, "Which route?\nHills\nBay\nRiver\nPark", rows[0].Content)
	var raw string
	require.NoError(t, b.db.QueryRow("SELECT details FROM message_details WHERE kind='poll'").Scan(&raw))
	var poll types.Poll
	require.NoError(t, json.Unmarshal([]byte(raw), &poll))
	require.Equal(t, new(true), poll.HideParticipantName)
	require.Equal(t, new("hash"), poll.Options[2].Hash)
	require.Equal(t, rows[0].Content, poll.SearchText())
	_, err = a.db.Exec("DELETE FROM messages WHERE id='same' AND chat_jid='group'")
	require.NoError(t, err)
	var count int
	require.NoError(t, b.db.QueryRow("SELECT count(*) FROM message_details").Scan(&count))
	require.Equal(t, 1, count)
	require.Len(t, wa5Search(t, a, "Ride"), 1)
}

func TestWA5MediaReplayAndLateMapping(t *testing.T) {
	s := setupTestDB(t)
	base := wa5Message("123@lid")
	base.Content = "Picture"
	base.Media = &types.MediaInfo{Type: "image", URL: "url", Filename: "file", MimeType: "image/jpeg", DirectPath: "direct", MediaKey: []byte{1}, FileLength: 99, FileSHA256: []byte{2}, FileEncSHA256: []byte{3}}
	require.True(t, wa5Ingest(t, s, base).QueueMedia)
	require.NoError(t, s.MarkMediaDownloaded(base.ID, base.ChatJID, "local", base.Timestamp))
	mapping, _ := archiveFixture(t, "CREATE TABLE whatsmeow_lid_map(lid TEXT,pn TEXT); INSERT INTO whatsmeow_lid_map VALUES('123','456')")
	resolver, err := NewLIDResolver(mapping)
	require.NoError(t, err)
	s.SetLIDResolver(resolver)
	pn := "456@s.whatsapp.net"
	edit := wa5Edit(base, "edit", time.Second)
	edit.ChatJID, edit.Content = pn, "Edited"
	require.Equal(t, IngestResult{Written: true, ChatJID: base.ChatJID}, wa5Ingest(t, s, edit))
	base.Media = &types.MediaInfo{Type: "image"}
	require.False(t, wa5Ingest(t, s, base).Written)
	base.Media = nil
	require.False(t, wa5Ingest(t, s, base).Written)
	info, err := s.GetMessageForDownload(base.ID, nil)
	require.NoError(t, err)
	require.Equal(t, "Edited", info.Content)
	require.Equal(t, "image", info.MediaType)
	require.Equal(t, "direct", info.DirectPath)
	require.Equal(t, "url", info.URL)
	require.Equal(t, "file", info.Filename)
	require.Equal(t, "image/jpeg", info.MimeType)
	require.Equal(t, []byte{1}, info.MediaKey)
	require.Equal(t, []byte{2}, info.FileSHA256)
	require.Equal(t, []byte{3}, info.FileEncSHA256)
	require.Equal(t, uint64(99), info.FileLength)
	require.Equal(t, new("local"), info.LocalPath)
	require.Equal(t, base.Timestamp, info.DownloadedAt.UTC())
	invite := wa5Message(base.ChatJID)
	invite.ID = "invite"
	invite.Event = &types.Event{Title: new("Museum")}
	require.Equal(t, pn, wa5Ingest(t, s, invite).ChatJID)
	invite.ChatJID = pn
	require.False(t, wa5Ingest(t, s, invite).Written)
	for _, jid := range []string{base.ChatJID, pn} {
		rows, err := s.ListMessages(ListMessagesParams{ChatJID: &jid, Limit: 10})
		require.NoError(t, err)
		require.Len(t, rows, 2)
	}
}

func TestWA5Rollback(t *testing.T) {
	s := setupTestDB(t)
	base := wa5Message("group")
	base.Event = &types.Event{Title: new("Museum")}
	edit := wa5Edit(base, "change", time.Second)
	edit.Event = &types.Event{Title: new("Park")}
	wa5Ingest(t, s, edit)
	_, err := s.db.Exec("CREATE TRIGGER fail BEFORE INSERT ON message_details BEGIN SELECT RAISE(ABORT,'injected failure'); END")
	require.NoError(t, err)
	result, err := s.IngestMessage("Club", base)
	require.ErrorContains(t, err, "injected failure")
	require.Zero(t, result)
	require.Empty(t, wa5Search(t, s, ""))
	chats, err := s.ListChats(ListChatsParams{Limit: 10})
	require.NoError(t, err)
	require.Empty(t, chats)
	_, err = s.db.Exec("DROP TRIGGER fail")
	require.NoError(t, err)
	require.True(t, wa5Ingest(t, s, base).Written)
	require.Len(t, wa5Search(t, s, "Park"), 1)
	_, err = s.db.Exec("CREATE TRIGGER fail BEFORE UPDATE ON message_details BEGIN SELECT RAISE(ABORT,'injected failure'); END")
	require.NoError(t, err)
	edit.Event.Title = new("Shops")
	edit.EditedAt = edit.EditedAt.Add(time.Second)
	_, err = s.IngestMessage("Other", edit)
	require.ErrorContains(t, err, "injected failure")
	require.Empty(t, wa5Search(t, s, "Shops"))
	require.Equal(t, "Club", wa5Search(t, s, "Park")[0].ChatName)
}

func TestWA5LegacyRowsRequireActualReplay(t *testing.T) {
	path, _ := archiveFixture(t, legacySchema+legacyRows+"UPDATE messages SET content='' WHERE chat_jid='b'")
	s, err := NewMessageStore(path)
	require.NoError(t, err)
	defer s.Close()
	base := wa5Message("a")
	base.ID, base.SourceID = "42", "42"
	base.Event = &types.Event{Title: new("Museum")}
	require.False(t, wa5Ingest(t, s, base).Written)
	require.Len(t, wa5Search(t, s, "ride"), 1)
	require.Empty(t, wa5Search(t, s, "Museum"))
	base.ChatJID = "b"
	require.True(t, wa5Ingest(t, s, base).Written)
	rows := wa5Search(t, s, "Museum")
	require.Len(t, rows, 1)
	require.Equal(t, int64(200), rows[0].Timestamp.Unix())
	require.Equal(t, "bob", rows[0].Sender)
	require.True(t, rows[0].IsFromMe)
	require.False(t, wa5Ingest(t, s, base).Written)
}
