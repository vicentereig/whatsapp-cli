package client

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	waStore "go.mau.fi/whatsmeow/store"
	waTypes "go.mau.fi/whatsmeow/types"
)

type syntheticPollSecrets struct{ waStore.NoopStore }

func (*syntheticPollSecrets) GetMessageSecret(_ context.Context, _, sender waTypes.JID, _ waTypes.MessageID) ([]byte, waTypes.JID, error) {
	return make([]byte, 32), sender, nil
}

func TestWA6OfflinePollVote(t *testing.T) {
	w := offlineParser()
	w.client.Store.MsgSecrets = &syntheticPollSecrets{}
	base := liveFixture(&waE2E.Message{})
	hashes := whatsmeow.HashPollOptions([]string{"River"})
	update, err := w.client.EncryptPollVote(t.Context(), &base.Info, &waE2E.PollVoteMessage{SelectedOptions: hashes})
	require.NoError(t, err)
	evt := liveFixture(&waE2E.Message{PollUpdateMessage: update})
	evt.Info.ID = "vote"
	evt.Info.Sender = *w.client.Store.ID
	decode := func() string {
		d := DecodeResponse(t.Context(), evt, w.DecryptPollVote, nil)
		require.NotNil(t, d)
		require.Equal(t, base.Info.ID, d.ID)
		u := d.Responses.Updates[0]
		if u.Problem == "" {
			require.Equal(t, hashes, u.Selections)
		}
		return u.Problem
	}
	require.Empty(t, decode())
	w.client.Store.MsgSecrets = &waStore.NoopStore{}
	require.Equal(t, "unavailable_vote", decode())
	w.client.Store.MsgSecrets = &syntheticPollSecrets{}
	update.Vote.EncIV = []byte{1}
	require.Equal(t, "unavailable_vote", decode())
	update.PollCreationMessageKey.RemoteJID = new("different@g.us")
	require.Nil(t, DecodeResponse(t.Context(), evt, w.DecryptPollVote, nil))
}
