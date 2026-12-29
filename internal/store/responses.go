package store

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"

	"github.com/vicentereig/whatsapp-cli/internal/types"
)

// The map key is scoped to one parent. Never store a voter JID or publish
// these pseudonyms, even if a later edit changes the privacy setting.
type responseState map[string]response

type response struct {
	types.ResponseUpdate
	Source string
}

func scopedID(chat, id, value string) string {
	sum := sha256.Sum256([]byte(chat + "\x00" + id + "\x00" + value))
	return hex.EncodeToString(sum[:])
}

// A later successful decode of the same stanza repairs a gap. Encrypted
// delivery times can be less precise than those in history.
func (r response) newer(old response) bool {
	better := r.Problem == "" && old.Problem != ""
	switch {
	case r.Source != "" && r.Source == old.Source && (r.Problem == "") != (old.Problem == ""):
		return better
	case r.TimeMS != old.TimeMS:
		return r.TimeMS > old.TimeMS
	case (r.Problem == "") != (old.Problem == ""):
		return better
	default:
		return r.Source > old.Source
	}
}

func (state responseState) apply(chat, id string, updates []types.ResponseUpdate) {
	for _, u := range updates {
		if u.Actor == "" || u.TimeMS <= 0 {
			// Unattributable updates cannot supersede a known response.
			u.Actor, u.ActorAlias = "", ""
			if u.Problem == "" {
				u.Problem = "missing_metadata"
			}
		}
		key := scopedID(chat, id, u.Actor)
		old, found := state[key]
		// Phone mappings can arrive after a response. Reconcile both
		// scoped keys before comparing timestamps, even for stale replays.
		if u.ActorAlias != "" {
			alias := scopedID(chat, id, u.ActorAlias)
			if prev, ok := state[alias]; ok {
				if !found || prev.newer(old) {
					old, found = prev, true
				}
				delete(state, alias)
			}
		}
		r := response{ResponseUpdate: u}
		if u.SourceID != "" {
			r.Source = scopedID(chat, id, u.SourceID)
		}
		if found && !r.newer(old) {
			r = old
		}
		state[key] = r
	}
}

// Both explicit option hashes and whatsmeow's SHA-256 of the UTF-8 name
// occur on the wire. Retain ambiguity instead of picking the first match.
func optionIndex(options []types.PollOption) map[string]int {
	index := make(map[string]int)
	for i, o := range options {
		add := func(hash []byte) {
			if len(hash) != sha256.Size {
				return
			}
			key := string(hash)
			if prev, ok := index[key]; ok && prev != i {
				index[key] = -1
			} else {
				index[key] = i
			}
		}
		if o.Name != nil {
			hash := sha256.Sum256([]byte(*o.Name))
			add(hash[:])
		}
		if o.Hash != nil {
			if b, err := hex.DecodeString(*o.Hash); err == nil {
				add(b)
			}
			for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
				if b, err := enc.DecodeString(*o.Hash); err == nil {
					add(b)
				}
			}
		}
	}
	return index
}

func (p patch) vote(r response, index map[string]int) ([]int, string) {
	if len(r.QuestionHash) > 0 {
		if p.Poll.Question == nil {
			return nil, "stale"
		}
		hash := sha256.Sum256([]byte(*p.Poll.Question))
		if !slices.Equal(hash[:], r.QuestionHash) {
			return nil, "stale"
		}
	}
	if r.LastEditID != "" && r.LastEditID != p.latest().Source {
		return nil, "stale"
	}
	var selected []int
	for _, hash := range r.Selections {
		idx, ok := index[string(hash)]
		if !ok {
			return nil, "unknown_option"
		}
		if idx < 0 {
			return nil, "ambiguous_option"
		}
		if !slices.Contains(selected, idx) {
			selected = append(selected, idx)
		}
	}
	if max := p.Poll.SelectableOptionsCount; max != nil && *max > 0 && len(selected) > int(*max) {
		return nil, "invalid_vote"
	}
	return selected, ""
}

func (state responseState) summarize(p patch) types.ResponseSummary {
	var index map[string]int
	var counts []int
	if p.Poll != nil {
		index = optionIndex(p.Poll.Options)
		counts = make([]int, len(p.Poll.Options))
	}
	s := types.UnavailableResponses(p.kind(), len(counts))
	var total, known, going, notGoing, maybe int
	for _, r := range state {
		reason := r.Problem
		active := false
		if reason == "" && p.Poll != nil {
			var choices []int
			choices, reason = p.vote(r, index)
			for _, i := range choices {
				counts[i]++
			}
			active = len(choices) > 0
		} else if reason == "" {
			active = true
			switch r.RSVP {
			case "going":
				going++
			case "not_going":
				notGoing++
			case "maybe":
				maybe++
			case "withdrawn":
				active = false
			default:
				reason = "unknown_rsvp"
			}
		}
		if reason != "" {
			if !slices.Contains(s.Reasons, reason) {
				s.Reasons = append(s.Reasons, reason)
			}
			continue
		}
		known++
		if active {
			total++
		}
	}
	slices.Sort(s.Reasons)
	if known == 0 {
		return s
	}
	s.Availability = "observed"
	if len(s.Reasons) > 0 {
		s.Availability = "partial"
	}
	count := func(n int) *int {
		if n == 0 && s.Availability == "partial" {
			return nil
		}
		return &n
	}
	s.Total = count(total)
	for i, n := range counts {
		s.OptionCounts[i] = count(n)
	}
	if p.Event != nil {
		s.RSVPs = &types.RSVPCounts{Going: count(going), NotGoing: count(notGoing), Maybe: count(maybe)}
	}
	return s
}

func responseText(p patch, s types.ResponseSummary) string {
	if s.Total == nil {
		return ""
	}
	var lines []string
	if p.Poll != nil {
		lines = append(lines, fmt.Sprintf("%s voters: %d", s.Availability, *s.Total))
		for i, n := range s.OptionCounts {
			if name := p.Poll.Options[i].Name; name != nil && n != nil {
				unit := "votes"
				if *n == 1 {
					unit = "vote"
				}
				lines = append(lines, fmt.Sprintf("%s (%d %s)", *name, *n, unit))
			}
		}
	} else {
		lines = append(lines, fmt.Sprintf("%s RSVPs: %d", s.Availability, *s.Total))
		for _, c := range []struct {
			name string
			n    *int
		}{{"going", s.RSVPs.Going}, {"not going", s.RSVPs.NotGoing}, {"maybe", s.RSVPs.Maybe}} {
			if c.n != nil {
				lines = append(lines, fmt.Sprintf("%d %s", *c.n, c.name))
			}
		}
	}
	return "\n" + strings.Join(lines, "\n")
}
