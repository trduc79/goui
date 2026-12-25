package rdpbridge

import (
	"reflect"
	"testing"
	"time"
)

func TestParseWakeKeys(t *testing.T) {
	for in, want := range map[string][]uint16{
		DefaultWakeKeys: {0x7E, 0x7F},
		" f13 , F24 ":   {0x7C, 0x87},
		"off":           nil,
		"OFF":           nil,
	} {
		got, err := ParseWakeKeys(in)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("ParseWakeKeys(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "F12", "F25", "a", "F15x", "F15,", "F15,F16,F17,F18,F19"} {
		if _, err := ParseWakeKeys(in); err == nil {
			t.Errorf("ParseWakeKeys(%q) accepted", in)
		}
	}
}

func TestWakeCounter(t *testing.T) {
	const a, b, c = 0x7E, 0x7F, 0x80
	t0 := time.Unix(1000, 0)
	type press struct {
		vk uint16
		ms int
	}
	for _, tc := range []struct {
		name    string
		keys    []uint16
		presses []press
		want    int
	}{
		{"in order", []uint16{a, b}, []press{{a, 0}, {b, 50}}, 1},
		{"wrong order", []uint16{a, b}, []press{{b, 0}, {a, 50}}, 0},
		{"too slow", []uint16{a, b}, []press{{a, 0}, {b, 3001}}, 0},
		{"late then again", []uint16{a, b}, []press{{a, 0}, {b, 4000}, {a, 4100}, {b, 4200}}, 1},
		{"restart after a repeat", []uint16{a, b}, []press{{a, 0}, {a, 50}, {b, 100}}, 1},
		{"repeated prefix", []uint16{a, a, b}, []press{{a, 0}, {a, 10}, {a, 20}, {b, 30}}, 1},
		{"stray key between", []uint16{a, b}, []press{{a, 0}, {c, 10}, {b, 20}}, 0},
		{"a press counts once", []uint16{a, a}, []press{{a, 0}, {a, 10}, {a, 20}}, 1},
		{"off", nil, []press{{a, 0}}, 0},
	} {
		w := NewWakeCounter(tc.keys, WakeWithin)
		done := 0
		for _, p := range tc.presses {
			if w.Hit(p.vk, t0.Add(time.Duration(p.ms)*time.Millisecond)) {
				done++
			}
		}
		s := w.Status()
		if done != tc.want || s.Sequences != tc.want || s.Hits != len(tc.presses) {
			t.Errorf("%s: completed %d, status %+v; want %d sequences, %d hits", tc.name, done, s, tc.want, len(tc.presses))
		}
	}
}

func TestWakeStatsDoesNotDriveWindows(t *testing.T) {
	if DrivesWindows(ExecWakeStats) {
		t.Error("wake-stats only reads counters")
	}
}
