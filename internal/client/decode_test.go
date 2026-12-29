package client

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/vicentereig/whatsapp-cli/internal/store"
	"github.com/vicentereig/whatsapp-cli/internal/types"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waWeb"
	waStore "go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
	waTypes "go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func offlineParser() *WAClient {
	self := waTypes.NewJID("101", waTypes.DefaultUserServer)
	return &WAClient{client: &whatsmeow.Client{Store: &waStore.Device{ID: &self, MsgSecrets: &waStore.NoopStore{}}}}
}

func liveFixture(body *waE2E.Message) *events.Message {
	return (&events.Message{
		Info: waTypes.MessageInfo{
			MessageSource: waTypes.MessageSource{
				Chat: waTypes.NewJID("900", waTypes.GroupServer), IsGroup: true,
				Sender: waTypes.NewJID("202", waTypes.DefaultUserServer),
			},
			ID: "source", Timestamp: time.Unix(1700000000, 0),
		},
		RawMessage: body,
	}).UnwrapRaw()
}

// Exercise both whatsmeow entry points. History may replace the stanza ID
// during parsing, so comparing only the unwrapped bodies would miss a bug.
func decodeBoth(t *testing.T, body *waE2E.Message, decrypt DecryptEdit) *types.MessageDetails {
	t.Helper()
	live := liveFixture(body)
	web := &waWeb.WebMessageInfo{
		Key:              &waCommon.MessageKey{ID: new("source"), Participant: new("202@s.whatsapp.net")},
		MessageTimestamp: new(uint64(1700000000)), Message: body,
		MessageSecret: []byte("secret"), EventResponses: []*waWeb.EventResponse{{}},
		PollUpdates: []*waWeb.PollUpdate{{}},
	}
	wire, err := proto.Marshal(web)
	require.NoError(t, err)
	var received waWeb.WebMessageInfo
	require.NoError(t, proto.Unmarshal(wire, &received))
	history, err := offlineParser().ParseWebMessage("900@g.us", &received)
	require.NoError(t, err)
	require.Same(t, &received, history.SourceWebMsg)
	want, err := DecodeMessage(t.Context(), live, decrypt, nil)
	require.NoError(t, err)
	require.NotNil(t, want)
	got, err := DecodeMessage(t.Context(), history, decrypt, nil)
	require.NoError(t, err)
	require.Equal(t, want, got)
	require.Equal(t, "202", got.Sender)
	require.Equal(t, "900@g.us", got.ChatJID)
	require.Equal(t, "source", got.SourceID)
	require.Equal(t, time.Unix(1700000000, 0).UTC(), got.Timestamp)
	return got
}

func TestWA4EventParity(t *testing.T) {
	body := &waE2E.Message{EventMessage: &waE2E.EventMessage{
		Name: new("Ride"), Description: new("Meet outside"), IsCanceled: new(false),
		StartTime: new(int64(1735689600)), EndTime: new(int64(1735693200)),
		HasReminder: new(true), ReminderOffsetSec: new(int64(900)), JoinLink: new("https://example.test/ride"),
		Location: &waE2E.LocationMessage{Name: new("Museum"), Address: new("North gate"),
			DegreesLatitude: new(0.0), DegreesLongitude: new(-1.5)},
	}}
	d := decodeBoth(t, &waE2E.Message{DeviceSentMessage: &waE2E.DeviceSentMessage{Message: &waE2E.Message{EphemeralMessage: &waE2E.FutureProofMessage{Message: body}}}}, nil)
	require.Equal(t, "source", d.ID)
	require.False(t, d.IsEdit)
	require.Nil(t, d.Media)
	require.Equal(t, "Ride\nMeet outside\nMuseum\nNorth gate\n2025-01-01T00:00:00Z\n2025-01-01T01:00:00Z\nhttps://example.test/ride", d.Content)
	require.Equal(t, new(false), d.Event.Canceled)
	require.Equal(t, new(true), d.Event.HasReminder)
	require.Equal(t, new(int64(900)), d.Event.ReminderOffsetSec)
	require.Nil(t, d.Event.ExtraGuestsAllowed)
	require.Equal(t, new(0.0), d.Event.Location.Latitude)
	require.Equal(t, new(-1.5), d.Event.Location.Longitude)

	d = decodeBoth(t, &waE2E.Message{EventInviteMessage: &waE2E.EventInviteMessage{
		EventTitle: new("Dinner"), Status: waE2E.EventInviteMessage_CANCELED.Enum(),
		LocationName: new("Cafe"), LastUpdatedTSUsec: new(int64(1700000000123456)),
	}}, nil)
	require.Equal(t, new(true), d.Event.Canceled)
	require.Nil(t, d.Event.Start)
	require.Equal(t, "Dinner\nCafe\ncanceled", d.Content)
	require.Equal(t, time.UnixMicro(1700000000123456).UTC(), d.EditedAt)
}

