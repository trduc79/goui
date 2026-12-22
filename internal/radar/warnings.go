package radar

import (
	"encoding/json"
	"sort"
	"time"
)

// Warnings from normal behavior (docs/plan-radar.md 6.12), for the hub and the
// dashboard. They are warnings, not misses: an alert needs a route that asks.

// Warning is one normal-behavior warning.
type Warning struct {
	Node   string    `json:"node"`
	Kind   string    `json:"kind"` // running long, slower than usual, empty, drop, ...
	At     time.Time `json:"at,omitempty"`
	Detail string    `json:"detail,omitempty"`
}

// RuntimeWarnings checks the newest run of each node against a baseline of the
// earlier ones (a run is never judged against itself).
func (s *Session) RuntimeWarnings(now time.Time) []Warning {
	var out []Warning
	for _, node := range s.Timing.Nodes() {
		runs := s.Timing.Runs(node)
		if len(runs) < 2 {
			continue
		}
		r := runs[len(runs)-1]
		hist := runs[:len(runs)-1]
		st := statsOf(node, hist)
		var rows []float64
		for _, h := range hist {
			if h.Rows > 0 {
				rows = append(rows, float64(h.Rows))
			}
		}
		normalRows := 0.0
		if len(rows) > 0 {
			normalRows = NewVolumeBaseline(rows).Median
		}
		if k := RuntimeWarning(st, r, now, normalRows); k != "" {
			out = append(out, Warning{Node: node, Kind: k, At: r.Start})
		}
	}
	sortWarnings(out)
	return out
}

// VolumeWarnings compares each dataset's newest period with its earlier ones.
// The baseline is every earlier period (the same-weekday split comes when the
// calendar is wired in here).
func (s *Session) VolumeWarnings() ([]Warning, error) {
	by := map[string]map[string]int64{} // dataset -> period -> rows (the last update wins)
	if err := s.store.Replay("updates", func(line []byte) error {
		var e Event
		if err := json.Unmarshal(line, &e); err != nil {
			return err
		}
		if e.DS == "" || e.kind() != EvUpdate {
			return nil
		}
		if by[e.DS] == nil {
			by[e.DS] = map[string]int64{}
		}
		by[e.DS][e.Period] = e.Rows
		return nil
	}); err != nil {
		return nil, err
	}
	var out []Warning
	for ds, periods := range by {
		list := make([]string, 0, len(periods))
		for p := range periods {
			list = append(list, p)
		}
		sort.Strings(list) // period keys sort in time order
		if len(list) < 2 {
			continue
		}
		newest := list[len(list)-1]
		counts := make([]float64, 0, len(list)-1)
		for _, p := range list[:len(list)-1] {
			counts = append(counts, float64(periods[p]))
		}
		if k := NewVolumeBaseline(counts).VolumeWarning(periods[newest]); k != "" {
			out = append(out, Warning{Node: ds, Kind: k, Detail: "period " + newest})
		}
	}
	sortWarnings(out)
	return out, nil
}

func sortWarnings(list []Warning) {
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].Kind != list[j].Kind {
			return list[i].Kind < list[j].Kind
		}
		return list[i].Node < list[j].Node
	})
}
