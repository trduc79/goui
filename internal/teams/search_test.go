//go:build windows

package teams

import (
	"testing"

	"goui/internal/uia"
)

func TestSearchItems(t *testing.T) {
	el := func(typ, name string, off bool) uia.Element { return uia.Element{Type: typ, Name: name, Offscreen: off} }
	elems := []uia.Element{
		el("tabitem", "People", false),
		el("tabitem", "Messages", false),
		el("tabitem", "Files", false),
		el("toolbar", "filters", false),
		el("button", "From filter", false),
		el("button", "More filters", false),
		el("text", "No results for x", false),
		el("group", "", false),
		el("listitem", "hidden", true),
		el("listitem", "A result", false),
		{Type: "control(50010)", Name: "System"},
		el("text", "after chrome", false),
	}
	got := searchItems(elems, 0)
	if len(got) != 2 || got[0].Name != "No results for x" || got[1].Name != "A result" {
		t.Fatalf("items = %+v", got)
	}
	if got := searchItems(elems, 1); len(got) != 1 {
		t.Fatalf("limit not applied: %+v", got)
	}
	if tabs := searchTabs(elems); len(tabs) != 3 {
		t.Fatalf("tabs = %v", tabs)
	}
}
