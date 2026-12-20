//go:build windows

package appsnap

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCompactKeepsNamedOnScreenAndCaps(t *testing.T) {
	snap := Snapshot{
		Title:        "app",
		ElementCount: 5,
		Elements: []Element{
			{Type: "pane", Name: ""},                       // unnamed: dropped
			{Type: "button", Name: "Chat", Offscreen: true}, // offscreen: dropped
			{Type: "button", Name: "Chat", X: 1, Y: 2, W: 3, H: 4},
			{Type: "text", Name: strings.Repeat("x", 300)}, // long name: cut
			{Type: "text", Name: "third"},                 // beyond cap
		},
	}
	data, err := Compact(snap, 2)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Truncated bool `json:"truncated"`
		Elements  []struct {
			Type string `json:"type"`
			Name string `json:"name"`
		} `json:"elements"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Elements) != 2 || !out.Truncated {
		t.Fatalf("elements=%d truncated=%v", len(out.Elements), out.Truncated)
	}
	if out.Elements[0].Name != "Chat" {
		t.Fatalf("first element = %+v", out.Elements[0])
	}
	if got := len([]rune(out.Elements[1].Name)); got != maxNameRunes {
		t.Fatalf("long name length = %d, want %d", got, maxNameRunes)
	}
}
