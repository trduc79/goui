package edgehub

import (
	"context"
	"os"
	"testing"
	"time"
)

// Opt-in: GOUI_EDGE_LIVE=1 with edgeai installed. It finds edgeai, starts its hub
// if needed and runs the read-only `session` and `profiles` commands. It never
// connects to Edge, so no Allow prompt appears. Prints sizes only.
func TestLiveEdgeHub(t *testing.T) {
	if os.Getenv("GOUI_EDGE_LIVE") != "1" {
		t.Skip("set GOUI_EDGE_LIVE=1")
	}
	exe, err := FindExe("")
	if err != nil {
		t.Skip(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	_, wasAlive := Alive()
	for _, args := range [][]string{{"session"}, {"profiles"}} {
		start := time.Now()
		out, err := Run(ctx, exe, args, true, false)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		t.Logf("%v: %d bytes in %v (hub was running before: %v)", args, len(out), time.Since(start).Round(time.Millisecond), wasAlive)
	}
	if _, ok := Alive(); !ok {
		t.Fatal("hub not alive after the commands")
	}
}
