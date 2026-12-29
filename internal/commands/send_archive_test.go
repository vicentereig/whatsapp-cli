package commands

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/vicentereig/whatsapp-cli/internal/output"
	"github.com/vicentereig/whatsapp-cli/internal/store"
)

func TestWA5SentMessageArchiveIsAtomic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "messages.db")
	archive, err := store.NewMessageStore(path)
	require.NoError(t, err)
	app := NewAppWithDeps(&MockWAClient{}, archive, dir, "test")
	defer app.Close()
	db, err := sql.Open("sqlite3", path)
	require.NoError(t, err)
	defer db.Close()
	_, err = db.Exec("CREATE TRIGGER fail BEFORE INSERT ON messages BEGIN SELECT RAISE(ABORT,'injected failure'); END")
	require.NoError(t, err)
	send := func() []string {
		return []string{app.SendMessage(t.Context(), "123", "Hello"), app.SendImage(t.Context(), "456", "pictures/photo.jpg", "")}
	}
	for _, res := range send() {
		var result output.Result
		require.NoError(t, json.Unmarshal([]byte(res), &result))
		require.False(t, result.Success)
		require.NotNil(t, result.Error)
		require.Contains(t, *result.Error, "message sent but failed to save locally")
	}
	chats, err := archive.ListChats(store.ListChatsParams{Limit: 10})
	require.NoError(t, err)
	require.Empty(t, chats)
	_, err = db.Exec("DROP TRIGGER fail")
	require.NoError(t, err)
	for _, res := range send() {
		var result output.Result
		require.NoError(t, json.Unmarshal([]byte(res), &result))
		require.True(t, result.Success)
	}
	msg, err := archive.GetMessageForDownload("mock-id", new("123@s.whatsapp.net"))
	require.NoError(t, err)
	require.Equal(t, "Hello", msg.Content)
	require.True(t, msg.IsFromMe)
	img, err := archive.GetMessageForDownload("mock-id", new("456@s.whatsapp.net"))
	require.NoError(t, err)
	require.Equal(t, "photo.jpg", img.Filename)
	require.Equal(t, "[Image]", img.Content)
	require.Equal(t, "image", img.MediaType)
	require.True(t, img.IsFromMe)
}
