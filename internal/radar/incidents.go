package radar

import (
	"encoding/json"
	"fmt"
	"sort"
	"time"
)

// Incidents are one root cause on one day (docs/plan-radar.md 7.3). The record
// is append-only: every change writes the whole incident again under the
// "incidents" log kind, and the newest record per id wins. Notes are part of it.
//
// Writes go through the hub (the one Store writer). A tool that runs beside the
// hub cannot append; it reports that instead of writing behind its back.

// Incident states.
const (
	IncOpen       = "open"
	IncRecovered  = "recovered"
	IncAcked      = "acknowledged"
	IncResolved   = "resolved"
	IncMuted      = "muted"
	IncOperations = "ack note resolve"
)

// Note is one entry in an incident's history.
type Note struct {
	At   time.Time `json:"at"`
	Who  string    `json:"who"`
	Kind string    `json:"kind"` // ack, note, resolve
	Text string    `json:"text,omitempty"`
	Jira string    `json:"jira,omitempty"`
}

// Incident is one root cause on one day.
type Incident struct {
	ID       string    `json:"id"`
	Day      string    `json:"day"` // YYYY-MM-DD
	Sig      string    `json:"sig"`
	Category string    `json:"cat"`
	Root     string    `json:"root,omitempty"`
	State    string    `json:"state"`
	Impact   float64   `json:"impact,omitempty"`
	Members  []string  `json:"members,omitempty"` // top-level runs
	Jira     string    `json:"jira,omitempty"`
	First    time.Time `json:"first"`
	Last     time.Time `json:"last"`
	Notes    []Note    `json:"notes,omitempty"`
}

// Incidents is the current set, replayed from the log.
type Incidents struct {
	byID map[string]*Incident
}

// LoadIncidents replays the incident log.
func LoadIncidents(s *Store) (*Incidents, error) {
	in := &Incidents{byID: map[string]*Incident{}}
	if err := s.Replay("incidents", func(line []byte) error {
		var inc Incident
		if err := json.Unmarshal(line, &inc); err != nil {
			return err
		}
		in.Put(inc)
		return nil
	}); err != nil {
		return nil, err
	}
	return in, nil
}

// Put takes a record into the in-memory set (the newest record per id wins).
func (in *Incidents) Put(inc Incident) {
	if in.byID == nil {
		in.byID = map[string]*Incident{}
	}
	c := inc
	in.byID[inc.ID] = &c
}

// Get returns one incident.
func (in *Incidents) Get(id string) (Incident, bool) {
	inc, ok := in.byID[id]
	if !ok {
		return Incident{}, false
	}
	return *inc, true
}

// List returns the incidents of a day (all days when day is empty), the worst
// impact first, then the newest.
func (in *Incidents) List(day string) []Incident {
	var out []Incident
	for _, inc := range in.byID {
		if day != "" && inc.Day != day {
			continue
		}
		out = append(out, *inc)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Impact != out[j].Impact {
			return out[i].Impact > out[j].Impact
		}
		if !out[i].First.Equal(out[j].First) {
			return out[i].First.After(out[j].First)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// Transition returns the incident after an operation. It does not change the
// set: the caller appends the result to the log first, then Puts it.
func Transition(cur Incident, op, who, text, jira string, at time.Time) (Incident, error) {
	switch op {
	case "ack":
		if cur.State == IncResolved {
			return cur, fmt.Errorf("%s is already resolved", cur.ID)
		}
		cur.State = IncAcked
	case "note":
		if text == "" {
			return cur, fmt.Errorf("note: give the text")
		}
	case "resolve":
		cur.State = IncResolved
		if jira != "" {
			cur.Jira = jira
		}
	default:
		return cur, fmt.Errorf("unknown operation %q (ack, note, resolve)", op)
	}
	cur.Last = at
	cur.Notes = append(append([]Note(nil), cur.Notes...), Note{At: at, Who: who, Kind: op, Text: text, Jira: jira})
	return cur, nil
}

// SaveIncident appends the incident's newest record.
func SaveIncident(s *Store, at time.Time, inc Incident) (Pos, error) {
	return s.Append("incidents", at, inc)
}
