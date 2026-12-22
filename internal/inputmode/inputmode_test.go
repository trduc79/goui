package inputmode

import (
	"strings"
	"testing"
)

func TestTableIsComplete(t *testing.T) {
	for _, e := range Table {
		if e.App == "" || e.Commands == "" || e.How == "" {
			t.Errorf("incomplete entry: %+v", e)
		}
		switch e.Mode {
		case Background, Brief, Foreground:
		default:
			t.Errorf("%s %s: bad mode %q", e.App, e.Commands, e.Mode)
		}
		if e.Evidence != Measured && e.Evidence != Code {
			t.Errorf("%s %s: bad evidence %q", e.App, e.Commands, e.Evidence)
		}
	}
	for _, app := range []string{"teams", "slack", "onenote", "excel", "word", "storageexplorer", "windowsapp", "remotedesktop", "act", "edge", "remote host"} {
		if len(ForApp(app)) == 0 {
			t.Errorf("no entry for %s", app)
		}
	}
}

func TestRenderers(t *testing.T) {
	es := ForApp("teams")
	if !strings.Contains(Text(es), "search, clear-search") || !strings.Contains(Markdown(es), "| teams |") {
		t.Fatal("renderers lost entries")
	}
	if len(ForApp("TEAMS")) != len(es) {
		t.Fatal("filter is case sensitive")
	}
}
