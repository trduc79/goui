//go:build windows

package appwin

import "testing"

func TestScore(t *testing.T) {
	m := Match{Name: "Slack Desktop", Classes: []string{"chrome_widgetwin"}, Title: "slack"}
	tests := []struct {
		name    string
		visible bool
		class   string
		title   string
		want    int
	}{
		{"visible main", true, "chrome_widgetwin_1", "general - slack", 33},
		{"hidden main in tray", false, "chrome_widgetwin_1", "general - slack", 23},
		{"visible titled helper", true, "chrome_widgetwin_0", "something else", 13},
		{"visible empty helper", true, "chrome_widgetwin_0", "", 7},
		{"hidden empty helper", false, "chrome_widgetwin_0", "", -3},
		{"unrelated window", true, "notepad", "notepad", -1},
	}
	for _, tt := range tests {
		if got := score(m, tt.visible, tt.class, tt.title); got != tt.want {
			t.Errorf("%s: score = %d, want %d", tt.name, got, tt.want)
		}
	}
	// A hidden main window (tray) must outrank a visible non-main window.
	if score(m, false, "chrome_widgetwin_1", "general - slack") <= score(m, true, "chrome_widgetwin_0", "other") {
		t.Error("hidden main window should outrank a visible helper window")
	}
}

func TestListNoMatch(t *testing.T) {
	if wins := List(Match{Processes: []string{"goui-definitely-not-running.exe"}}); len(wins) != 0 {
		t.Fatalf("got %v", wins)
	}
}
