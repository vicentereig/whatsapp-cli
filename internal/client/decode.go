package client

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"time"

	"github.com/vicentereig/whatsapp-cli/internal/types"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waWeb"
	waTypes "go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

var (
	ErrMalformedMessage = errors.New("missing or invalid message data")
	ErrEditUnavailable  = errors.New("encrypted edit unavailable")
)

// ChatAlias checks the session's verified phone/LID mapping when a key
// explicitly names a different chat from its enclosing message.
type ChatAlias func(chat, remote string) bool

func (alias ChatAlias) matches(chat, remote string) bool {
	return remote == "" || remote == chat || (alias != nil && alias(chat, remote))
}

func (w *WAClient) IsChatAlias(chat, remote string) bool {
	jid, err := waTypes.ParseJID(chat)
	device := w.client.Store
	if err != nil || device == nil || device.LIDs == nil {
		return false
	}
	alias, err := device.GetAltJID(context.Background(), jid)
	return err == nil && !alias.IsEmpty() && remote == alias.String()
}

// ParseWebMessage lets whatsmeow resolve the sender, including self and
// group participants, and keeps SourceWebMsg for response processing.
func (w *WAClient) ParseWebMessage(chat string, web *waWeb.WebMessageInfo) (*events.Message, error) {
	jid, err := waTypes.ParseJID(chat)
	if err != nil || jid.User == "" || jid.IsEmpty() || strings.Count(chat, "@") != 1 ||
		web.GetKey().GetID() == "" || web.GetMessage() == nil || web.GetMessageTimestamp() == 0 {
		return nil, ErrMalformedMessage
	}
	// whatsmeow trusts the supplied conversation over the message key.
	// A direct chat can also be keyed by its mapped phone or LID.
	if !ChatAlias(w.IsChatAlias).matches(chat, web.GetKey().GetRemoteJID()) {
		return nil, ErrMalformedMessage
	}
	return w.client.ParseWebMessage(jid, web)
}

func (w *WAClient) DecryptSecretEncryptedMessage(ctx context.Context, evt *events.Message) (*waE2E.Message, error) {
	// The pinned helper passes the IV directly to GCM.Open, which panics on
	// an invalid nonce length. Reject malformed envelopes before calling it.
	if len(evt.Message.GetSecretEncryptedMessage().GetEncIV()) != 12 {
		return nil, ErrEditUnavailable
	}
	return w.client.DecryptSecretEncryptedMessage(ctx, evt)
}

type DecryptEdit func(context.Context, *events.Message) (*waE2E.Message, error)

