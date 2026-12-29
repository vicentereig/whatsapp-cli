package main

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
	"github.com/vicentereig/whatsapp-cli/internal/store"
	"github.com/vicentereig/whatsapp-cli/internal/types"
	"go.mau.fi/whatsmeow"
)

// Both entry points must emit exactly one JSON envelope, even on failure.
func runArchiveCommand(t *testing.T, path, dir string, success bool, args ...string) json.RawMessage {
	t.Helper()
	return archiveResult(t, path, dir, success, "", args...)["data"]
}

func archiveResult(t *testing.T, path, dir string, success bool, wantStderr string, args ...string) map[string]json.RawMessage {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, append(args, "--store", dir)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "TZ=Europe/Madrid")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	require.Equal(t, wantStderr, stderr.String(), args)
	require.NotContains(t, string(out), "private")
	var fields map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(out, &fields), "%s: %s", args, out)
	require.Len(t, fields, 3)
	require.Contains(t, fields, "data")
	if success {
		require.NoError(t, err, "%s: %s", args, out)
		require.Equal(t, "true", string(fields["success"]))
		require.Equal(t, "null", string(fields["error"]))
	} else {
		var exit *exec.ExitError
		require.ErrorAs(t, err, &exit)
		require.Equal(t, 1, exit.ExitCode())
		require.Equal(t, "false", string(fields["success"]))
		require.Equal(t, "null", string(fields["data"]))
		var msg string
		require.NoError(t, json.Unmarshal(fields["error"], &msg))
		require.NotEmpty(t, msg)
	}
	return fields
}

