package store

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/vicentereig/whatsapp-cli/internal/types"
)

func TestWA7EventPagesAndWindow(t *testing.T) {
	s := setupTestDB(t)
	start := time.Unix(1800000000, 0).UTC()
	for _, chat := range []string{"z", "a", "unknown", "later"} {
		d := wa5Message(chat)
		d.Event = &types.Event{Title: new("Ride")}
		switch chat {
		case "a":
			d.Event.Start = &start
			d.Responses = &types.ResponseBatch{Kind: "event", Updates: []types.ResponseUpdate{
				{Actor: "one", TimeMS: 10, RSVP: "going"}, {Actor: "two", TimeMS: 10, Problem: "unknown_rsvp"},
			}}
		case "z":
			d.Event.Start = &start
			d.Event.Canceled = new(true)
		case "later":
			d.Event.Start = new(start.Add(time.Hour))
		}
		wa5Ingest(t, s, d)
	}
	for i, chat := range []string{"a", "z", "later", "unknown"} {
		page, err := s.ListStructured(ListStructuredParams{Kind: "event", Limit: 1, Page: i})
		require.NoError(t, err)
		require.Len(t, page, 1)
		m := page[0]
		require.Equal(t, chat, m.ChatJID)
		require.Equal(t, "same", m.ID)
		require.Nil(t, m.Poll)
		require.NotNil(t, m.Event)
		if chat == "a" {
			require.Equal(t, "partial", m.Responses.Availability)
			require.Equal(t, new(1), m.Responses.RSVPs.Going)
			require.Nil(t, m.Responses.RSVPs.Maybe)
		} else {
			require.Equal(t, types.UnavailableResponses("event", 0), m.Responses)
		}
	}
	for _, tc := range []struct {
		after, before *time.Time
		want          []string
	}{
		{&start, new(start.Add(time.Hour)), []string{"a", "z"}},
		{new(start.Add(time.Nanosecond)), nil, []string{"later"}},
		{nil, new(start.Add(time.Nanosecond)), []string{"a", "z"}},
		{nil, &start, []string{}},
	} {
		rows, err := s.ListStructured(ListStructuredParams{Kind: "event", Limit: 10, After: tc.after, Before: tc.before})
		require.NoError(t, err)
		require.NotNil(t, rows)
		got := []string{}
		for _, m := range rows {
			got = append(got, m.ChatJID)
		}
		require.Equal(t, tc.want, got)
	}
}

func TestWA7PollPagesAndChatAliases(t *testing.T) {
	s := setupTestDB(t)
	const lid, phone = "123@lid", "456@s.whatsapp.net"
	for _, chat := range []string{phone, lid, "other"} {
		d := wa5Message(chat)
		d.Poll = &types.Poll{Question: new("Ride?"), Options: []types.PollOption{{Name: new("River")}}}
		wa5Ingest(t, s, d)
	}
	newest := wa5Message(phone)
	newest.Timestamp = newest.Timestamp.Add(time.Second).In(time.FixedZone("west", -3600))
	newest.ID = "z"
	newest.Poll = &types.Poll{Question: new("Ride again?")}
	wa5Ingest(t, s, newest)
	path, _ := archiveFixture(t, `CREATE TABLE whatsmeow_lid_map(lid TEXT,pn TEXT); INSERT INTO whatsmeow_lid_map VALUES('123','456')`)
	r, err := NewLIDResolver(path)
	require.NoError(t, err)
	s.SetLIDResolver(r)
	for _, chat := range []string{lid, phone} {
		for page, key := range []string{"z/" + phone, "same/" + lid, "same/" + phone} {
			polls, err := s.ListStructured(ListStructuredParams{Kind: "poll", ChatJID: &chat, Page: page, Limit: 1})
			require.NoError(t, err)
			require.Len(t, polls, 1)
			m := polls[0]
			require.Equal(t, key, m.ID+"/"+m.ChatJID)
			require.Equal(t, types.UnavailableResponses("poll", len(m.Poll.Options)), m.Responses)
			rows, err := s.ListMessages(ListMessagesParams{ChatJID: &chat, Query: new("ride"), Page: page, Limit: 1})
			require.NoError(t, err)
			require.Equal(t, []Message{m.Message}, rows)
		}
		polls, err := s.ListStructured(ListStructuredParams{Kind: "poll", ChatJID: &chat, Page: 3, Limit: 1})
		require.NoError(t, err)
		require.Equal(t, []StructuredMessage{}, polls)
	}
}
