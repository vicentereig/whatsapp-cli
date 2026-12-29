package types

// A batch accompanies a parent or targets an existing (possibly not yet
// delivered) parent. Actor and SourceID are transient deduplication inputs.
type ResponseBatch struct {
	Kind    string
	Only    bool
	Updates []ResponseUpdate
}

type ResponseUpdate struct {
	Actor        string `json:"-"`
	ActorAlias   string `json:"-"`
	SourceID     string `json:"-"`
	TimeMS       int64
	Problem      string   `json:",omitempty"`
	Selections   [][]byte `json:",omitempty"`
	QuestionHash []byte   `json:",omitempty"`
	LastEditID   string   `json:",omitempty"`
	RSVP         string   `json:",omitempty"`
}

// Total counts respondents, not selections. OptionCounts follows the current
// option order. A nil count is unknown, even when some responses are visible.
type ResponseSummary struct {
	Availability string      `json:"availability"`
	Total        *int        `json:"total"`
	OptionCounts []*int      `json:"option_counts,omitempty"`
	RSVPs        *RSVPCounts `json:"rsvps,omitempty"`
	Reasons      []string    `json:"reasons,omitempty"`
}

type RSVPCounts struct {
	Going    *int `json:"going"`
	NotGoing *int `json:"not_going"`
	Maybe    *int `json:"maybe"`
}

func UnavailableResponses(kind string, options int) ResponseSummary {
	s := ResponseSummary{Availability: "unavailable"}
	if kind == "poll" {
		s.OptionCounts = make([]*int, options)
	} else {
		s.RSVPs = &RSVPCounts{}
	}
	return s
}