func TestWA4PollVersionParity(t *testing.T) {
	p := &waE2E.PollCreationMessage{
		Name: new("When?"), SelectableOptionsCount: new(uint32(0)), HideParticipantName: new(true),
		AllowAddOption: new(false), EncKey: []byte("secret"), EndTime: new(int64(1735689600)),
		Options: []*waE2E.PollCreationMessage_Option{
			{OptionName: new("Late"), OptionHash: new("hash")},
			{OptionDatetime: new(int64(1735693200123))}, {OptionName: new("Early")},
		},
	}
	for name, msg := range map[string]*waE2E.Message{
		"v1": {PollCreationMessage: p},
		"v2": {PollCreationMessageV2: p},
		"v3": {PollCreationMessageV3: p},
		"v4": {PollCreationMessageV4: &waE2E.FutureProofMessage{Message: &waE2E.Message{PollCreationMessageV3: p}}},
		"v5": {PollCreationMessageV5: p},
		"v6": {PollCreationMessageV6: p},
	} {
		t.Run(name, func(t *testing.T) {
			d := decodeBoth(t, msg, nil)
			require.Equal(t, "When?\nLate\n2025-01-01T01:00:00.123Z\nEarly\n2025-01-01T00:00:00Z", d.Content)
			require.Len(t, d.Poll.Options, 3)
			require.Equal(t, new("hash"), d.Poll.Options[0].Hash)
			require.Nil(t, d.Poll.Options[1].Name)
			require.Equal(t, new(uint32(0)), d.Poll.SelectableOptionsCount)
			require.Equal(t, new(true), d.Poll.HideParticipantName)
			require.Equal(t, new(false), d.Poll.AllowAddOption)
			require.Nil(t, d.Poll.ShuffleOptions)
			data, err := json.Marshal(d.Poll)
			require.NoError(t, err)
			require.NotContains(t, string(data), "secret")
			require.NotContains(t, string(data), "c2VjcmV0")
		})
	}
}

func TestWA4ProtocolEditParity(t *testing.T) {
	edit := &waE2E.ProtocolMessage{
		Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(), Key: &waCommon.MessageKey{ID: new("original"), RemoteJID: new("900@g.us")},
		TimestampMS: new(int64(1700000000456)),
	}
	for _, canceled := range []bool{true, false} {
		edit.EditedMessage = &waE2E.Message{EventMessage: &waE2E.EventMessage{IsCanceled: &canceled}}
		d := decodeBoth(t, &waE2E.Message{EditedMessage: &waE2E.FutureProofMessage{Message: &waE2E.Message{ProtocolMessage: edit}}}, nil)
		require.True(t, d.IsEdit)
		require.Equal(t, "original", d.ID)
		require.Equal(t, time.UnixMilli(1700000000456).UTC(), d.EditedAt)
		require.Equal(t, &canceled, d.Event.Canceled)
		require.Nil(t, d.Event.Title)
	}
	edit.EditedMessage = &waE2E.Message{PollCreationMessageV6: &waE2E.PollCreationMessage{HideParticipantName: new(false)}}
	d := decodeBoth(t, &waE2E.Message{ProtocolMessage: edit}, nil)
	require.Equal(t, new(false), d.Poll.HideParticipantName)
	require.Nil(t, d.Poll.Question)
	require.Nil(t, d.Poll.Options)
}

