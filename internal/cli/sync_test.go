package cli

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/vicentereig/whatsapp-cli/internal/commands"
	"github.com/vicentereig/whatsapp-cli/internal/store"
	"go.mau.fi/whatsmeow/proto/waE2E"
	waTypes "go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

type offlineSyncClient struct {
	commands.WAClient
	disconnected bool
}

func (c *offlineSyncClient) Disconnect()                                       { c.disconnected = true }
func (*offlineSyncClient) ResolveChatName(context.Context, string, any) string { return "Club" }
func (*offlineSyncClient) StartSync(_ context.Context, deliver func(any)) error {
	deliver(&events.Message{Info: waTypes.MessageInfo{
		MessageSource: waTypes.MessageSource{Chat: waTypes.NewJID("900", waTypes.GroupServer), Sender: waTypes.NewJID("202", waTypes.DefaultUserServer)},
		ID:            "msg", Timestamp: time.Unix(1700000000, 0),
	}, Message: &waE2E.Message{Conversation: new("test")}})
	return nil
}

func TestWA5SyncWriteFailureReturnsFailureToCLI(t *testing.T) {
	dir := t.TempDir()
	archive, err := store.NewMessageStore(filepath.Join(dir, "messages.db"))
	require.NoError(t, err)
	require.NoError(t, archive.Close())
	client := &offlineSyncClient{}
	require.False(t, runSync(commands.NewAppWithDeps(client, archive, dir, "test")))
	require.True(t, client.disconnected)
}
