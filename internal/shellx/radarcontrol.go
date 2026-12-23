package shellx

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"time"

	"goui/internal/shellx/radar"
)

// The host's control of the running watch: pause, resume, or force it once.
// The helper sets the control channel when it starts the watch, and the host's
// request carries only the operation word (a few bytes).

// errNoWatch says the watch is not running in this helper.
var errNoWatch = errors.New("radar: the watch is not running")

// SetRadarControl gives the service the running watch's control channel.
func (s *Service) SetRadarControl(ch chan<- RadarControl) {
	s.radarMu.Lock()
	s.radarCtl = ch
	s.radarMu.Unlock()
}

// SetRadarProbeTest exposes only the running watch's operator-approved probes.
func (s *Service) SetRadarProbeTest(w *RadarWatch) {
	s.radarMu.Lock()
	s.radarProbe = w
	s.radarMu.Unlock()
}

// RadarCtl sends one control ("pause", "resume", "now") to the watch.
func (s *Service) RadarCtl(op string) error {
	var ctl RadarControl
	switch op {
	case "pause":
		ctl = RadarPause
	case "resume":
		ctl = RadarResume
	case "now":
		ctl = RadarNow
	default:
		return fmt.Errorf("radar: %q is pause, resume or now", op)
	}
	s.radarMu.Lock()
	ch := s.radarCtl
	s.radarMu.Unlock()
	if ch == nil {
		return errNoWatch
	}
	select {
	case ch <- ctl:
		return nil
	default:
		return errors.New("radar: the watch is busy; try again")
	}
}

// radarControl is the radar.control recipe.
func radarControl(ctx context.Context, c *recipeCall) (*Table, error) {
	if err := c.s.RadarCtl(c.p["op"]); err != nil {
		return nil, err
	}
	return &Table{Cols: []string{"op", "sent"}, Rows: [][]any{{c.p["op"], "yes"}}}, nil
}

func radarProbeTest(ctx context.Context, c *recipeCall) (*Table, error) {
	c.s.radarMu.Lock()
	w := c.s.radarProbe
	c.s.radarMu.Unlock()
	if w == nil {
		return nil, errNoWatch
	}
	jobs, ok := w.Runner.Jobs.(*RadarJobs)
	if !ok {
		return nil, errors.New("radar: the running watch cannot test probes")
	}
	if jobs.Probes == nil {
		return nil, errors.New("radar: the running watch has no approved probes")
	}
	p, ok := jobs.Probes.ByID(c.p["id"])
	if !ok {
		return nil, fmt.Errorf("radar: no approved probe %q", c.p["id"])
	}
	observed, err := radar.RunProbes(ctx, &radar.ProbeFile{Probes: []radar.Probe{p}},
		p.DS, jobs.Targets, map[string]radar.Prober{"fs": radar.FsProbe{}}, "")
	if err != nil {
		return nil, err
	}
	out := &Table{Cols: []string{"probe", "object", "arrived", "complete", "size", "how"}}
	for i, o := range observed {
		if i >= 50 {
			c.more = true
			break
		}
		key := sha256.Sum256([]byte(o.Key))
		out.Rows = append(out.Rows, []any{p.ID, fmt.Sprintf("%x", key[:8]),
			o.T.UTC().Format(time.RFC3339), o.Complete, o.Size, o.How})
	}
	return out, nil
}
