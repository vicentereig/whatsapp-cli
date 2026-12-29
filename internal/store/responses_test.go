package store

import (
	"encoding/hex"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/vicentereig/whatsapp-cli/internal/types"
	"go.mau.fi/whatsmeow"
)

func TestWA6UpgradeFromV2(t *testing.T) {
	path, db := archiveFixture(t, legacySchema+legacyRows)
	require.NoError(t, migrateArchive(db, archiveMigrations()[:2]))
	_, err := db.Exec(`INSERT INTO message_details(id,chat_jid,kind,revision_us,source_id,details,revisions)
		VALUES ('42','b','event',1,'42','{"title":"ride"}','{}')`)
	require.NoError(t, err)
	for range 2 {
		s, err := NewMessageStore(path)
		require.NoError(t, err)
		requireVersion(t, db, 3)
		var title string
		require.NoError(t, db.QueryRow("SELECT details FROM message_details").Scan(&title))
		require.JSONEq(t, `{"title":"ride"}`, title)
		var n int
		require.NoError(t, db.QueryRow("SELECT count(*) FROM response_state").Scan(&n))
		require.Zero(t, n)
		require.NoError(t, s.Close())
	}
	_, err = db.Exec("DROP TABLE pending_responses")
	require.NoError(t, err)
	_, err = NewMessageStore(path)
	require.ErrorContains(t, err, "missing archive objects")
}

func TestWA6AggregateAcrossOptionRevisions(t *testing.T) {
	hashes := whatsmeow.HashPollOptions([]string{"River", "Sunrise"})
	p := patch{Poll: &types.Poll{Question: new("Route"), HideParticipantName: new(true), Options: []types.PollOption{
		{Name: new("River")}, {Name: new("Morning"), Hash: new(hex.EncodeToString(hashes[1]))},
	}}}
	state := responseState{}
	check := func(want string) {
		t.Helper()
		s := state.summarize(p)
		raw, err := json.Marshal(s)
		require.NoError(t, err)
		require.JSONEq(t, want, string(raw))
		require.NotContains(t, responseText(p, s), "private")
	}
	check(`{"availability":"unavailable","total":null,"option_counts":[null,null]}`)
	u := types.ResponseUpdate{Actor: "private voter", SourceID: "private ID", TimeMS: 10, Selections: append(hashes, hashes[0])}
	state.apply("chat", "poll", []types.ResponseUpdate{u, u})
	check(`{"availability":"observed","total":1,"option_counts":[1,1]}`)
	raw, err := json.Marshal(state)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "private")
	p.Poll.Options[1].Name = new("River")
	check(`{"availability":"unavailable","total":null,"option_counts":[null,null],"reasons":["ambiguous_option"]}`)
	p.Poll.Options[1].Name = new("Morning")
	p.Poll.Options[0].Name = new("Hills")
	check(`{"availability":"unavailable","total":null,"option_counts":[null,null],"reasons":["unknown_option"]}`)
	state.apply("chat", "poll", []types.ResponseUpdate{{Actor: "other", TimeMS: 5, Selections: hashes[1:]}})
	check(`{"availability":"partial","total":1,"option_counts":[null,1],"reasons":["unknown_option"]}`)
	state.apply("chat", "poll", []types.ResponseUpdate{{Actor: u.Actor, TimeMS: 12}, {Actor: "other", TimeMS: 11}, u})
	check(`{"availability":"observed","total":0,"option_counts":[0,0]}`)
	state.apply("chat", "poll", []types.ResponseUpdate{{Actor: u.Actor, TimeMS: 13, LastEditID: "old"}, {Actor: "other", TimeMS: 14, QuestionHash: hashes[0]}})
	check(`{"availability":"unavailable","total":null,"option_counts":[null,null],"reasons":["stale"]}`)
}

func TestWA6PendingReplayAndSearch(t *testing.T) {
	path, _ := archiveFixture(t, "")
	s, err := NewMessageStore(path)
	require.NoError(t, err)
	base := wa5Message("group")
	base.Poll = &types.Poll{Question: new("Ride?"), Options: []types.PollOption{{Name: new("River")}, {Name: new("Hills")}}}
	vote := func(at int64, choices ...string) types.MessageDetails {
		d := wa5Message("group")
		d.Sender = "hidden"
		d.Responses = &types.ResponseBatch{Kind: "poll", Only: true, Updates: []types.ResponseUpdate{{
			Actor: "hidden", TimeMS: at, Selections: whatsmeow.HashPollOptions(choices),
		}}}
		return d
	}
	first := vote(10, "River")
	require.False(t, wa5Ingest(t, s, first).Written)
	require.Empty(t, wa5Search(t, s, ""))
	require.NoError(t, s.Close())
	s, err = NewMessageStore(path)
	require.NoError(t, err)
	defer s.Close()
	unrelated := base
	unrelated.ChatJID = "other"
	wa5Ingest(t, s, unrelated)
	require.Empty(t, wa5Search(t, s, "voters"))
	wa5Ingest(t, s, base)
	require.Len(t, wa5Search(t, s, "River (1 vote)"), 1)
	require.False(t, wa5Ingest(t, s, first).Written)
	require.True(t, wa5Ingest(t, s, vote(11, "Hills")).Written)
	require.Empty(t, wa5Search(t, s, "River (1 vote)"))
	rows := wa5Search(t, s, "Hills (1 vote)")
	require.Len(t, rows, 1)
	require.Equal(t, base.Sender, rows[0].Sender)
	require.Equal(t, base.Timestamp, rows[0].Timestamp.UTC())
	edit := wa5Edit(base, "edit", time.Second)
	edit.Poll = &types.Poll{Options: []types.PollOption{{Name: new("River")}, {Name: new("Lake")}}}
	wa5Ingest(t, s, edit)
	require.False(t, wa5Ingest(t, s, base).Written)
	require.False(t, wa5Ingest(t, s, first).Written)
	require.Empty(t, wa5Search(t, s, "voters"))
	var summary string
	require.NoError(t, s.db.QueryRow("SELECT summary FROM response_state").Scan(&summary))
	require.JSONEq(t, `{"availability":"unavailable","total":null,"option_counts":[null,null],"reasons":["unknown_option"]}`, summary)
	wa5Ingest(t, s, vote(12))
	require.Len(t, wa5Search(t, s, "observed voters: 0"), 1)
	_, err = s.db.Exec("DELETE FROM messages WHERE chat_jid='group'")
	require.NoError(t, err)
	var n int
	require.NoError(t, s.db.QueryRow("SELECT (SELECT count(*) FROM response_state)+(SELECT count(*) FROM pending_responses)").Scan(&n))
	require.Zero(t, n)
}