// DecodeMessage returns nil, nil for unsupported payloads (including votes
// and RSVPs). Never let those overwrite an existing message with blank text.
func DecodeMessage(ctx context.Context, evt *events.Message, decrypt DecryptEdit, alias ChatAlias) (*types.MessageDetails, error) {
	if evt == nil || evt.Info.Chat.IsEmpty() || evt.Info.Chat.User == "" || evt.Info.Sender.IsEmpty() || evt.Info.Sender.User == "" ||
		evt.Info.ID == "" || evt.Info.Timestamp.Unix() <= 0 {
		return nil, ErrMalformedMessage
	}
	d := &types.MessageDetails{
		ID: evt.Info.ID, SourceID: evt.Info.ID, ChatJID: evt.Info.Chat.String(),
		Sender: evt.Info.Sender.User, IsFromMe: evt.Info.IsFromMe, Timestamp: evt.Info.Timestamp.UTC(),
	}
	if meta := evt.NewsletterMeta; meta != nil && !meta.EditTS.IsZero() {
		d.IsEdit, d.EditedAt = true, meta.EditTS.UTC()
		if !meta.OriginalTS.IsZero() {
			d.Timestamp = meta.OriginalTS.UTC()
		}
	}

	// ParseWebMessage already replaces Info.ID and Message for protocol
	// edits. Start at the envelope so live and history retain the same key
	// and millisecond ordering information.
	if id := evt.SourceWebMsg.GetKey().GetID(); id != "" {
		d.SourceID = id
	}
	msg := evt.RawMessage
	if msg == nil {
		msg = evt.SourceWebMsg.GetMessage()
	}
	if msg == nil {
		msg = evt.Message
	}

	// Bound nested future-proof wrappers, including malformed cycles.
	wrappedEdit := evt.IsEdit || evt.Info.Edit == waTypes.EditAttributeMessageEdit
	var encryptedType waE2E.SecretEncryptedMessage_SecretEncType
	for range 16 {
		if msg == nil {
			return nil, ErrMalformedMessage
		}
		unwrapped := (&events.Message{RawMessage: msg}).UnwrapRaw()
		if unwrapped.Message != msg {
			wrappedEdit = wrappedEdit || unwrapped.IsEdit
			msg = unwrapped.Message
			continue
		}
		if v4 := msg.GetPollCreationMessageV4(); v4 != nil {
			msg = v4.GetMessage()
			continue
		}
		if edit := msg.GetProtocolMessage(); edit.GetType() == waE2E.ProtocolMessage_MESSAGE_EDIT {
			if !alias.targetEdit(d, edit.GetKey()) {
				return nil, ErrMalformedMessage
			}
			if edit.GetTimestampMS() > 0 {
				d.EditedAt = time.UnixMilli(edit.GetTimestampMS()).UTC()
			}
			msg = edit.GetEditedMessage()
			continue
		}
		if enc := msg.GetSecretEncryptedMessage(); enc != nil {
			switch enc.GetSecretEncType() {
			case waE2E.SecretEncryptedMessage_EVENT_EDIT, waE2E.SecretEncryptedMessage_POLL_EDIT,
				waE2E.SecretEncryptedMessage_MESSAGE_EDIT, waE2E.SecretEncryptedMessage_POLL_ADD_OPTION:
			default:
				return nil, nil
			}
			if encryptedType != 0 || !alias.targetEdit(d, enc.GetTargetMessageKey()) {
				return nil, ErrMalformedMessage
			}
			encryptedType = enc.GetSecretEncType()
			if decrypt == nil {
				return nil, ErrEditUnavailable
			}
			envelope := *evt
			envelope.Message = msg
			plain, err := decrypt(ctx, &envelope)
			if err != nil || plain == nil {
				return nil, ErrEditUnavailable
			}
			msg = plain
			continue
		}
		if wrappedEdit && !d.IsEdit && msg.PollAddOptionMessage == nil {
			// A bare edit without a target must not become a new invitation.
			if !alias.targetEdit(d, evt.SourceWebMsg.GetTargetMessageID()) {
				return nil, ErrMalformedMessage
			}
		}
		body, err := alias.decodeBody(d, msg)
		if err != nil || body == nil {
			return nil, err
		}
		if (encryptedType == waE2E.SecretEncryptedMessage_EVENT_EDIT && body.Event == nil) ||
			(encryptedType == waE2E.SecretEncryptedMessage_POLL_EDIT && body.Poll == nil) ||
			(encryptedType == waE2E.SecretEncryptedMessage_POLL_ADD_OPTION && body.AddedOption == nil) {
			return nil, ErrMalformedMessage
		}
		return body, nil
	}
	return nil, ErrMalformedMessage
}

func (alias ChatAlias) targetEdit(d *types.MessageDetails, key *waCommon.MessageKey) bool {
	if key.GetID() == "" || (d.IsEdit && d.ID != key.GetID()) {
		return false
	}
	if !alias.matches(d.ChatJID, key.GetRemoteJID()) {
		return false
	}
	d.ID, d.IsEdit = key.GetID(), true
	if d.EditedAt.IsZero() {
		d.EditedAt = d.Timestamp
	}
	return true
}

func (alias ChatAlias) decodeBody(d *types.MessageDetails, msg *waE2E.Message) (*types.MessageDetails, error) {
	switch {
	case msg.EventMessage != nil:
		e := msg.EventMessage
		d.Event = &types.Event{
			Title: e.Name, Description: e.Description, Start: scheduleTime(e.StartTime), End: scheduleTime(e.EndTime),
			JoinLink: e.JoinLink, Canceled: e.IsCanceled, HasReminder: e.HasReminder, ReminderOffsetSec: e.ReminderOffsetSec,
			ExtraGuestsAllowed: e.ExtraGuestsAllowed, IsScheduleCall: e.IsScheduleCall,
		}
		if l := e.Location; l != nil {
			d.Event.Location = &types.Location{Name: l.Name, Address: l.Address, URL: l.URL, Latitude: l.DegreesLatitude, Longitude: l.DegreesLongitude}
		}
		d.Content = d.Event.SearchText()
	case msg.EventInviteMessage != nil:
		e := msg.EventInviteMessage
		d.Event = &types.Event{
			Title: e.EventTitle, Description: e.Caption, Start: scheduleTime(e.StartTime), End: scheduleTime(e.EndTime),
			JoinLink: e.CallLink, Canceled: e.IsCanceled,
		}
		if e.LocationName != nil {
			d.Event.Location = &types.Location{Name: e.LocationName}
		}
		if e.GetStatus() == waE2E.EventInviteMessage_CANCELED {
			d.Event.Canceled = new(true)
		}
		if e.GetLastUpdatedTSUsec() > 0 && !d.IsEdit {
			d.EditedAt = time.UnixMicro(e.GetLastUpdatedTSUsec()).UTC()
		}
		d.Content = d.Event.SearchText()
	case msg.PollAddOptionMessage != nil:
		add := msg.PollAddOptionMessage
		// Encrypted additions can carry the target on the outer envelope.
		if add.PollCreationMessageKey != nil || !d.IsEdit {
			if !alias.targetEdit(d, add.PollCreationMessageKey) {
				return nil, ErrMalformedMessage
			}
		}
		d.AddedOption = pollOption(add.AddOption)
		if d.AddedOption == nil {
			return nil, ErrMalformedMessage
		}
	default:
		if d.Poll = decodePoll(msg); d.Poll != nil {
			d.Content = d.Poll.SearchText()
		} else {
			decodeTextAndMedia(msg, d)
		}
	}
	// Sparse patches can change just a flag (including explicit false) or
	// a reminder. Their search text is built after merging with the base.
	if d.IsEdit && d.Event != nil && *d.Event != (types.Event{}) {
		return d, nil
	}
	if p := d.Poll; d.IsEdit && p != nil && (p.Question != nil || len(p.Options) > 0 ||
		p.SelectableOptionsCount != nil || p.HideParticipantName != nil || p.AllowAddOption != nil || p.ShuffleOptions != nil || p.End != nil) {
		return d, nil
	}
	if d.Media == nil && d.AddedOption == nil && strings.TrimSpace(d.Content) == "" {
		return nil, nil
	}
	return d, nil
}

