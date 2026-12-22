package radar

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Suggestions are proposed changes waiting for a person: an edge the AI thinks
// is missing, or a rule for an unknown failure (docs/plan-radar.md 8.3, 8.4).
// Nothing suggested is used in the map or the classifier until it is accepted.
// The log is append-only and the newest record per id wins.

// Suggestion states.
const (
	SugPending  = "pending"
	SugAccepted = "accepted"
	SugRejected = "rejected"
)

// Suggestion is one proposed edge or rule.
type Suggestion struct {
	ID     string          `json:"id"`
	Kind   string          `json:"kind"` // edge, rule
	Edge   *Edge           `json:"edge,omitempty"`
	Rule   json.RawMessage `json:"rule,omitempty"` // a proposed rule, as JSON (the helper owns its shape)
	Why    string          `json:"why,omitempty"`  // the evidence
	Src    string          `json:"src,omitempty"`  // ai
	Conf   string          `json:"conf,omitempty"`
	State  string          `json:"state"`
	At     time.Time       `json:"at"`
	By     string          `json:"by,omitempty"`
	Reason string          `json:"reason,omitempty"`
}

// LoadSuggestions replays the suggestion log into the newest state per id,
// newest first.
func LoadSuggestions(s *Store) ([]Suggestion, error) {
	byID := map[string]Suggestion{}
	if err := s.Replay("map-suggested", func(line []byte) error {
		var sug Suggestion
		if err := json.Unmarshal(line, &sug); err != nil {
			return err
		}
		byID[sug.ID] = sug
		return nil
	}); err != nil {
		return nil, err
	}
	out := make([]Suggestion, 0, len(byID))
	for _, sug := range byID {
		out = append(out, sug)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].At.Equal(out[j].At) {
			return out[i].ID < out[j].ID
		}
		return out[i].At.After(out[j].At)
	})
	return out, nil
}

// SaveSuggestion appends a suggestion's newest record.
func SaveSuggestion(s *Store, at time.Time, sug Suggestion) (Pos, error) {
	return s.Append("map-suggested", at, sug)
}

// proposalKey is what makes two proposals the same: one edge, or one rule
// (canonical JSON, so key order does not matter).
func proposalKey(sug Suggestion) string {
	switch {
	case sug.Edge != nil:
		return "edge:" + sug.Edge.From + "\x00" + sug.Edge.Kind + "\x00" + sug.Edge.To
	case len(sug.Rule) > 0:
		return "rule:" + canonicalJSON(sug.Rule)
	}
	return ""
}

// canonicalJSON re-encodes JSON with sorted keys.
func canonicalJSON(raw json.RawMessage) string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return string(raw)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return string(raw)
	}
	return string(b)
}

func proposalID(key string) string {
	h := sha256.Sum256([]byte(key))
	return "sg-" + hex.EncodeToString(h[:])[:16]
}

// proposeMu serializes Propose in a process; the hub lock serializes processes.
var proposeMu sync.Mutex

// Propose records a suggestion unless an identical one is pending (or was
// rejected with the same evidence). The id comes from the proposal, so
// proposing the same thing twice is one row.
func Propose(s *Store, at time.Time, sug Suggestion) (Suggestion, bool, error) {
	proposeMu.Lock()
	defer proposeMu.Unlock()
	key := proposalKey(sug)
	if key == "" {
		return sug, false, fmt.Errorf("a suggestion needs an edge or a rule")
	}
	list, err := LoadSuggestions(s)
	if err != nil {
		return sug, false, err
	}
	for _, old := range list {
		if proposalKey(old) != key {
			continue
		}
		switch old.State {
		case SugPending:
			return old, false, nil
		case SugRejected:
			if old.Why == sug.Why {
				return old, false, nil // the same evidence, already turned down
			}
		}
	}
	sug.ID = proposalID(key)
	sug.State = SugPending
	if sug.Src == "" {
		sug.Src = "ai"
	}
	if sug.Conf == "" {
		sug.Conf = "low"
	}
	if sug.At.IsZero() {
		sug.At = at
	}
	sug.Reason = ""
	if _, err := SaveSuggestion(s, at, sug); err != nil {
		return sug, false, err
	}
	return sug, true, nil
}

// ProposeUnknownRule drafts a rule for an incident the classifier could not
// place: a stub with the pipeline and activity names, for a person and Claude to
// make real.
func ProposeUnknownRule(inc Incident) Suggestion {
	pip, act := inc.Root, ""
	if i := strings.LastIndexByte(inc.Root, '/'); i >= 0 {
		pip, act = inc.Root[:i], inc.Root[i+1:]
	}
	when := map[string]any{}
	if act != "" {
		when["activity"] = []string{"^" + regexp.QuoteMeta(act) + "$"}
	}
	if pip != "" {
		when["pipeline"] = []string{"^" + regexp.QuoteMeta(pip) + "$"}
	}
	if len(when) == 0 {
		when["message"] = []string{"(?i)replace-me"} // no root: the team fills it in
	}
	rule, _ := json.Marshal(map[string]any{
		"id":       "rule-" + inc.Day + "-" + strings.NewReplacer("/", "-", " ", "-").Replace(inc.Root),
		"category": "unknown",
		"priority": 10,
		"when":     when,
	})
	return Suggestion{
		Kind: "rule", Rule: rule, Src: "ai", Conf: "low",
		Why: "unknown failure " + inc.ID + " on " + inc.Day + " at " + inc.Root,
	}
}

// ProposeMissingEdge proposes an edge that a run observed and the map does not
// have. It returns false when the map has it, or when a person removed it.
func ProposeMissingEdge(g *Graph, e Edge) (Suggestion, bool) {
	if e.From == "" || e.To == "" || e.Kind == "" || g.HasEdge(e.From, e.Kind, e.To) || g.WasRemoved(e.From, e.Kind, e.To) {
		return Suggestion{}, false
	}
	e.Src, e.Conf = "run", "high"
	return Suggestion{Kind: "edge", Edge: &e, Src: "run", Conf: "high", Why: "observed in a run but not in the map"}, true
}
