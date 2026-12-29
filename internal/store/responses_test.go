package store

import (
	"encoding/hex"
	"encoding/json"
	"testing"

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
