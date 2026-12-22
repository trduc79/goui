package plugin

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestStatBookAddsUpCalls(t *testing.T) {
	b := &StatBook{by: map[string]*PluginStat{}}
	b.Record(CallStat{Plugin: "edge", Command: "status", Duration: 100 * time.Millisecond, OutBytes: 500})
	b.Record(CallStat{Plugin: "edge", Command: "tabs", Duration: 300 * time.Millisecond, OutBytes: 1500, HubWait: 2 * time.Second, Truncated: true})
	b.Record(CallStat{Plugin: "edge", Command: "tabs", Duration: 50 * time.Millisecond, Err: true, Timeout: true})
	b.Record(CallStat{Plugin: "other", Command: "x", Duration: time.Second})

	got := b.Snapshot()
	if len(got) != 2 || got[0].Plugin != "edge" || got[1].Plugin != "other" {
		t.Fatalf("snapshot = %+v", got)
	}
	e := got[0]
	if e.Calls != 3 || e.Errors != 1 || e.Timeouts != 1 || e.Truncated != 1 || e.HubStarts != 1 {
		t.Errorf("counts = %+v", e)
	}
	if e.Total != 450*time.Millisecond || e.Max != 300*time.Millisecond || e.Last != 50*time.Millisecond || e.Avg() != 150*time.Millisecond {
		t.Errorf("durations = total %v max %v last %v avg %v", e.Total, e.Max, e.Last, e.Avg())
	}
	if e.OutBytes != 2000 || e.LastCmd != "tabs" || e.HubWait != 2*time.Second {
		t.Errorf("rest = %+v", e)
	}
}

func TestStatBookTakeChangedIsQuietWhenIdle(t *testing.T) {
	b := &StatBook{by: map[string]*PluginStat{}}
	if _, ok := b.TakeChanged(); ok {
		t.Error("changed with no calls")
	}
	b.Record(CallStat{Plugin: "edge", Command: "status"})
	if s, ok := b.TakeChanged(); !ok || len(s) != 1 {
		t.Errorf("after a call = %v, %v", s, ok)
	}
	if _, ok := b.TakeChanged(); ok {
		t.Error("still changed after being taken")
	}
}

func TestStatBookOnCall(t *testing.T) {
	b := &StatBook{by: map[string]*PluginStat{}}
	var calls []CallStat
	var totals []PluginStat
	b.SetOnCall(func(c CallStat, p PluginStat) { calls = append(calls, c); totals = append(totals, p) })
	b.Record(CallStat{Plugin: "edge", Command: "status"})
	b.Record(CallStat{Plugin: "edge", Command: "tabs"})
	if len(calls) != 2 || totals[1].Calls != 2 || calls[1].Command != "tabs" {
		t.Errorf("calls %+v totals %+v", calls, totals)
	}
}

func TestFormatCall(t *testing.T) {
	c := CallStat{Plugin: "edge", Command: "tabs", Duration: 1500 * time.Millisecond, HubWait: time.Second, OutBytes: 2048, Truncated: true}
	line := FormatCall(c)
	for _, want := range []string{"plugin edge tabs: ok 1.5s", "hub start 1.0s", "out 2.0KB cut"} {
		if !strings.Contains(line, want) {
			t.Errorf("%q is missing %q", line, want)
		}
	}
	if len(line) > 90 {
		t.Errorf("call line is %d characters, too long for the billboard: %q", len(line), line)
	}
	c.Err, c.Timeout = true, true
	if !strings.Contains(FormatCall(c), ": timeout ") {
		t.Error("a timed-out call is not reported as a timeout")
	}
	c.Timeout = false
	if !strings.Contains(FormatCall(c), ": failed ") {
		t.Error("a failed call is not reported as failed")
	}

	p := PluginStat{Plugin: "edge", Calls: 4, Errors: 1, Timeouts: 1, HubStarts: 1, Total: 4 * time.Second, Max: 2 * time.Second}
	total := FormatTotal(p)
	for _, want := range []string{"edge: 4 calls, 1 failed", "avg 1.0s", "max 2.0s", "1 timeouts", "1 hub starts"} {
		if !strings.Contains(total, want) {
			t.Errorf("%q is missing %q", total, want)
		}
	}
}

// Run records the calls the manifest accepted, with the command name only, and
// leaves refused calls out.
func TestRunRecordsStats(t *testing.T) {
	Stats.Reset()
	t.Cleanup(Stats.Reset)
	m := &Manifest{Name: "fake", Commands: []Command{{Name: "/c", Positional: true}}}
	ctx := context.Background()

	if _, err := m.Run(ctx, "cmd", []string{"/c", "exit 0"}, RunOptions{}); err != nil {
		t.Fatalf("ok call: %v", err)
	}
	if _, err := m.Run(ctx, "cmd", []string{"/c", "exit 3"}, RunOptions{}); err == nil {
		t.Fatal("a failing program reported no error")
	}
	if _, err := m.Run(ctx, "cmd", []string{"/k", "secret-argument"}, RunOptions{}); err == nil {
		t.Fatal("a command outside the manifest was accepted")
	}

	got := Stats.Snapshot()
	if len(got) != 1 {
		t.Fatalf("snapshot = %+v", got)
	}
	p := got[0]
	if p.Plugin != "fake" || p.Calls != 2 || p.Errors != 1 || p.LastCmd != "/c" {
		t.Errorf("stat = %+v (the refused call must not be recorded)", p)
	}
	if p.Total <= 0 {
		t.Errorf("total = %v", p.Total)
	}
}