func testDiscovery(t *testing.T, path string) {
	dir := t.TempDir()
	const lid, phone = "123@lid", "456@s.whatsapp.net"
	session := filepath.Join(dir, "whatsapp.db")
	db, err := sql.Open("sqlite3", session)
	require.NoError(t, err)
	_, err = db.Exec(`CREATE TABLE whatsmeow_lid_map(lid TEXT,pn TEXT);
		INSERT INTO whatsmeow_lid_map VALUES('123','456')`)
	require.NoError(t, err)
	require.NoError(t, db.Close())
	before, err := os.ReadFile(session)
	require.NoError(t, err)

	archive, err := store.NewMessageStore(filepath.Join(dir, "messages.db"))
	require.NoError(t, err)
	defer archive.Close()
	save := func(d types.MessageDetails) {
		t.Helper()
		got, err := archive.IngestMessage("Club", d)
		require.NoError(t, err)
		require.True(t, got.Written)
	}
	sent := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	first := time.Date(2026, 10, 25, 0, 30, 0, 0, time.UTC)
	second := first.Add(time.Hour)
	invite := types.MessageDetails{ID: "ride", ChatJID: lid, Sender: "host", Timestamp: sent,
		Event:     &types.Event{Title: new("Sunrise"), Location: &types.Location{Name: new("Old mill")}, Start: &first, End: &second},
		Responses: &types.ResponseBatch{Kind: "event", Updates: []types.ResponseUpdate{{Actor: "private guest", TimeMS: 10, RSVP: "going"}}}}
	save(invite)
	save(types.MessageDetails{ID: "late", ChatJID: phone, Sender: "host", Timestamp: sent, Event: &types.Event{Title: new("Later"), Start: &second}})
	save(types.MessageDetails{ID: "unknown", ChatJID: lid, Sender: "host", Timestamp: sent, Event: &types.Event{Title: new("Unscheduled")}})
	save(types.MessageDetails{ID: "other", ChatJID: "other@g.us", Timestamp: sent, Content: "Old mill"})
	poll := types.MessageDetails{ID: "route", ChatJID: phone, Sender: "host", Timestamp: sent,
		Poll:      &types.Poll{Question: new("Which route?"), Options: []types.PollOption{{Name: new("River")}, {Name: new("Hills")}}},
		Responses: &types.ResponseBatch{Kind: "poll", Updates: []types.ResponseUpdate{{Actor: "private voter", TimeMS: 10, Selections: whatsmeow.HashPollOptions([]string{"River"})}}}}
	save(poll)

	run := func(args ...string) string {
		t.Helper()
		return string(runArchiveCommand(t, path, dir, true, args...))
	}
	search := func(query string) string {
		t.Helper()
		return run("messages", "search", "--query", query, "--chat", phone)
	}

	// The repeated local hour is two distinct instants.
	const after, until = "2026-10-25T02:30:00+02:00", "2026-10-25T02:30:00+01:00"
	window := run("events", "list", "--after", after, "--before", until, "--chat", phone)
	require.JSONEq(t, `[{"id":"ride","chat_jid":"123@lid","chat_name":"Club","sender":"host",
		"timestamp":"2026-10-01T12:00:00Z","is_from_me":false,
		"content":"Sunrise\nOld mill\n2026-10-25T00:30:00Z\n2026-10-25T01:30:00Z\nobserved RSVPs: 1\n1 going\n0 not going\n0 maybe",
		"event":{"title":"Sunrise","location":{"name":"Old mill"},"start":"2026-10-25T02:30:00+02:00","end":"2026-10-25T02:30:00+01:00"},
		"responses":{"availability":"observed","total":1,"rsvps":{"going":1,"not_going":0,"maybe":0}}}]`, window)
	require.JSONEq(t, window, run("events", "list", "--limit", "1"))
	require.Contains(t, run("events", "list", "--after", until), `"id":"late"`)
	unknown := run("events", "list", "--page", "2", "--limit", "1")
	require.Contains(t, unknown, `"id":"unknown"`)
	require.NotContains(t, unknown, `"start"`)
	require.Contains(t, unknown, `"availability":"unavailable","total":null`)
	require.JSONEq(t, "[]", run("events", "list", "--page", "3", "--limit", "1"))
	require.JSONEq(t, "[]", run("polls", "list", "--page", "1"))
	require.JSONEq(t, `[{"id":"route","chat_jid":"456@s.whatsapp.net","chat_name":"Club","sender":"host",
		"timestamp":"2026-10-01T12:00:00Z","is_from_me":false,
		"content":"Which route?\nRiver\nHills\nobserved voters: 1\nRiver (1 vote)\nHills (0 votes)",
		"poll":{"question":"Which route?","options":[{"name":"River"},{"name":"Hills"}]},
		"responses":{"availability":"observed","total":1,"option_counts":[1,0]}}]`, run("polls", "list", "--chat", lid))
	for query, id := range map[string]string{"old MILL": "ride", "Sunrise": "ride", "1 going": "ride", "Hills": "route", "River (1 vote)": "route"} {
		var rows []store.Message
		raw := search(query)
		require.NoError(t, json.Unmarshal([]byte(raw), &rows))
		require.Len(t, rows, 1, query)
		require.Equal(t, id, rows[0].ID)
		legacy, err := json.Marshal(rows)
		require.NoError(t, err)
		require.JSONEq(t, string(legacy), raw)
	}
	edit := func(parent types.MessageDetails) types.MessageDetails {
		parent.IsEdit, parent.SourceID, parent.Responses = true, "edit-"+parent.ID, nil
		parent.EditedAt = sent.Add(time.Hour)
		return parent
	}
	invite = edit(invite)
	invite.Event = &types.Event{Title: new("Dawn"), Location: &types.Location{Name: new("Park")}, Canceled: new(true)}
	save(invite)
	poll = edit(poll)
	poll.Poll = &types.Poll{Options: []types.PollOption{{Name: new("Bridge")}, {Name: new("Hills")}}}
	save(poll)
	for _, q := range []string{"Sunrise", "old mill", "River", "observed voters"} {
		require.JSONEq(t, "null", search(q), q)
	}
	require.Contains(t, search("Park"), "Dawn")
	require.Contains(t, search("Bridge"), "Which route?")
	require.Contains(t, run("events", "list", "--before", until), `"canceled":true`)
	require.Contains(t, run("polls", "list"), `"option_counts":[null,null]`)

	for _, args := range [][]string{{"events", "list", "--before", "bad\"\n"}, {"polls", "list", "--unknown"}, {"messages", "search", "--query"}} {
		runArchiveCommand(t, path, dir, false, args...)
	}
	afterReads, err := os.ReadFile(session)
	require.NoError(t, err)
	require.Equal(t, before, afterReads)
}
