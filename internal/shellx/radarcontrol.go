package shellx

import (
	"context"
	"errors"
	"fmt"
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