func TestWA4EncryptedEditsAndOptionParity(t *testing.T) {
	target := &waCommon.MessageKey{ID: new("original"), FromMe: new(true)}
	add := &waE2E.PollAddOptionMessage{AddOption: &waE2E.PollCreationMessage_Option{OptionName: new("Extra")}}
	for kind, plain := range map[waE2E.SecretEncryptedMessage_SecretEncType]*waE2E.Message{
		waE2E.SecretEncryptedMessage_EVENT_EDIT:      {EventMessage: &waE2E.EventMessage{IsCanceled: new(true)}},
		waE2E.SecretEncryptedMessage_MESSAGE_EDIT:    {Conversation: new("Changed")},
		waE2E.SecretEncryptedMessage_POLL_EDIT:       {PollCreationMessage: &waE2E.PollCreationMessage{Name: new("Updated?")}},
		waE2E.SecretEncryptedMessage_POLL_ADD_OPTION: {PollAddOptionMessage: add},
	} {
		t.Run(kind.String(), func(t *testing.T) {
			enc := &waE2E.SecretEncryptedMessage{TargetMessageKey: target, SecretEncType: kind.Enum(), EncIV: make([]byte, 12)}
			body := &waE2E.Message{EphemeralMessage: &waE2E.FutureProofMessage{Message: &waE2E.Message{SecretEncryptedMessage: enc}}}
			d := decodeBoth(t, body, func(_ context.Context, evt *events.Message) (*waE2E.Message, error) {
				require.True(t, proto.Equal(enc, evt.Message.GetSecretEncryptedMessage()))
				return plain, nil
			})
			require.True(t, d.IsEdit)
			require.Equal(t, "original", d.ID)
			require.Equal(t, d.Timestamp, d.EditedAt)
			if plain.PollAddOptionMessage != nil {
				require.Equal(t, new("Extra"), d.AddedOption.Name)
				require.Nil(t, d.Poll)
			}
			for _, iv := range [][]byte{enc.EncIV, {1}} {
				enc.EncIV = iv
				d, err := DecodeMessage(t.Context(), liveFixture(body), offlineParser().DecryptSecretEncryptedMessage, nil)
				require.ErrorIs(t, err, ErrEditUnavailable)
				require.Nil(t, d)
			}
		})
	}
	add.PollCreationMessageKey = target
	d := decodeBoth(t, &waE2E.Message{PollAddOptionMessage: add}, nil)
	require.Equal(t, "original", d.ID)
	require.True(t, d.IsEdit)
	require.Equal(t, new("Extra"), d.AddedOption.Name)
}

func TestWA4TextAndMediaParity(t *testing.T) {
	for name, tc := range map[string]struct {
		body           *waE2E.Message
		content, media string
	}{
		"text":     {&waE2E.Message{Conversation: new("body")}, "body", ""},
		"extended": {&waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: new("body")}}, "body", ""},
		"image":    {&waE2E.Message{ImageMessage: &waE2E.ImageMessage{MediaKey: []byte{42}}}, "", "image"},
		"video":    {&waE2E.Message{VideoMessage: &waE2E.VideoMessage{Caption: new("clip")}}, "clip", "video"},
		"audio":    {&waE2E.Message{AudioMessage: &waE2E.AudioMessage{}}, "[Audio]", "audio"},
		"document": {&waE2E.Message{DocumentWithCaptionMessage: &waE2E.FutureProofMessage{
			Message: &waE2E.Message{DocumentMessage: &waE2E.DocumentMessage{FileName: new("file.txt"), Caption: new("notes")}},
		}}, "notes", "document"},
	} {
		t.Run(name, func(t *testing.T) {
			d := decodeBoth(t, tc.body, nil)
			require.Equal(t, tc.content, d.Content)
			if tc.media == "" {
				require.Nil(t, d.Media)
				return
			}
			require.Equal(t, tc.media, d.Media.Type)
			if tc.media == "document" {
				require.Equal(t, "file.txt", d.Media.Filename)
			}
			if tc.media == "image" {
				tc.body.ImageMessage.MediaKey[0] = 0
				require.Equal(t, []byte{42}, d.Media.MediaKey)
			}
		})
	}
}

