package store

import (
	"reflect"
	"slices"

	"github.com/vicentereig/whatsapp-cli/internal/types"
)

// Edits outrank plain creations, even when both were delivered in the same
// second. At equal revision times prefer a cancellation, then the stanza ID.
type revision struct {
	Update bool
	US     int64
	Cancel bool
	Source string
}

func sourceRevision(d types.MessageDetails) revision {
	r := revision{Update: d.IsEdit || !d.EditedAt.IsZero(), US: d.Timestamp.UnixMicro(), Source: d.SourceID}
	if !d.EditedAt.IsZero() {
		r.US = d.EditedAt.UnixMicro()
	}
	if d.Event != nil && d.Event.Canceled != nil {
		r.Cancel = *d.Event.Canceled
	}
	return r
}

func (r revision) newer(old revision) bool {
	switch {
	case r.Update != old.Update:
		return r.Update
	case r.US != old.US:
		return r.US > old.US
	case r.Cancel != old.Cancel:
		return r.Cancel
	default:
		return r.Source > old.Source
	}
}

// A cancellation may carry no title, and the preceding title edit may
// arrive later. Track the winning revision of each supplied field, without
// retaining previous values. Added holds clocks for the tail of Options.
type revisions struct {
	Fields map[string]revision
	Added  []revision
}

type patch struct {
	Event     *types.Event
	Poll      *types.Poll
	Text      string
	Revisions revisions
}

func (p patch) kind() string {
	if p.Event != nil {
		return "event"
	}
	if p.Poll != nil {
		return "poll"
	}
	return "text"
}

func (p patch) content() string {
	if p.Event != nil {
		return p.Event.SearchText()
	}
	if p.Poll != nil {
		return p.Poll.SearchText()
	}
	return p.Text
}

func (p patch) latest() revision {
	var latest revision
	for _, r := range p.Revisions.Fields {
		if r.newer(latest) {
			latest = r
		}
	}
	for _, r := range p.Revisions.Added {
		if r.newer(latest) {
			latest = r
		}
	}
	return latest
}

func mergeField[T any](fields map[string]revision, r revision, name string, dest **T, src *T) {
	if src != nil && r.newer(fields[name]) {
		fields[name] = r
		*dest = src
	}
}

func (p *patch) merge(d types.MessageDetails) {
	r := sourceRevision(d)
	if p.Revisions.Fields == nil {
		p.Revisions.Fields = make(map[string]revision)
	}
	f := p.Revisions.Fields
	switch {
	case d.Event != nil:
		if p.Event == nil {
			p.Event = &types.Event{}
		}
		dst, src := p.Event, d.Event
		mergeField(f, r, "title", &dst.Title, src.Title)
		mergeField(f, r, "description", &dst.Description, src.Description)
		mergeField(f, r, "start", &dst.Start, src.Start)
		mergeField(f, r, "end", &dst.End, src.End)
		mergeField(f, r, "join_link", &dst.JoinLink, src.JoinLink)
		mergeField(f, r, "canceled", &dst.Canceled, src.Canceled)
		mergeField(f, r, "has_reminder", &dst.HasReminder, src.HasReminder)
		mergeField(f, r, "reminder_offset", &dst.ReminderOffsetSec, src.ReminderOffsetSec)
		mergeField(f, r, "extra_guests", &dst.ExtraGuestsAllowed, src.ExtraGuestsAllowed)
		mergeField(f, r, "schedule_call", &dst.IsScheduleCall, src.IsScheduleCall)
		if loc := src.Location; loc != nil && *loc != (types.Location{}) {
			if dst.Location == nil {
				dst.Location = &types.Location{}
			}
			mergeField(f, r, "location", &dst.Location.Name, loc.Name)
			mergeField(f, r, "address", &dst.Location.Address, loc.Address)
			mergeField(f, r, "url", &dst.Location.URL, loc.URL)
			mergeField(f, r, "lat", &dst.Location.Latitude, loc.Latitude)
			mergeField(f, r, "lon", &dst.Location.Longitude, loc.Longitude)
		}
	case d.Poll != nil || d.AddedOption != nil:
		if p.Poll == nil {
			p.Poll = &types.Poll{}
		}
		dst, src := p.Poll, d.Poll
		if src != nil {
			mergeField(f, r, "question", &dst.Question, src.Question)
			mergeField(f, r, "count", &dst.SelectableOptionsCount, src.SelectableOptionsCount)
			mergeField(f, r, "hidden", &dst.HideParticipantName, src.HideParticipantName)
			mergeField(f, r, "allow_add", &dst.AllowAddOption, src.AllowAddOption)
			mergeField(f, r, "shuffle", &dst.ShuffleOptions, src.ShuffleOptions)
			mergeField(f, r, "end", &dst.End, src.End)
			if len(src.Options) > 0 && r.newer(f["options"]) {
				// Replace the ordered snapshot, replaying only later additions.
				old, added := dst.Options, p.Revisions.Added
				dst.Options = slices.Clone(src.Options)
				p.Revisions.Added = nil
				f["options"] = r
				for i, clock := range added {
					p.addOption(clock, old[len(old)-len(added)+i])
				}
			}
		}
		if d.AddedOption != nil {
			p.addOption(r, *d.AddedOption)
		}
	default:
		if r.newer(f["text"]) {
			p.Text = d.Content
			f["text"] = r
		}
	}
}

func (p *patch) addOption(r revision, option types.PollOption) {
	if !r.newer(p.Revisions.Fields["options"]) {
		return
	}
	for _, o := range p.Poll.Options {
		if reflect.DeepEqual(o, option) || (o.Hash != nil && *o.Hash != "" && option.Hash != nil && *o.Hash == *option.Hash) {
			return
		}
	}
	added := p.Revisions.Added
	i := 0
	for i < len(added) && r.newer(added[i]) {
		i++
	}
	if i < len(added) && added[i] == r {
		return
	}
	options := p.Poll.Options
	p.Poll.Options = slices.Insert(options, len(options)-len(added)+i, option)
	p.Revisions.Added = slices.Insert(added, i, r)
}
