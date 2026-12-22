package radar

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// The triage loop (docs/plan-radar.md 7.3, 7.5): a watch tick finds a failure,
// the helper walks it (adf.why), and this turns the packet into an incident and,
// through the commitments, into alerts. One cause is one incident and one alert,
// never one per affected dataset.
//
// The loop is deterministic and testable: Apply takes a packet and a time, and
// the caller appends the incident and the alerts to the store.

// TriagePacket is what one failure walk found (the compact part of adf.why).
type TriagePacket struct {
	Run       string    `json:"run"`
	Pipeline  string    `json:"pipeline,omitempty"`
	At        time.Time `json:"at"`
	Recovered bool      `json:"-"`
	Category  string    `json:"cat,omitempty"`
	Sig       string    `json:"sig,omitempty"`
	Root      string    `json:"root,omitempty"`
	Dataset   string    `json:"dataset,omitempty"` // the failed leaf's output store
	Message   string    `json:"msg,omitempty"`
}

// Alert is one raised alert. Key is (commitment, period, kind): the same key
// never fires twice.
type Alert struct {
	Key      string    `json:"key"`
	Kind     string    `json:"kind"` // at-risk, missed, landed, blind
	Commit   string    `json:"commitment"`
	Period   string    `json:"period,omitempty"`
	Tier     string    `json:"tier,omitempty"`
	Incident string    `json:"incident,omitempty"`
	Text     string    `json:"text"`
	At       time.Time `json:"at"`
}

// Triage is the loop's state: the incidents, the commitments, the map (to know
// what a failure affects) and the alert keys already raised in this process.
//
// It has no lock: the hub is its one owner and serializes access, exactly like
// the Graph and the Store.
type Triage struct {
	Incidents   *Incidents
	Commitments []Commit
	Graph       *Graph
	Calendar    *Holidays
	raised      map[string]bool
	impacted    map[string]map[string]float64 // incident -> commitment id -> weight
}

// NewTriage makes a loop over an incident set.
func NewTriage(inc *Incidents, commits []Commit, g *Graph) *Triage {
	return &Triage{Incidents: inc, Commitments: commits, Graph: g,
		raised: map[string]bool{}, impacted: map[string]map[string]float64{}}
}

// LoadTriage makes a loop and seeds its raised alert keys from the alert log,
// so a restart does not alert again for what was already sent.
func LoadTriage(s *Store, inc *Incidents, commits []Commit, g *Graph) (*Triage, error) {
	t := NewTriage(inc, commits, g)
	alerts, err := LoadAlerts(s)
	if err != nil {
		return nil, err
	}
	t.SeedAlerts(alerts)
	return t, nil
}

// LoadAlerts replays the alert log.
func LoadAlerts(s *Store) ([]Alert, error) {
	var out []Alert
	err := s.Replay("alerts", func(line []byte) error {
		var a Alert
		if err := json.Unmarshal(line, &a); err != nil {
			return err
		}
		out = append(out, a)
		return nil
	})
	return out, err
}

// SeedAlerts marks keys that were already raised (from the alert log).
func (t *Triage) SeedAlerts(alerts []Alert) {
	for _, a := range alerts {
		if a.Key != "" {
			t.raised[a.Key] = true
		}
	}
}

// Raised reports whether an alert key was already fired in this process.
func (t *Triage) Raised(key string) bool { return t.raised[key] }

