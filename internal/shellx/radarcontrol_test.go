package shellx

import (
	"context"
	"testing"
)

func TestRadarControlRecipe(t *testing.T) {
	s, _ := newTestService(t, "az", nil)
	if _, err := s.Recipe(context.Background(), recipeArg(t, "radar.control", "pause")); err == nil {
		t.Error("a control without a running watch was accepted")
	}
	if _, err := s.Recipe(context.Background(), recipeArg(t, "radar.probe-test", "orders")); err == nil {
		t.Error("a probe test without a running watch was accepted")
	}
	ch := make(chan RadarControl, 2)
	s.SetRadarControl(ch)
	for op, want := range map[string]RadarControl{"pause": RadarPause, "resume": RadarResume, "now": RadarNow} {
		out, err := s.Recipe(context.Background(), recipeArg(t, "radar.control", op))
		if err != nil {
			t.Errorf("%s: %v", op, err)
			continue
		}
		if got := <-ch; got != want {
			t.Errorf("%s sent %v", op, got)
		}
		cols, rows := rows(t, out)
		if len(cols) != 2 || len(rows) != 1 || rows[0][0] != op {
			t.Errorf("%s reply = %v %v", op, cols, rows)
		}
	}
	// An unknown operation is refused before anything is sent.
	if _, err := s.Recipe(context.Background(), recipeArg(t, "radar.control", "stop")); err == nil {
		t.Error("an unknown operation was accepted")
	}
}