func TestWA6RSVPAtomicRollback(t *testing.T) {
	s := setupTestDB(t)
	base := wa5Message("group")
	base.Event = &types.Event{Title: new("Ride")}
	base.Responses = &types.ResponseBatch{Kind: "event", Updates: []types.ResponseUpdate{
		{Actor: "one", TimeMS: 20, RSVP: "maybe"}, {Actor: "one", TimeMS: 10, RSVP: "going"},
		{Actor: "two", TimeMS: 20, RSVP: "not_going"},
	}}
	wa5Ingest(t, s, base)
	require.Len(t, wa5Search(t, s, "1 maybe"), 1)
	require.Len(t, wa5Search(t, s, "1 not going"), 1)
	_, err := s.db.Exec(`CREATE TRIGGER fault BEFORE UPDATE ON messages BEGIN SELECT RAISE(ABORT,'content error'); END`)
	require.NoError(t, err)
	d := wa5Message("group")
	d.Responses = &types.ResponseBatch{Kind: "event", Only: true, Updates: []types.ResponseUpdate{{Actor: "one", TimeMS: 30, RSVP: "withdrawn"}}}
	_, err = s.IngestMessage("", d)
	require.ErrorContains(t, err, "content error")
	require.Len(t, wa5Search(t, s, "1 maybe"), 1)
	var summary string
	require.NoError(t, s.db.QueryRow("SELECT summary FROM response_state").Scan(&summary))
	require.JSONEq(t, `{"availability":"observed","total":2,"rsvps":{"going":0,"not_going":1,"maybe":1}}`, summary)
	_, err = s.db.Exec("DROP TRIGGER fault")
	require.NoError(t, err)
	require.True(t, wa5Ingest(t, s, d).Written)
	require.False(t, wa5Ingest(t, s, base).Written)
	require.Len(t, wa5Search(t, s, "0 maybe"), 1)
}

func TestWA6VoterMappingAfterPendingVote(t *testing.T) {
	s := setupTestDB(t)
	pending := wa5Message("123@lid")
	pending.Responses = &types.ResponseBatch{Kind: "poll", Only: true, Updates: []types.ResponseUpdate{{
		Actor: "123@lid", SourceID: "initial", TimeMS: 10, Selections: whatsmeow.HashPollOptions([]string{"River"}),
	}}}
	require.False(t, wa5Ingest(t, s, pending).Written)
	mapping, _ := archiveFixture(t, "CREATE TABLE whatsmeow_lid_map(lid TEXT,pn TEXT); INSERT INTO whatsmeow_lid_map VALUES('123','456')")
	resolver, err := NewLIDResolver(mapping)
	require.NoError(t, err)
	s.SetLIDResolver(resolver)
	base := wa5Message("456@s.whatsapp.net")
	base.Poll = &types.Poll{Question: new("Ride?"), Options: []types.PollOption{{Name: new("River")}, {Name: new("Hill")}}}
	base.Responses = &types.ResponseBatch{Kind: "poll", Updates: []types.ResponseUpdate{{
		Actor: base.ChatJID, SourceID: "stale", TimeMS: 5, Selections: whatsmeow.HashPollOptions([]string{"Hill"}),
	}}}
	require.Equal(t, pending.ChatJID, wa5Ingest(t, s, base).ChatJID)
	require.Len(t, wa5Search(t, s, "River (1 vote)"), 1)
	require.Empty(t, wa5Search(t, s, "Hill (1 vote)"))
	base.Responses.Updates[0].TimeMS = 15
	base.Responses.Updates[0].SourceID = "change"
	require.True(t, wa5Ingest(t, s, base).Written)
	require.False(t, wa5Ingest(t, s, pending).Written)
	require.Empty(t, wa5Search(t, s, "River (1 vote)"))
	require.Len(t, wa5Search(t, s, "Hill (1 vote)"), 1)
}
