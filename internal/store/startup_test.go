package store_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/vicentereig/whatsapp-cli/internal/cli"
	"github.com/vicentereig/whatsapp-cli/internal/output"
)

// Exercise the actual CLI startup boundary in a subprocess because Run calls
// os.Exit on initialization errors. Only pass synthetic, incompatible stores.
func TestWA3StartupRejectsArchiveBeforeSession(t *testing.T) {
	if len(os.Args) > 2 && os.Args[2] == "--" {
		os.Args = os.Args[2:]
		cli.Run("test")
		os.Exit(0)
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "messages.db")
	db, err := sql.Open("sqlite3", path)
	require.NoError(t, err)
	_, err = db.Exec("PRAGMA user_version=9999")
	require.NoError(t, err)
	require.NoError(t, db.Close())

	run := func(store string, args ...string) (string, error) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		flags := []string{"-test.run=^TestWA3StartupRejectsArchiveBeforeSession$", "--", "--store", store}
		cmd := exec.CommandContext(ctx, os.Args[0], append(flags, args...)...)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		require.Empty(t, stderr.String())
		return string(out), err
	}
	checkFailure := func(store string, want string, args ...string) {
		t.Helper()
		out, err := run(store, args...)
		var exit *exec.ExitError
		require.ErrorAs(t, err, &exit)
		require.Equal(t, 1, exit.ExitCode())
		var result output.Result
		require.NoError(t, json.Unmarshal([]byte(out), &result))
		require.False(t, result.Success)
		require.Nil(t, result.Data)
		require.NotNil(t, result.Error)
		require.Contains(t, *result.Error, want)
	}
	for _, args := range [][]string{{"sync"}, {"messages", "list"}, {"auth"}} {
		checkFailure(dir, "unsupported schema version 9999", args...)
	}
	for _, command := range []string{"help", "version"} {
		out, err := run(dir, command)
		require.NoError(t, err)
		require.NotEmpty(t, out)
	}
	missing := filepath.Join(dir, "missing\"store")
	checkFailure(missing, missing, "chats", "list")
	files, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, files, 1, "no session, media, or second store should be created")
	require.Equal(t, "messages.db", files[0].Name())
}
