package commands

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/vicentereig/whatsapp-cli/internal/client"
	"github.com/vicentereig/whatsapp-cli/internal/store"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	waTypes "go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

func TestWA4SyncContinuesAfterMalformedHistoryAndUnavailableEdit(t *testing.T) {
	dir := t.TempDir()
	archive, err := store.NewMessageStore(filepath.Join(dir, "messages.db"))
	require.NoError(t, err)
	// Use the pinned parser with a fresh, unpaired device. Only the mock
	// receives StartSync, so the test never connects or downloads media.
	parser, err := client.NewWAClient(dir)
	require.NoError(t, err)
	defer parser.Disconnect()

	chat := waTypes.NewJID("900", waTypes.GroupServer)
	sender := waTypes.NewJID("202", waTypes.DefaultUserServer)
	sent := time.Unix(1700000000, 0).UTC()
	history := func(id string, body *waE2E.Message) *waHistorySync.HistorySyncMsg {
		return &waHistorySync.HistorySyncMsg{Message: &waWeb.WebMessageInfo{
			Key:              &waCommon.MessageKey{ID: &id, Participant: new(sender.String())},
			MessageTimestamp: new(uint64(sent.Unix())), Message: body,
		}}
	}
	invite := &waE2E.Message{EphemeralMessage: &waE2E.FutureProofMessage{Message: &waE2E.Message{
		EventMessage: &waE2E.EventMessage{Name: new("Ride"), Location: &waE2E.LocationMessage{Name: new("Museum")}},
	}}}
	poll := &waE2E.Message{PollCreationMessageV4: &waE2E.FutureProofMessage{Message: &waE2E.Message{
		PollCreationMessageV3: &waE2E.PollCreationMessage{Name: new("Route?"), Options: []*waE2E.PollCreationMessage_Option{
			{OptionName: new("River")}, {OptionName: new("Hills")},
		}},
	}}}
	noSender, noTime := history("no-sender", invite), history("no-time", invite)
	noSender.Message.Key.Participant = nil
	noTime.Message.MessageTimestamp = nil
	encrypted := history("change", &waE2E.Message{SecretEncryptedMessage: &waE2E.SecretEncryptedMessage{
		SecretEncType: waE2E.SecretEncryptedMessage_EVENT_EDIT.Enum(), TargetMessageKey: &waCommon.MessageKey{ID: new("history")},
	}})
	conv := &waHistorySync.Conversation{ID: new(chat.String()), Name: new("Club"), Messages: []*waHistorySync.HistorySyncMsg{
		nil, {}, history("history", invite), noSender, noTime, encrypted,
		history("unsupported", &waE2E.Message{}), history("poll", poll),
	}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	decryptCalled := false
	mock := &MockWAClient{
		ParseWebMessageFunc: parser.ParseWebMessage,
		DecryptSecretEncryptedMessageFunc: func(_ context.Context, evt *events.Message) (*waE2E.Message, error) {
			decryptCalled = true
			require.Same(t, encrypted.Message, evt.SourceWebMsg)
			return nil, errors.New("unavailable key")
		},
		StartSyncFunc: func(_ context.Context, deliver func(interface{})) error {
			deliver(&events.Message{Info: waTypes.MessageInfo{
				MessageSource: waTypes.MessageSource{Chat: chat, Sender: sender, IsGroup: true},
				ID:            "live", Timestamp: sent,
			}, Message: invite})
			deliver(&events.HistorySync{})
			deliver(&events.HistorySync{Data: &waHistorySync.HistorySync{Conversations: []*waHistorySync.Conversation{nil, conv}}})
			cancel()
			return nil
		},
	}
	app := NewAppWithDeps(mock, archive, dir, "test")
	defer app.Close()
	var result struct {
		Success bool
		Data    struct {
			Count int `json:"messages_count"`
		}
	}
	require.NoError(t, json.Unmarshal([]byte(app.Sync(ctx)), &result))
	require.True(t, result.Success)
	require.Equal(t, 3, result.Data.Count)
	require.True(t, decryptCalled)

	rows, err := archive.ListMessages(store.ListMessagesParams{Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 3)
	content := make(map[string]string)
	for _, row := range rows {
		require.Equal(t, chat.String(), row.ChatJID)
		require.Equal(t, sender.User, row.Sender)
		require.Equal(t, sent, row.Timestamp.UTC())
		require.Empty(t, row.MediaType)
		content[row.ID] = row.Content
	}
	require.Equal(t, "Ride\nMuseum", content["history"])
	require.Equal(t, content["history"], content["live"])
	require.Equal(t, "Route?\nRiver\nHills", content["poll"])
}
