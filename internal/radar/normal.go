package radar

import (
	"math"
	"sort"
	"time"
)

// Normal behavior (docs/plan-radar.md 6.12): what history says is usual, and
// the warnings when today is different. These are warnings, not misses: they
// show on the dashboard and in the brief, and only a route that asks raises an
// alert. Robust statistics (median, MAD), so one bad morning does not move the
// baseline.

// minBaseline is the history needed before a warning is trusted (cold start).
const minBaseline = 10

// VolumeBaseline is the usual row count of a dataset, per comparable period.
type VolumeBaseline struct {
	Median float64 `json:"median"`
	MAD    float64 `json:"mad"`
	Min    float64 `json:"min"`
	Max    float64 `json:"max"`
	N      int     `json:"n"`
}

// NewVolumeBaseline summarizes the counts of comparable periods (the caller
// picks them: the same weekday, no holidays, no periods marked expected).
func NewVolumeBaseline(counts []float64) VolumeBaseline {
	if len(counts) == 0 {
		return VolumeBaseline{}
	}
	s := append([]float64(nil), counts...)
	sort.Float64s(s)
	med := medianOf(s)
	dev := make([]float64, len(s))
	for i, v := range s {
		dev[i] = math.Abs(v - med)
	}
	sort.Float64s(dev)
	return VolumeBaseline{Median: med, MAD: medianOf(dev), Min: s[0], Max: s[len(s)-1], N: len(s)}
}

func medianOf(sorted []float64) float64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	if n%2 == 1 {
		return sorted[n/2]
	}
	return (sorted[n/2-1] + sorted[n/2]) / 2
}

// VolumeWarning names the check a row count fails, or "" when it is normal:
// empty (0 when it is never 0), drop (below half the median or the minimum
// minus 3 MAD) or spike (above twice the median or the maximum plus 3 MAD).
func (b VolumeBaseline) VolumeWarning(rows int64) string {
	if b.N < minBaseline {
		return "" // learning
	}
	v := float64(rows)
	switch {
	case v == 0 && b.Median > 0:
		return "empty"
	case v < b.Median*0.5 || v < b.Min-3*b.MAD:
		return "drop"
	case v > b.Median*2 || v > b.Max+3*b.MAD:
		return "spike"
	}
	return ""
}

// SameAsLast flags a period that has exactly the previous one's rows and
// content hash: a resent old file, or a load that did not refresh.
func SameAsLast(rows, lastRows int64, hash, lastHash string) bool {
	return rows > 0 && rows == lastRows && hash != "" && hash == lastHash
}

// RuntimeWarning compares a run with a node's baseline: "running long" (still
// in progress), "long queue", "slower than usual", "slow because of volume",
// "faster than usual", or "".
func RuntimeWarning(st Stats, r Run, now time.Time, normalRows float64) string {
	if st.N == 0 {
		return ""
	}
	if r.Status == "Running" {
		elapsed := int64(now.Sub(r.Start).Seconds())
		if elapsed > st.P90 && elapsed > st.P50+300 {
			return "running long"
		}
		return ""
	}
	d := r.Dur()
	if d == 0 {
		return ""
	}
	if st.Queue > 0 && r.Queue > st.Queue && r.Queue > 300 {
		return "long queue"
	}
	slow := d > st.P90*3/2
	perRowHigh := false
	if r.Rows > 0 && normalRows > 0 && st.P50 > 0 {
		perRowHigh = (float64(d) / float64(r.Rows)) > (float64(st.P50)/normalRows)*3/2
	}
	switch {
	case slow && perRowHigh:
		return "slower than usual"
	case slow:
		return "slow because of volume"
	case d < st.P50/2 && r.Rows > 0 && float64(r.Rows) < normalRows/2:
		return "faster than usual"
	}
	return ""
}