func tierWeight(tier string) float64 {
	switch tier {
	case "critical":
		return 3
	case "important":
		return 2
	}
	return 1
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// Apply folds one packet into its incident and returns the new alerts. It does
// not write to the store: the caller saves the incident and the alerts.
func (t *Triage) Apply(p TriagePacket, now time.Time, loc *time.Location) (Incident, []Alert) {
	if loc == nil {
		loc = time.UTC
	}
	at := p.At
	if at.IsZero() {
		at = now
	}
	day := at.In(loc).Format("2006-01-02")
	id := p.Sig + "-" + day
	if p.Sig == "" {
		id = "run-" + p.Run
	}
	inc, ok := t.Incidents.Get(id)
	if !ok {
		inc = Incident{ID: id, Day: day, State: IncOpen, First: at}
	} else if inc.State == IncRecovered && !p.Recovered {
		inc.State = IncOpen // it failed again: the incident is open again
	}
	if at.After(inc.Last) {
		inc.Last = at
	}
	if p.Sig != "" {
		inc.Sig = p.Sig
	}
	if p.Category != "" {
		inc.Category = p.Category
	}
	if p.Root != "" {
		inc.Root = p.Root
	}
	if p.Run != "" && !contains(inc.Members, p.Run) {
		inc.Members = append(inc.Members, p.Run)
	}

	affected := map[string]bool{}
	if p.Dataset != "" {
		affected[p.Dataset] = true
	}
	if p.Root != "" {
		affected[p.Root] = true // when the dataset is unknown, the root is the best handle
	}
	if p.Dataset != "" && t.Graph != nil {
		for _, d := range t.Graph.Downstream(p.Dataset, 0) {
			affected[d] = true
		}
	}
	set := t.impacted[inc.ID]
	if set == nil {
		set = map[string]float64{}
		t.impacted[inc.ID] = set
	}
	var alerts []Alert
	for _, c := range t.Commitments {
		if !anyAffected(c.DS, affected) {
			continue
		}
		set[c.ID] = tierWeight(c.Tier) // the impact is the union over the incident's packets
		if c.Tier == "watch" || p.Recovered {
			continue
		}
		kind := "at-risk"
		grace := time.Duration(0)
		if c.Grace != "" {
			grace, _ = time.ParseDuration(c.Grace)
		}
		due, dueOK := c.DueOnWith(now, loc, t.Calendar)
		if !dueOK {
			// Not due today, but the promise for the required period may
			// already be missed (a holiday or a non-matching day).
			d, ok := c.dueForPeriod(c.requiredPeriod(now, loc), loc, t.Calendar)
			if !ok || now.Before(d.Add(grace)) {
				continue
			}
			kind = "missed"
		} else if !now.Before(due.Add(grace)) {
			kind = "missed"
		}
		if kind == "at-risk" && c.Tier != "critical" {
			continue // at-risk interrupts only for critical promises (7.5)
		}
		period := c.requiredPeriod(now, loc)
		key := c.ID + "|" + period + "|" + kind
		if t.raised[key] {
			continue
		}
		t.raised[key] = true
		text := fmt.Sprintf("%s · %s due %s · cause: %s failure (#%s)", strings.ToUpper(kind), c.DS, c.By, p.Category, inc.ID)
		alerts = append(alerts, Alert{Key: key, Kind: kind, Commit: c.ID, Period: period, Tier: c.Tier, Incident: inc.ID, Text: text, At: now})
	}
	impact := 0.0
	for _, wgt := range set {
		impact += wgt
	}
	inc.Impact = impact
	t.Incidents.Put(inc)
	return inc, alerts
}

// dsMatches matches a commitment's dataset key: exact, or a pattern with '*'
// (the plan allows sql:dw/DW/fin.* and similar).
func dsMatches(pattern, ds string) bool {
	if pattern == ds {
		return true
	}
	if i := strings.IndexByte(pattern, '*'); i >= 0 {
		return strings.HasPrefix(ds, pattern[:i])
	}
	return false
}

func anyAffected(pattern string, affected map[string]bool) bool {
	for ds := range affected {
		if ds != "" && dsMatches(pattern, ds) {
			return true
		}
	}
	return false
}

// SaveAlerts appends the alerts and marks them raised only once they are
// written, so a failed save does not lose one.
func (t *Triage) SaveAlerts(s *Store, at time.Time, alerts []Alert) error {
	for _, a := range alerts {
		if _, err := s.Append("alerts", at, a); err != nil {
			return err
		}
		t.raised[a.Key] = true
	}
	return nil
}
