package radar

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"time"
)

// history returns a bounded recent view of recorded runs and dataset updates.
func (a *API) history(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 100 {
			fail(w, http.StatusBadRequest, "limit must be 1..100")
			return
		}
		limit = n
	}
	var at time.Time
	if raw := r.URL.Query().Get("at"); raw != "" {
		var err error
		at, err = time.Parse(time.RFC3339, raw)
		if err != nil {
			fail(w, http.StatusBadRequest, "at: %v", err)
			return
		}
	}
	node := r.URL.Query().Get("node")
	runs := make([]Run, 0, limit)
	if err := a.store.Replay("runs", func(line []byte) error {
		var run Run
		if err := json.Unmarshal(line, &run); err != nil {
			return fmt.Errorf("run history: %w", err)
		}
		if (node != "" && run.Node != node) || (!at.IsZero() && run.Start.After(at)) {
			return nil
		}
		runs = append(runs, run)
		if len(runs) > limit {
			oldest := 0
			for i := 1; i < len(runs); i++ {
				if runs[i].Start.Before(runs[oldest].Start) {
					oldest = i
				}
			}
			runs = append(runs[:oldest], runs[oldest+1:]...)
		}
		return nil
	}); err != nil {
		fail(w, http.StatusInternalServerError, "%v", err)
		return
	}
	updates := make([]Event, 0, limit)
	if err := a.store.Replay("updates", func(line []byte) error {
		var update Event
		if err := json.Unmarshal(line, &update); err != nil {
			return fmt.Errorf("update history: %w", err)
		}
		seen := update.Seen
		if seen.IsZero() {
			seen = update.T
		}
		if (node != "" && update.DS != node) || (!at.IsZero() && seen.After(at)) {
			return nil
		}
		updates = append(updates, update)
		if len(updates) > limit {
			oldest := 0
			for i := 1; i < len(updates); i++ {
				left, right := updates[i].Seen, updates[oldest].Seen
				if left.IsZero() {
					left = updates[i].T
				}
				if right.IsZero() {
					right = updates[oldest].T
				}
				if left.Before(right) {
					oldest = i
				}
			}
			updates = append(updates[:oldest], updates[oldest+1:]...)
		}
		return nil
	}); err != nil {
		fail(w, http.StatusInternalServerError, "%v", err)
		return
	}
	sort.SliceStable(runs, func(i, j int) bool { return runs[i].Start.After(runs[j].Start) })
	sort.SliceStable(updates, func(i, j int) bool {
		left, right := updates[i].Seen, updates[j].Seen
		if left.IsZero() {
			left = updates[i].T
		}
		if right.IsZero() {
			right = updates[j].T
		}
		return left.After(right)
	})
	writeJSON(w, http.StatusOK, struct {
		Runs    []Run   `json:"runs"`
		Updates []Event `json:"updates"`
	}{runs, updates})
}
