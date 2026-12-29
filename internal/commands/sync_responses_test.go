package commands

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/vicentereig/whatsapp-cli/internal/client"
	"github.com/vicentereig/whatsapp-cli/internal/store"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waWeb"
	waTypes "go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestWA6SyncResponses(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "messages.db")
	archive, err := store.NewMessageStore(path)
	require.NoError(t, err)
	db, err := sql.Open("sqlite3", path)
	require.NoError(t, err)
	defer db.Close()
	parser, err := client.NewWAClient(dir)
	require.NoError(t, err)
	defer parser.Disconnect()

	check := func(id, want string) {
		t.Helper()
		var summary, state string
		require.NoError(t, db.QueryRow("SELECT summary,state FROM response_state WHERE id=? AND chat_jid='900@g.us'", id).Scan(&summary, &state))
		require.JSONEq(t, want, summary)
		for _, bad := range []string{"998877", "private", "secret"} {
			require.NotContains(t, state+summary, bad)
		}
	}
	voter := waTypes.NewJID("998877", waTypes.DefaultUserServer)
	key := func(id string) *waCommon.MessageKey {
		return &waCommon.MessageKey{ID: &id, Participant: new(voter.String())}
	}
	vote := func(option string) *waE2E.PollVoteMessage {
		return &waE2E.PollVoteMessage{SelectedOptions: whatsmeow.HashPollOptions([]string{option})}
	}
	poll := wa5Live("poll", &waE2E.Message{PollCreationMessage: &waE2E.PollCreationMessage{
		Name: new("Route"), HideParticipantName: new(true), EncKey: []byte("secret"),
		Options: []*waE2E.PollCreationMessage_Option{{OptionName: new("River")}, {OptionName: new("Hills")}},
	}})
	history := wa5History(poll)
	web := history.Data.Conversations[0].Messages[0].Message
	web.PollUpdates = []*waWeb.PollUpdate{{PollUpdateMessageKey: key("private"), Vote: vote("River"), ServerTimestampMS: new(int64(10))}}
	live := func(id string, ms int64) *events.Message {
		m := wa5Live(id, &waE2E.Message{PollUpdateMessage: &waE2E.PollUpdateMessage{
			PollCreationMessageKey: &waCommon.MessageKey{ID: new("poll")}, SenderTimestampMS: &ms,
			Vote: &waE2E.PollEncValue{EncPayload: []byte("secret")},
		}})
		m.Info.Sender = voter
		return m
	}
	event := wa5Live("event", &waE2E.Message{EventMessage: &waE2E.EventMessage{Name: new("Ride")}})
	encrypted := wa5Live("encrypted", &waE2E.Message{EncEventResponseMessage: &waE2E.EncEventResponseMessage{
		EventCreationMessageKey: &waCommon.MessageKey{ID: new("event")}, EncPayload: []byte("secret"),
	}})
	encrypted.Info.Sender = voter
	encrypted.Info.Timestamp = time.UnixMilli(1000)
	rsvps := wa5History(event)
	info := rsvps.Data.Conversations[0].Messages[0].Message
	info.Message = nil // response metadata can arrive without a fresh parent body
	info.EventResponses = []*waWeb.EventResponse{
		{EventResponseMessageKey: key("encrypted"), TimestampMS: new(int64(1000)), EventResponseMessage: &waE2E.EventResponseMessage{Response: waE2E.EventResponseMessage_GOING.Enum()}},
		{EventResponseMessageKey: key("old"), TimestampMS: new(int64(900)), EventResponseMessage: &waE2E.EventResponseMessage{Response: waE2E.EventResponseMessage_NOT_GOING.Enum()}},
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	mock := &MockWAClient{ParseWebMessageFunc: parser.ParseWebMessage, DecryptPollVoteFunc: func(_ context.Context, evt *events.Message) (*waE2E.PollVoteMessage, error) {
		switch evt.Info.ID {
		case "missing":
			return nil, errors.New("secret 998877")
		case "withdraw":
			return &waE2E.PollVoteMessage{}, nil
		default:
			return vote("Hills"), nil
		}
	}, StartSyncFunc: func(_ context.Context, deliver func(any)) error {
		// A mismatched parent with a body must obey the same group boundary
		// as metadata-only history, even when both groups use the same ID.
		foreign := proto.CloneOf(history.Data)
		parent := foreign.Conversations[0].Messages[0].Message
		parent.Key.RemoteJID = new("901@g.us")
		parent.PollUpdates[0].PollUpdateMessageKey.Participant = new("878787@s.whatsapp.net")
		deliver(&events.HistorySync{Data: foreign})
		deliver(history)
		check("poll", `{"availability":"observed","total":1,"option_counts":[1,0]}`)
		deliver(live("missing", 20))
		check("poll", `{"availability":"unavailable","total":null,"option_counts":[null,null],"reasons":["unavailable_vote"]}`)
		deliver(live("change", 30))
		deliver(live("change", 30))
		deliver(history)
		check("poll", `{"availability":"observed","total":1,"option_counts":[0,1]}`)
		query := "Hills (1 vote)"
		found, err := archive.ListMessages(store.ListMessagesParams{Query: &query, Limit: 1})
		require.NoError(t, err)
		require.Len(t, found, 1)
		deliver(live("withdraw", 40))
		deliver(live("change", 30))
		check("poll", `{"availability":"observed","total":0,"option_counts":[0,0]}`)

		deliver(encrypted)
		deliver(event)
		check("event", `{"availability":"unavailable","total":null,"rsvps":{"going":null,"not_going":null,"maybe":null},"reasons":["unsupported_encrypted_rsvp"]}`)
		info.EventAdditionalMetadata = &waWeb.EventAdditionalMetadata{IsStale: new(true)}
		deliver(rsvps)
		info.EventAdditionalMetadata = nil
		deliver(rsvps)
		deliver(encrypted)
		check("event", `{"availability":"observed","total":1,"rsvps":{"going":1,"not_going":0,"maybe":0}}`)
		info.EventInviteAdditionalMetadata = &waWeb.EventInviteAdditionalMetadata{SelfRsvpStatus: waWeb.EventInviteAdditionalMetadata_MAYBE.Enum(), SelfInviteeLastUpdatedTSUsec: new(int64(2000000))}
		deliver(rsvps)
		check("event", `{"availability":"observed","total":2,"rsvps":{"going":1,"not_going":0,"maybe":1}}`)
		info.EventInviteAdditionalMetadata.SelfRsvpStatus = waWeb.EventInviteAdditionalMetadata_NO_RESPONSE.Enum()
		info.EventInviteAdditionalMetadata.SelfInviteeLastUpdatedTSUsec = new(int64(3000000))
		deliver(rsvps)
		check("event", `{"availability":"observed","total":1,"rsvps":{"going":1,"not_going":0,"maybe":0}}`)
		cancel()
		return nil
	}}
	app := NewAppWithDeps(mock, archive, dir, "test")
	defer app.Close()
	result := app.Sync(ctx)
	require.JSONEq(t, `{"success":true,"data":{"synced":true,"messages_count":8},"error":null}`, result)
	rows, err := archive.ListMessages(store.ListMessagesParams{Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 2)
	raw, err := json.Marshal(rows)
	require.NoError(t, err)
	for _, bad := range []string{"998877", "private", "secret", "Hills (1 vote)"} {
		require.NotContains(t, string(raw), bad)
	}
}