func TestWA4HistorySenderAndTimestamp(t *testing.T) {
	parser := offlineParser()
	web := &waWeb.WebMessageInfo{
		Key: &waCommon.MessageKey{ID: new("message")}, Message: &waE2E.Message{Conversation: new("body")},
		MessageTimestamp: new(uint64(1700000000)),
	}
	_, err := parser.ParseWebMessage("900@g.us", web)
	require.Error(t, err, "missing group participant")
	web.Key.FromMe = new(true)
	for _, chat := range []string{"900@g.us", "303@s.whatsapp.net"} {
		evt, err := parser.ParseWebMessage(chat, web)
		require.NoError(t, err)
		d, err := DecodeMessage(t.Context(), evt, nil, nil)
		require.NoError(t, err)
		require.True(t, d.IsFromMe)
		require.Equal(t, "101", d.Sender)
		require.Equal(t, chat, d.ChatJID)
	}
	web.MessageTimestamp = nil
	_, err = parser.ParseWebMessage("900@g.us", web)
	require.ErrorIs(t, err, ErrMalformedMessage)
}

func TestWA4RejectMalformedAndSkipUnsupported(t *testing.T) {
	text := &waE2E.Message{Conversation: new("body")}
	noSender, noTime := liveFixture(text), liveFixture(text)
	noSender.Info.Sender = waTypes.EmptyJID
	noTime.Info.Timestamp = time.Time{}
	for _, evt := range []*events.Message{
		nil, noSender, noTime, liveFixture(nil),
		liveFixture(&waE2E.Message{EditedMessage: &waE2E.FutureProofMessage{Message: text}}),
		liveFixture(&waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
			Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(), EditedMessage: text,
			Key: &waCommon.MessageKey{RemoteJID: new("other@g.us"), ID: new("original")},
		}}),
		liveFixture(&waE2E.Message{PollCreationMessageV4: &waE2E.FutureProofMessage{}}),
		liveFixture(&waE2E.Message{PollAddOptionMessage: &waE2E.PollAddOptionMessage{}}),
	} {
		d, err := DecodeMessage(t.Context(), evt, nil, nil)
		require.ErrorIs(t, err, ErrMalformedMessage)
		require.Nil(t, d)
	}
	for _, msg := range []*waE2E.Message{
		{}, {ReactionMessage: &waE2E.ReactionMessage{}}, {PollUpdateMessage: &waE2E.PollUpdateMessage{}},
		{EncEventResponseMessage: &waE2E.EncEventResponseMessage{}},
	} {
		d, err := DecodeMessage(t.Context(), liveFixture(msg), nil, nil)
		require.NoError(t, err)
		require.Nil(t, d)
	}
}

func TestWA4NewsletterPreservesOriginalTime(t *testing.T) {
	evt := liveFixture(&waE2E.Message{Conversation: new("edited")})
	evt.NewsletterMeta = &events.NewsletterMessageMeta{OriginalTS: time.Unix(1600000000, 0), EditTS: time.Unix(1700000000, 123000000)}
	d, err := DecodeMessage(t.Context(), evt, nil, nil)
	require.NoError(t, err)
	require.True(t, d.IsEdit)
	require.Equal(t, evt.NewsletterMeta.OriginalTS.UTC(), d.Timestamp)
	require.Equal(t, evt.NewsletterMeta.EditTS.UTC(), d.EditedAt)
}

func TestWA8HistoryAcceptsMappedChatKey(t *testing.T) {
	w, err := NewWAClient(t.TempDir())
	require.NoError(t, err)
	device := w.client.Store
	container := device.Container.(*sqlstore.Container)
	defer container.Close()
	// An unpaired test device can use the same local mapping store as a paired one.
	device.LIDs = container.LIDMap
	lid := waTypes.NewJID("123", waTypes.HiddenUserServer)
	phone := waTypes.NewJID("456", waTypes.DefaultUserServer)
	require.NoError(t, device.LIDs.PutLIDMapping(t.Context(), lid, phone))
	web := &waWeb.WebMessageInfo{Key: &waCommon.MessageKey{ID: new("ride")}, MessageTimestamp: new(uint64(100)), Message: &waE2E.Message{EventMessage: &waE2E.EventMessage{Name: new("Ride")}}}
	for _, pair := range [][2]waTypes.JID{{lid, phone}, {phone, lid}} {
		web.Key.RemoteJID = new(pair[1].String())
		msg, err := w.ParseWebMessage(pair[0].String(), web)
		require.NoError(t, err)
		require.Equal(t, pair[0], msg.Info.Chat)
		web.Key.RemoteJID = new("789@lid")
		_, err = w.ParseWebMessage(pair[0].String(), web)
		require.ErrorIs(t, err, ErrMalformedMessage)
	}
}

