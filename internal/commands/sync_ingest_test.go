package commands

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/vicentereig/whatsapp-cli/internal/client"
	"github.com/vicentereig/whatsapp-cli/internal/output"
	"github.com/vicentereig/whatsapp-cli/internal/store"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	waTypes "go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

func wa5Live(id string, body *waE2E.Message) *events.Message {
	return &events.Message{Info: waTypes.MessageInfo{
		MessageSource: waTypes.MessageSource{Chat: waTypes.NewJID("900", waTypes.GroupServer), Sender: waTypes.NewJID("202", waTypes.DefaultUserServer), IsGroup: true},
		ID:            id, Timestamp: time.Unix(1700000000, 0).UTC(),
	}, Message: body}
}

func wa5History(messages ...*events.Message) *events.HistorySync {
	conv := &waHistorySync.Conversation{ID: new("900@g.us"), Name: new("Club")}
	for _, msg := range messages {
		conv.Messages = append(conv.Messages, &waHistorySync.HistorySyncMsg{Message: &waWeb.WebMessageInfo{
			Key:              &waCommon.MessageKey{ID: &msg.Info.ID, Participant: new(msg.Info.Sender.String())},
			MessageTimestamp: new(uint64(msg.Info.Timestamp.Unix())), Message: msg.Message,
		}})
	}
	return &events.HistorySync{Data: &waHistorySync.HistorySync{Conversations: []*waHistorySync.Conversation{conv}}}
}

func TestWA5SyncCrossSourceReplay(t *testing.T) {
	dir := t.TempDir()
	archive, err := store.NewMessageStore(filepath.Join(dir, "messages.db"))
	require.NoError(t, err)
	parser, err := client.NewWAClient(dir)
	require.NoError(t, err)
	defer parser.Disconnect()

	base := wa5Live("event", &waE2E.Message{EventMessage: &waE2E.EventMessage{Name: new("Ride"), Location: &waE2E.LocationMessage{Name: new("Old venue")}}})
	edit := func(id string, after time.Duration, e *waE2E.EventMessage) *events.Message {
		return wa5Live(id, &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
			Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(), Key: &waCommon.MessageKey{ID: new("event")},
			TimestampMS: new(base.Info.Timestamp.Add(after).UnixMilli()), EditedMessage: &waE2E.Message{EventMessage: e},
		}})
	}
	moved := edit("move", time.Second, &waE2E.EventMessage{Location: &waE2E.LocationMessage{Name: new("Museum")}})
	canceled := edit("cancel", 2*time.Second, &waE2E.EventMessage{IsCanceled: new(true)})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	mock := &MockWAClient{ParseWebMessageFunc: parser.ParseWebMessage, StartSyncFunc: func(_ context.Context, deliver func(any)) error {
		deliver(canceled) // No original yet, so no message to count.
		deliver(wa5History(base, moved))
		deliver(moved)
		deliver(wa5History(canceled, base, moved))
		deliver(base)
		cancel()
		return nil
	}}
	app := NewAppWithDeps(mock, archive, dir, "test")
	defer app.Close()
	require.JSONEq(t, `{"success":true,"data":{"synced":true,"messages_count":2},"error":null}`, app.Sync(ctx))
	rows, err := archive.ListMessages(store.ListMessagesParams{Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "Ride\nMuseum\ncanceled", rows[0].Content)
	require.Equal(t, "event", rows[0].ID)
	require.Equal(t, base.Info.Timestamp, rows[0].Timestamp.UTC())
}

func TestWA5SyncCommitFailureAndMediaQueue(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "messages.db")
	archive, err := store.NewMessageStore(path)
	require.NoError(t, err)
	db, err := sql.Open("sqlite3", path)
	require.NoError(t, err)
	defer db.Close()
	// The message INSERT succeeds. Only COMMIT fails.
	_, err = db.Exec(`CREATE TABLE fault (id TEXT REFERENCES chats(jid) DEFERRABLE INITIALLY DEFERRED);
		CREATE TRIGGER inject AFTER INSERT ON messages WHEN NEW.id='fail' BEGIN
			INSERT INTO fault VALUES ('missing');
		END;`)
	require.NoError(t, err)
	mapping := filepath.Join(dir, "mapping.db")
	identity, err := sql.Open("sqlite3", mapping)
	require.NoError(t, err)
	_, err = identity.Exec("CREATE TABLE whatsmeow_lid_map(lid TEXT,pn TEXT); INSERT INTO whatsmeow_lid_map VALUES('123','456')")
	require.NoError(t, err)
	require.NoError(t, identity.Close())
	resolver, err := store.NewLIDResolver(mapping)
	require.NoError(t, err)
	archive.SetLIDResolver(resolver)
	parser, err := client.NewWAClient(dir)
	require.NoError(t, err)
	defer parser.Disconnect()

	image := &waE2E.Message{ImageMessage: &waE2E.ImageMessage{DirectPath: new("direct"), MediaKey: []byte{1}}}
	ok := wa5Live("ok", image)
	ok.Info.Chat = waTypes.NewJID("123", waTypes.HiddenUserServer)
	ok.Info.IsGroup = false
	downloads := make(chan store.MessageDownloadInfo, 4)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	mock := &MockWAClient{ParseWebMessageFunc: parser.ParseWebMessage, StartSyncFunc: func(_ context.Context, deliver func(any)) error {
		deliver(ok)
		deliver(ok)
		select {
		case got := <-downloads:
			require.Equal(t, "456@s.whatsapp.net", got.ChatJID)
			require.Equal(t, "ok", got.ID)
		case <-ctx.Done():
			t.Fatal("committed download was not queued")
		}
		deliver(wa5History(wa5Live("fail", image), wa5Live("after", image)))
		deliver(wa5Live("late", image))
		return nil
	}}
	app := NewAppWithDeps(mock, archive, dir, "test")
	defer app.Close()
	app.mediaDownloader = func(_ context.Context, info store.MessageDownloadInfo, _ string) (int64, error) {
		downloads <- info
		return 1, nil
	}
	var result output.Result
	require.NoError(t, json.Unmarshal([]byte(app.Sync(ctx)), &result))
	require.NoError(t, ctx.Err())
	require.False(t, result.Success)
	require.Nil(t, result.Data)
	require.NotNil(t, result.Error)
	require.Contains(t, *result.Error, "messages committed 1")
	require.Contains(t, *result.Error, "commit message: FOREIGN KEY constraint failed")
	require.Empty(t, downloads)
	rows, err := archive.ListMessages(store.ListMessagesParams{Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "ok", rows[0].ID)
	chats, err := archive.ListChats(store.ListChatsParams{Limit: 10})
	require.NoError(t, err)
	require.Len(t, chats, 1)
	require.Equal(t, rows[0].ChatJID, chats[0].JID)
}
