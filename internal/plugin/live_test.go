package plugin

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Opt-in: GOUI_PLUGIN_LIVE=1 with edgeai installed. Finds edgeai, starts its hub
// if needed and runs the read-only `session` and `profiles` commands. It never
// connects to Edge, so no Allow prompt appears. Prints sizes only.
func TestLiveEdgePlugin(t *testing.T) {
	if os.Getenv("GOUI_PLUGIN_LIVE") != "1" {
		t.Skip("set GOUI_PLUGIN_LIVE=1")
	}
	// Never depend on the developer's real blocklist file, which the portal
	// can write.
	t.Setenv("GOUI_PLUGIN_BLOCKLIST", filepath.Join(t.TempDir(), "disabled.json"))
	r, _ := Load()
	m, _ := r.Get("edge")
	exe, err := m.FindExe("")
	if err != nil {
		t.Skip(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	_, was := m.Alive()
	for _, args := range [][]string{{"session"}, {"profiles"}} {
		start := time.Now()
		out, err := m.Run(ctx, exe, args, RunOptions{AutoStart: true})
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		t.Logf("%v: %d bytes in %v (hub was running before: %v)", args, len(out), time.Since(start).Round(time.Millisecond), was)
	}
	if _, ok := m.Alive(); !ok {
		t.Fatal("hub not alive after the commands")
	}
}
