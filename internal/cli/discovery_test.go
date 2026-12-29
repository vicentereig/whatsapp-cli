package cli

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/vicentereig/whatsapp-cli/internal/output"
)

func TestWA7BadDiscoveryFlagsBeforeOpeningArchive(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{
		{"events"}, {"polls", "vote"}, {"events", "list", "unexpected"},
		{"polls", "list", "--chat="}, {"events", "list", "--limit", "0"},
		{"polls", "list", "--limit", "-1"}, {"messages", "list", "--page", "-1"},
		{"events", "list", "--page", strconv.Itoa(math.MaxInt)},
		{"events", "list", "--after", "2026-01-01T01:00:00"},
		{"events", "list", "--after", "2026-01-01T01:00:00+24:00"},
		{"events", "list", "--after", "2026-02-29T01:00:00Z"},
		{"events", "list", "--before="},
		{"events", "list", "--after", "2026-01-01T01:00:00+01:00", "--before", "2026-01-01T00:00:00Z"},
		{"events", "list", "--after", "2026-01-01T01:00:00Z", "--before", "2026-01-01T00:00:00Z"},
		{"polls", "list", "--after", "2026-01-01T01:00:00Z"},
		{"messages", "search"}, {"messages", "search", "--query", "  "},
		{"messages", "search", "--query", "river", "--limit", "x\"\n"},
	} {
		var got output.Result
		require.NoError(t, json.Unmarshal([]byte(runDiscovery(dir, args)), &got), args)
		require.False(t, got.Success, args)
		require.Nil(t, got.Data, args)
		require.NotNil(t, got.Error, args)
		require.NotEmpty(t, *got.Error, args)
	}
	files, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Empty(t, files)
}

func TestWA7DiscoveryWithoutSession(t *testing.T) {
	dir := t.TempDir()
	for _, cmd := range []string{"events", "polls"} {
		require.JSONEq(t, `{"success":true,"data":[],"error":null}`, runDiscovery(dir, []string{cmd, "list"}))
	}
	require.JSONEq(t, `{"success":true,"data":null,"error":null}`, runDiscovery(dir, []string{"messages", "search", "--query", "Ride", "--chat", "123@lid"}))
	require.FileExists(t, filepath.Join(dir, "messages.db"))
	require.NoFileExists(t, filepath.Join(dir, "whatsapp.db"))
}