func decodePoll(msg *waE2E.Message) *types.Poll {
	// V4 has already been unwrapped to its inner creation message.
	for _, p := range []*waE2E.PollCreationMessage{
		msg.PollCreationMessage, msg.PollCreationMessageV2, msg.PollCreationMessageV3,
		msg.PollCreationMessageV5, msg.PollCreationMessageV6,
	} {
		if p == nil {
			continue
		}
		poll := &types.Poll{
			Question: p.Name, SelectableOptionsCount: p.SelectableOptionsCount, HideParticipantName: p.HideParticipantName,
			AllowAddOption: p.AllowAddOption, ShuffleOptions: p.ShuffleOptions, End: scheduleTime(p.EndTime),
		}
		for _, o := range p.Options {
			if choice := pollOption(o); choice != nil {
				poll.Options = append(poll.Options, *choice)
			}
		}
		return poll
	}
	return nil
}

func pollOption(o *waE2E.PollCreationMessage_Option) *types.PollOption {
	if o == nil || (strings.TrimSpace(o.GetOptionName()) == "" && o.OptionDatetime == nil && o.GetOptionHash() == "") {
		return nil
	}
	return &types.PollOption{Name: o.OptionName, Hash: o.OptionHash, DateTime: scheduleTime(o.OptionDatetime)}
}

// Scheduling fields have no unit suffix. Accept Unix seconds and contemporary
// millisecond dates. Keep explicitly absent dates distinct from the epoch.
func scheduleTime(value *int64) *time.Time {
	if value == nil {
		return nil
	}
	if *value >= 1e11 {
		return new(time.UnixMilli(*value).UTC())
	}
	return new(time.Unix(*value, 0).UTC())
}

type mediaMessage interface {
	whatsmeow.DownloadableMessage
	GetURL() string
	GetMimetype() string
	GetFileLength() uint64
}

func decodeTextAndMedia(msg *waE2E.Message, d *types.MessageDetails) {
	d.Content = msg.GetConversation()
	if d.Content == "" {
		d.Content = msg.GetExtendedTextMessage().GetText()
	}
	var media mediaMessage
	var kind, caption, filename string
	switch {
	case msg.ImageMessage != nil:
		media, kind, caption = msg.ImageMessage, "image", msg.ImageMessage.GetCaption()
	case msg.VideoMessage != nil:
		media, kind, caption = msg.VideoMessage, "video", msg.VideoMessage.GetCaption()
	case msg.AudioMessage != nil:
		media, kind, caption = msg.AudioMessage, "audio", "[Audio]"
	case msg.DocumentMessage != nil:
		media, kind, caption = msg.DocumentMessage, "document", msg.DocumentMessage.GetCaption()
		filename = msg.DocumentMessage.GetFileName()
	default:
		return
	}
	if d.Content == "" {
		d.Content = caption
	}
	d.Media = &types.MediaInfo{
		Type: kind, Filename: filename, Caption: caption, URL: media.GetURL(),
		DirectPath: media.GetDirectPath(), MimeType: media.GetMimetype(), FileLength: media.GetFileLength(),
		MediaKey: bytes.Clone(media.GetMediaKey()), FileSHA256: bytes.Clone(media.GetFileSHA256()),
		FileEncSHA256: bytes.Clone(media.GetFileEncSHA256()),
	}
}
