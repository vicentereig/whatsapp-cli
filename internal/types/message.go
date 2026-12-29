package types

import (
	"strings"
	"time"
)

// MessageDetails contains normalized archive inputs.
// ID is the target row, SourceID is the incoming stanza ID.
// Timestamp is the source timestamp (the original sent time for creations).
// On edits keep the original row's sender and sent time and order by EditedAt.
// AddedOption is a delta to merge into the target poll, never a replacement.
type MessageDetails struct {
	ID, SourceID, ChatJID, Sender string
	Timestamp                     time.Time
	IsFromMe                      bool
	IsEdit                        bool
	EditedAt                      time.Time
	Content                       string
	Media                         *MediaInfo
	Event                         *Event
	Poll                          *Poll
	AddedOption                   *PollOption
	Responses                     *ResponseBatch `json:"-"`
}

// Optional fields preserve the distinction between absent and explicit
// false, zero or empty values, including in sparse cancellation messages.
type Event struct {
	Title              *string    `json:"title,omitempty"`
	Description        *string    `json:"description,omitempty"`
	Start              *time.Time `json:"start,omitempty"`
	End                *time.Time `json:"end,omitempty"`
	Location           *Location  `json:"location,omitempty"`
	JoinLink           *string    `json:"join_link,omitempty"`
	Canceled           *bool      `json:"canceled,omitempty"`
	HasReminder        *bool      `json:"has_reminder,omitempty"`
	ReminderOffsetSec  *int64     `json:"reminder_offset_sec,omitempty"`
	ExtraGuestsAllowed *bool      `json:"extra_guests_allowed,omitempty"`
	IsScheduleCall     *bool      `json:"is_schedule_call,omitempty"`
}

type Location struct {
	Name      *string  `json:"name,omitempty"`
	Address   *string  `json:"address,omitempty"`
	URL       *string  `json:"url,omitempty"`
	Latitude  *float64 `json:"latitude,omitempty"`
	Longitude *float64 `json:"longitude,omitempty"`
}

type Poll struct {
	Question               *string      `json:"question,omitempty"`
	Options                []PollOption `json:"options"`
	SelectableOptionsCount *uint32      `json:"selectable_options_count,omitempty"`
	HideParticipantName    *bool        `json:"hide_participant_name,omitempty"`
	AllowAddOption         *bool        `json:"allow_add_option,omitempty"`
	ShuffleOptions         *bool        `json:"shuffle_options,omitempty"`
	End                    *time.Time   `json:"end,omitempty"`
}

type PollOption struct {
	Name     *string    `json:"name,omitempty"`
	Hash     *string    `json:"hash,omitempty"`
	DateTime *time.Time `json:"datetime,omitempty"`
}

// SearchText can be rebuilt after merging an edit or option into a saved record.
func (e Event) SearchText() string {
	fields := []*string{e.Title, e.Description}
	if e.Location != nil {
		fields = append(fields, e.Location.Name, e.Location.Address)
	}
	fields = append(fields, searchTime(e.Start), searchTime(e.End), e.JoinLink)
	if e.Canceled != nil && *e.Canceled {
		fields = append(fields, new("canceled"))
	}
	return joinFields(fields)
}

func (p Poll) SearchText() string {
	fields := []*string{p.Question}
	for _, option := range p.Options {
		fields = append(fields, option.Name, searchTime(option.DateTime))
	}
	return joinFields(append(fields, searchTime(p.End)))
}

func searchTime(t *time.Time) *string {
	if t == nil {
		return nil
	}
	return new(t.UTC().Format(time.RFC3339Nano))
}

func joinFields(fields []*string) string {
	var parts []string
	for _, field := range fields {
		if field != nil && *field != "" {
			parts = append(parts, *field)
		}
	}
	return strings.Join(parts, "\n")
}
