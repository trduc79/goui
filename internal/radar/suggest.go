package radar

import (
	"encoding/json"
	"sort"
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
