package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/vicentereig/whatsapp-cli/internal/client"
	"github.com/vicentereig/whatsapp-cli/internal/commands"
	"github.com/vicentereig/whatsapp-cli/internal/store"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	waTypes "go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

func testFutureArchive(t *testing.T, binary string) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite3", filepath.Join(dir, "messages.db"))
	require.NoError(t, err)
	_, err = db.Exec("PRAGMA user_version=9999")
	require.NoError(t, err)
	require.NoError(t, db.Close())
	// chats list normally initializes a session but never connects to WhatsApp.
	response := archiveResult(t, binary, dir, false, "", "chats", "list")
	require.Contains(t, string(response["error"]), "unsupported schema version 9999")
	require.NoFileExists(t, filepath.Join(dir, "whatsapp.db"))
}

func legacyRideArchive(t *testing.T, dir string) {
	t.Helper()
	db, err := sql.Open("sqlite3", filepath.Join(dir, "messages.db"))
	require.NoError(t, err)
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE chats(jid TEXT PRIMARY KEY, name TEXT, last_message_time TIMESTAMP);
		CREATE TABLE messages(id TEXT, chat_jid TEXT, sender TEXT, content TEXT, timestamp TIMESTAMP,
			is_from_me BOOLEAN, media_type TEXT, filename TEXT, url TEXT, direct_path TEXT, mime_type TEXT,
			media_key BLOB, file_sha256 BLOB, file_enc_sha256 BLOB, file_length INTEGER,
			local_path TEXT, downloaded_at TIMESTAMP, PRIMARY KEY(id,chat_jid), FOREIGN KEY(chat_jid) REFERENCES chats(jid));
		INSERT INTO chats VALUES ('900@g.us','Club',100);
		INSERT INTO messages(id,chat_jid,sender,content,timestamp,is_from_me) VALUES
			('note','900@g.us','202','Bring water',100,0), ('unsupported','900@g.us','202','',90,0);
		INSERT INTO messages(id,chat_jid,sender,content,timestamp,is_from_me,media_type,mime_type,media_key,file_length,local_path,downloaded_at)
			VALUES ('photo','900@g.us','202','Club photo',80,0,'image','image/jpeg',x'0102',3,'media/photo.jpg',85);`)
	require.NoError(t, err)
	require.NoError(t, os.Mkdir(filepath.Join(dir, "media"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "media", "photo.jpg"), []byte{1, 2, 3}, 0600))
}

type rideSource struct {
	*client.WAClient
	deliverEvents func(func(any))
	stop          context.CancelFunc
}

func (s *rideSource) StartSync(_ context.Context, deliver func(any)) error {
	s.deliverEvents(deliver)
	s.stop()
	return nil
}

func (*rideSource) ResolveChatName(context.Context, string, any) string { return "Club" }

func (*rideSource) DecryptPollVote(context.Context, *events.Message) (*waE2E.PollVoteMessage, error) {
	return &waE2E.PollVoteMessage{SelectedOptions: whatsmeow.HashPollOptions([]string{"Towpath"})}, nil
}

// Feed identical stanzas to either sync entry point, including a replay of
// the original creation after cancellation and the same voter's vote twice.
func syncRide(t *testing.T, dir string, history bool) {
	t.Helper()
	const sent = 1700000000
	const group = "900@g.us"
	event := &waE2E.Message{EventMessage: &waE2E.EventMessage{Name: new("Ride"), StartTime: new(int64(sent + 3600)),
		Location: &waE2E.LocationMessage{Name: new("Old gate")}, IsCanceled: new(false)}}
	edit := func(delta int64, patch *waE2E.EventMessage) *waE2E.Message {
		return &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(),
			Key: &waCommon.MessageKey{ID: new("ride")}, TimestampMS: new((sent + delta) * 1000), EditedMessage: &waE2E.Message{EventMessage: patch}}}
	}
	poll := &waE2E.Message{PollCreationMessage: &waE2E.PollCreationMessage{Name: new("Route?"), HideParticipantName: new(true),
		Options: []*waE2E.PollCreationMessage_Option{{OptionName: new("Towpath")}, {OptionName: new("Road")}}}}
	vote := &waE2E.Message{PollUpdateMessage: &waE2E.PollUpdateMessage{PollCreationMessageKey: &waCommon.MessageKey{ID: new("route")},
		SenderTimestampMS: new(int64((sent + 3) * 1000)), Vote: &waE2E.PollEncValue{EncPayload: []byte("private")}}}
	archive, err := store.NewMessageStore(filepath.Join(dir, "messages.db"))
	require.NoError(t, err)
	parser, err := client.NewWAClient(dir)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	source := &rideSource{WAClient: parser, stop: cancel}
	source.deliverEvents = func(deliver func(any)) {
		for _, stanza := range []struct {
			id   string
			at   int64
			body *waE2E.Message
		}{
			{"ride", sent, event}, {"route", sent, poll}, {"cancel", sent + 2, edit(2, &waE2E.EventMessage{IsCanceled: new(true)})},
			{"move", sent + 1, edit(1, &waE2E.EventMessage{Location: &waE2E.LocationMessage{Name: new("Museum")}})},
			{"ride", sent, event}, {"vote", sent + 3, vote}, {"vote", sent + 3, vote},
		} {
			sender := "202"
			if stanza.id == "vote" {
				sender = "private-voter"
			}
			info := waTypes.MessageInfo{
				MessageSource: waTypes.MessageSource{
					Chat: waTypes.NewJID("900", waTypes.GroupServer), IsGroup: true,
					Sender: waTypes.NewJID(sender, waTypes.DefaultUserServer),
				},
				ID: stanza.id, Timestamp: time.Unix(stanza.at, 0),
			}
			if !history {
				deliver((&events.Message{Info: info, RawMessage: stanza.body}).UnwrapRaw())
				continue
			}
			web := &waWeb.WebMessageInfo{Key: &waCommon.MessageKey{ID: &stanza.id, Participant: new(info.Sender.String())}, MessageTimestamp: new(uint64(stanza.at)), Message: stanza.body}
			if stanza.id == "vote" {
				// History can carry plaintext vote metadata on the parent instead.
				web.Key.ID = new("route")
				web.Message = nil
				web.PollUpdates = []*waWeb.PollUpdate{{PollUpdateMessageKey: &waCommon.MessageKey{ID: new("vote"), Participant: new(info.Sender.String())},
					SenderTimestampMS: new(stanza.at * 1000), Vote: &waE2E.PollVoteMessage{SelectedOptions: whatsmeow.HashPollOptions([]string{"Towpath"})}}}
			}
			conv := &waHistorySync.Conversation{ID: new(group), Name: new("Club"), Messages: []*waHistorySync.HistorySyncMsg{{Message: web}}}
			deliver(&events.HistorySync{Data: &waHistorySync.HistorySync{Conversations: []*waHistorySync.Conversation{conv}}})
		}
	}
	app := commands.NewAppWithDeps(source, archive, dir, "test")
	defer app.Close()
	// Inspect sync diagnostics as well as the subprocess query envelopes.
	log, err := os.CreateTemp(t.TempDir(), "sync-stderr")
	require.NoError(t, err)
	defer log.Close()
	result := func() string {
		original := os.Stderr
		os.Stderr = log
		defer func() { os.Stderr = original }()
		return app.Sync(ctx)
	}()
	require.JSONEq(t, `{"success":true,"data":{"synced":true,"messages_count":5},"error":null}`, result)
	diagnostics, err := os.ReadFile(log.Name())
	require.NoError(t, err)
	for _, sensitive := range []string{"private", "900@g.us", "Museum", "Towpath"} {
		require.NotContains(t, string(diagnostics), sensitive)
	}
}

func testRideArchive(t *testing.T, binaries []string) {
	// Compare actual public JSON across origins, initial schemas and binaries.
	var wantEvents, wantPolls string
	for _, schema := range []string{"fresh", "v1.3.5"} {
		for _, source := range []string{"live", "history"} {
			t.Run(schema+"/"+source, func(t *testing.T) {
				dir := t.TempDir()
				if schema == "v1.3.5" {
					legacyRideArchive(t, dir)
				}
				first := archiveResult(t, binaries[0], dir, true, "messages.db schema upgraded from v0 to v3\n", "events", "list")
				require.JSONEq(t, "[]", string(first["data"]))
				syncRide(t, dir, source == "history")
				for _, binary := range binaries {
					query := func(args ...string) string {
						return string(runArchiveCommand(t, binary, dir, true, args...))
					}
					window := query("events", "list", "--after", "2023-11-14T23:13:20Z", "--before", "2023-11-14T23:13:21Z")
					polls := query("polls", "list")
					if wantEvents == "" {
						wantEvents, wantPolls = window, polls
					}
					require.JSONEq(t, wantEvents, window)
					require.JSONEq(t, wantPolls, polls)
					var ev, po []store.StructuredMessage
					require.NoError(t, json.Unmarshal([]byte(window), &ev))
					require.NoError(t, json.Unmarshal([]byte(polls), &po))
					require.Len(t, ev, 1)
					require.Len(t, po, 1)
					require.NotNil(t, ev[0].Event)
					require.NotNil(t, ev[0].Event.Location)
					require.Equal(t, new(true), ev[0].Event.Canceled)
					require.Equal(t, new("Museum"), ev[0].Event.Location.Name)
					require.Equal(t, "unavailable", ev[0].Responses.Availability)
					require.Nil(t, ev[0].Responses.Total)
					require.Equal(t, "observed", po[0].Responses.Availability)
					require.Equal(t, new(1), po[0].Responses.Total)
					require.Equal(t, []*int{new(1), new(0)}, po[0].Responses.OptionCounts)
					for queryText, id := range map[string]string{"Museum": "ride", "Towpath": "route"} {
						var hits []store.Message
						require.NoError(t, json.Unmarshal([]byte(query("messages", "search", "--query", queryText)), &hits))
						require.Len(t, hits, 1)
						require.Equal(t, id, hits[0].ID)
						require.Equal(t, "900@g.us", hits[0].ChatJID)
						require.Equal(t, int64(1700000000), hits[0].Timestamp.Unix())
					}
					require.JSONEq(t, "null", query("messages", "search", "--query", "Old gate"))
				}
				if schema == "v1.3.5" {
					verifyLegacyRideRows(t, dir)
				}
			})
		}
	}
}

func verifyLegacyRideRows(t *testing.T, dir string) {
	t.Helper()
	s, err := store.NewMessageStore(filepath.Join(dir, "messages.db"))
	require.NoError(t, err)
	defer s.Close()
	for id, want := range map[string]string{"photo": "Club photo", "note": "Bring water", "unsupported": ""} {
		m, err := s.GetMessageForDownload(id, nil)
		require.NoError(t, err)
		require.Equal(t, want, m.Content)
		if id == "photo" {
			require.Equal(t, new("media/photo.jpg"), m.LocalPath)
			require.NotNil(t, m.DownloadedAt)
			require.Equal(t, int64(85), m.DownloadedAt.Unix())
			require.Equal(t, []byte{1, 2}, m.MediaKey)
			require.Equal(t, "image/jpeg", m.MimeType)
			require.Equal(t, uint64(3), m.FileLength)
			data, err := os.ReadFile(filepath.Join(dir, *m.LocalPath))
			require.NoError(t, err)
			require.Equal(t, []byte{1, 2, 3}, data)
		}
	}
}
