package client

import (
	"context"
	"errors"
	"time"

	"github.com/vicentereig/whatsapp-cli/internal/types"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waWeb"
	waTypes "go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

func (w *WAClient) DecryptPollVote(ctx context.Context, evt *events.Message) (*waE2E.PollVoteMessage, error) {
	// Reject malformed nonces before whatsmeow passes them to GCM.Open.
	if len(evt.Message.GetPollUpdateMessage().GetVote().GetEncIV()) != 12 {
		return nil, errors.New("invalid poll vote envelope")
	}
	return w.client.DecryptPollVote(ctx, evt)
}

type DecryptVote func(context.Context, *events.Message) (*waE2E.PollVoteMessage, error)

func setVote(u *types.ResponseUpdate, vote *waE2E.PollVoteMessage, metadata *waE2E.PollUpdateMessageMetadata) {
	if vote == nil {
		u.Problem = "unavailable_vote"
		return
	}
	// A present vote with an empty selection explicitly removes a vote.
	u.Selections = vote.GetSelectedOptions()
	u.QuestionHash = metadata.GetPollNameHash()
	u.LastEditID = metadata.GetLastEditStanzaID()
}

// DecodeResponse handles standalone updates after DecodeMessage validated
// the envelope. Neither the responder nor the ciphertext is a chat message.
func DecodeResponse(ctx context.Context, evt *events.Message, decrypt DecryptVote, alias ChatAlias) *types.MessageDetails {
	msg := evt.Message
	if msg == nil {
		msg = (&events.Message{RawMessage: evt.RawMessage}).UnwrapRaw().Message
	}
	var target *waCommon.MessageKey
	var kind string
	poll := msg.GetPollUpdateMessage()
	switch {
	case poll != nil:
		target, kind = poll.GetPollCreationMessageKey(), "poll"
	case msg.GetEncEventResponseMessage() != nil:
		target, kind = msg.GetEncEventResponseMessage().GetEventCreationMessageKey(), "event"
	default:
		return nil
	}
	chat := evt.Info.Chat.String()
	if target.GetID() == "" || !alias.matches(chat, target.GetRemoteJID()) {
		return nil
	}
	u := types.ResponseUpdate{Actor: evt.Info.Sender.ToNonAD().String(), SourceID: evt.Info.ID, TimeMS: evt.Info.Timestamp.UnixMilli()}
	if evt.Info.IsFromMe {
		u.Actor = "self"
	}
	if poll != nil {
		if poll.GetSenderTimestampMS() > 0 {
			u.TimeMS = poll.GetSenderTimestampMS()
		}
		var vote *waE2E.PollVoteMessage
		if decrypt != nil {
			envelope := *evt
			envelope.Message = msg
			// Library errors may include sender JIDs. Never log or store them.
			if plain, err := decrypt(ctx, &envelope); err == nil {
				vote = plain
			}
		}
		setVote(&u, vote, poll.GetMetadata())
	} else {
		// The pinned library has no public live event response decoder.
		u.Problem = "unsupported_encrypted_rsvp"
	}
	return &types.MessageDetails{ID: target.GetID(), ChatJID: chat, Timestamp: evt.Info.Timestamp,
		Responses: &types.ResponseBatch{Kind: kind, Only: true, Updates: []types.ResponseUpdate{u}}}
}

func (alias ChatAlias) historyActor(chat waTypes.JID, key *waCommon.MessageKey) string {
	if key == nil || !alias.matches(chat.String(), key.GetRemoteJID()) {
		return ""
	}
	if key.GetFromMe() {
		return "self"
	}
	if chat.Server == waTypes.DefaultUserServer || chat.Server == waTypes.HiddenUserServer {
		return chat.ToNonAD().String()
	}
	jid, err := waTypes.ParseJID(key.GetParticipant())
	if err != nil || jid.User == "" || (jid.Server != waTypes.DefaultUserServer && jid.Server != waTypes.HiddenUserServer) {
		return ""
	}
	return jid.ToNonAD().String()
}

// HistoryResponses can enrich a decoded creation/edit in the same transaction,
// or apply metadata to an earlier parent when history omits its body.
func HistoryResponses(chatID string, web *waWeb.WebMessageInfo, d *types.MessageDetails, alias ChatAlias) *types.MessageDetails {
	invite := web.GetEventInviteAdditionalMetadata()
	event := len(web.GetEventResponses()) > 0 || web.GetEventAdditionalMetadata().GetIsStale() || (invite != nil && invite.SelfRsvpStatus != nil)
	poll := len(web.GetPollUpdates()) > 0 || web.GetPollAdditionalMetadata().GetPollInvalidated()
	if !event && !poll {
		return d
	}
	chat, err := waTypes.ParseJID(chatID)
	if err != nil || chat.User == "" || chat.IsEmpty() {
		return d
	}
	batch := &types.ResponseBatch{}
	if d == nil {
		key := web.GetKey()
		if event == poll || key.GetID() == "" || web.GetMessageTimestamp() == 0 || !alias.matches(chatID, key.GetRemoteJID()) {
			return nil
		}
		d = &types.MessageDetails{ID: key.GetID(), ChatJID: chatID, Timestamp: time.Unix(int64(web.GetMessageTimestamp()), 0).UTC()}
		batch.Only = true
	} else {
		event = event && d.Event != nil
		poll = poll && (d.Poll != nil || d.AddedOption != nil)
	}
	switch {
	case poll:
		batch.Kind = "poll"
		for _, v := range web.GetPollUpdates() {
			key := v.GetPollUpdateMessageKey()
			u := types.ResponseUpdate{Actor: alias.historyActor(chat, key), SourceID: key.GetID(), TimeMS: v.GetSenderTimestampMS()}
			if u.TimeMS <= 0 {
				u.TimeMS = v.GetServerTimestampMS()
			}
			setVote(&u, v.GetVote(), v.GetMetadata())
			batch.Updates = append(batch.Updates, u)
		}
	case event:
		batch.Kind = "event"
		for _, v := range web.GetEventResponses() {
			key := v.GetEventResponseMessageKey()
			msg := v.GetEventResponseMessage()
			u := types.ResponseUpdate{Actor: alias.historyActor(chat, key), SourceID: key.GetID(), TimeMS: msg.GetTimestampMS()}
			if u.TimeMS <= 0 {
				u.TimeMS = v.GetTimestampMS()
			}
			switch msg.GetResponse() {
			case waE2E.EventResponseMessage_GOING:
				u.RSVP = "going"
			case waE2E.EventResponseMessage_NOT_GOING:
				u.RSVP = "not_going"
			case waE2E.EventResponseMessage_MAYBE:
				u.RSVP = "maybe"
			default:
				u.Problem = "unknown_rsvp"
			}
			batch.Updates = append(batch.Updates, u)
		}
		if invite != nil && invite.SelfRsvpStatus != nil {
			u := types.ResponseUpdate{Actor: "self", TimeMS: invite.GetSelfInviteeLastUpdatedTSUsec() / 1000}
			switch invite.GetSelfRsvpStatus() {
			case waWeb.EventInviteAdditionalMetadata_GOING:
				u.RSVP = "going"
			case waWeb.EventInviteAdditionalMetadata_NOT_GOING:
				u.RSVP = "not_going"
			case waWeb.EventInviteAdditionalMetadata_MAYBE:
				u.RSVP = "maybe"
			case waWeb.EventInviteAdditionalMetadata_NO_RESPONSE:
				u.RSVP = "withdrawn"
			default:
				u.Problem = "unknown_rsvp"
			}
			batch.Updates = append(batch.Updates, u)
		}
	default:
		return d
	}
	if (event && web.GetEventAdditionalMetadata().GetIsStale()) || (poll && web.GetPollAdditionalMetadata().GetPollInvalidated()) {
		if len(batch.Updates) == 0 {
			batch.Updates = append(batch.Updates, types.ResponseUpdate{})
		}
		for i := range batch.Updates {
			batch.Updates[i].Problem = "stale"
		}
	}
	d.Responses = batch
	return d
}