func TestWA2MappedEditAndResponsesReachArchivedPoll(t *testing.T) {
	dir := t.TempDir()
	w, err := NewWAClient(dir)
	require.NoError(t, err)
	device := w.client.Store
	container := device.Container.(*sqlstore.Container)
	defer container.Close()
	device.LIDs = container.LIDMap
	lid := waTypes.NewJID("123", waTypes.HiddenUserServer)
	phone := waTypes.NewJID("456", waTypes.DefaultUserServer)
	require.NoError(t, device.LIDs.PutLIDMapping(t.Context(), lid, phone))
	archive, err := store.NewMessageStore(filepath.Join(dir, "messages.db"))
	require.NoError(t, err)
	defer archive.Close()
	ctx := t.Context()
	chat := phone.String()
	key := &waCommon.MessageKey{ID: new("poll"), RemoteJID: new(lid.String())}
	base := liveFixture(&waE2E.Message{PollCreationMessage: &waE2E.PollCreationMessage{Name: new("Route"), Options: []*waE2E.PollCreationMessage_Option{{OptionName: new("River")}}}})
	base.Info.Chat, base.Info.ID = phone, key.GetID()
	write := func(d *types.MessageDetails) {
		t.Helper()
		require.NotNil(t, d)
		_, err := archive.IngestMessage("", *d)
		require.NoError(t, err)
	}
	d, err := DecodeMessage(ctx, base, nil, w.IsChatAlias)
	require.NoError(t, err)
	write(d)

	edit := liveFixture(&waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(), Key: key, EditedMessage: &waE2E.Message{PollCreationMessage: &waE2E.PollCreationMessage{Name: new("Sunday route")}}}})
	edit.Info.Chat = phone
	d, err = DecodeMessage(ctx, edit, nil, w.IsChatAlias)
	require.NoError(t, err)
	write(d)

	vote := &waE2E.PollVoteMessage{SelectedOptions: whatsmeow.HashPollOptions([]string{"River"})}
	web := &waWeb.WebMessageInfo{Key: key, MessageTimestamp: new(uint64(100)), PollUpdates: []*waWeb.PollUpdate{{
		PollUpdateMessageKey: &waCommon.MessageKey{ID: new("vote"), RemoteJID: new(lid.String())}, SenderTimestampMS: new(int64(100)), Vote: vote,
	}}}
	write(HistoryResponses(chat, web, nil, w.IsChatAlias))
	check := func(total int) {
		t.Helper()
		rows, err := archive.ListStructured(store.ListStructuredParams{Kind: "poll", Limit: 10})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.Equal(t, new("Sunday route"), rows[0].Poll.Question)
		require.Equal(t, "observed", rows[0].Responses.Availability)
		require.Equal(t, &total, rows[0].Responses.Total)
	}
	check(1)
	update := liveFixture(&waE2E.Message{PollUpdateMessage: &waE2E.PollUpdateMessage{PollCreationMessageKey: key}})
	update.Info.Chat, update.Info.Sender = phone, phone
	withdraw := func(context.Context, *events.Message) (*waE2E.PollVoteMessage, error) {
		return &waE2E.PollVoteMessage{}, nil
	}
	write(DecodeResponse(ctx, update, withdraw, w.IsChatAlias))
	check(0)
	key.RemoteJID = new("789@lid")
	require.Nil(t, HistoryResponses(chat, web, nil, w.IsChatAlias))
	require.Nil(t, DecodeResponse(ctx, update, withdraw, w.IsChatAlias))
	_, err = DecodeMessage(ctx, edit, nil, w.IsChatAlias)
	require.ErrorIs(t, err, ErrMalformedMessage)
}
