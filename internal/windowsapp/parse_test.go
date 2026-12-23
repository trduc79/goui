//go:build windows

package windowsapp

import (
	"testing"

	"goui/internal/uia"
)

func card(name, aid string, offscreen bool) uia.Element {
	return uia.Element{Type: "group", Name: "Connect to " + name + ". Press Enter to connect.",
		ClassName: "group shrink-0", AutomationID: aid, Offscreen: offscreen}
}

func TestParseDevices(t *testing.T) {
	elems := []uia.Element{
		{Type: "button", Name: "Devices Button Selected", AutomationID: "nav-devices"},
		{Type: "text", Name: "Devices"},
		{Type: "button", Name: "Example Digital Workspace", AutomationID: "group-header-Example Digital Workspace"},
		card("Example Digital Workspace", "AVD-card-aaa", false),
		{Type: "button", Name: "Favorite Example Digital Workspace"},
		{Type: "button", Name: "Connect to Example Digital Workspace. Press Enter to connect."},
		{Type: "button", Name: "Example Workspace", AutomationID: "group-header-Example Workspace"},
		card("Example Workspace", "AVD-card-bbb", true),
		{Type: "button", Name: "Connect to Example Workspace. Press Enter to connect."},
	}
	devices := parseDevices(elems)
	if len(devices) != 2 {
		t.Fatalf("devices = %+v", devices)
	}
	d := devices[0]
	if d.Name != "Example Digital Workspace" || d.Workspace != "" ||
		d.Kind != "avd" || !d.Favorite || !d.Connectable || d.Offscreen || d.connectIndex != 5 || d.cardIndex != 3 {
		t.Fatalf("device 0 = %+v", d)
	}
	if devices[1].Name != "Example Workspace" || !devices[1].Offscreen || !devices[1].Connectable {
		t.Fatalf("device 1 = %+v", devices[1])
	}
}

func TestFindDevice(t *testing.T) {
	devices := []Device{
		{ID: "AVD-card-aaa", Name: "Example Digital Workspace", Workspace: "Example Digital Workspace"},
		{ID: "AVD-card-bbb", Name: "Example Workspace", Workspace: "Example Workspace"},
	}
	if d, err := findDevice(devices, "example workspace"); err != nil || d.ID != "AVD-card-bbb" {
		t.Fatalf("got %+v err=%v", d, err)
	}
	if d, err := findDevice(devices, "AVD-card-aaa"); err != nil || d.Name != "Example Digital Workspace" {
		t.Fatalf("got %+v err=%v", d, err)
	}
	if d, err := findDevice(devices, "Example Digital"); err != nil || d.ID != "AVD-card-aaa" {
		t.Fatalf("got %+v err=%v", d, err)
	}
	if _, err := findDevice(devices, "missing"); err == nil {
		t.Fatal("expected not found error")
	}
	if _, err := findDevice(devices, " "); err == nil {
		t.Fatal("expected name required error")
	}
}

func TestNavView(t *testing.T) {
	elems := []uia.Element{
		{Type: "button", Name: "Favorites", AutomationID: "nav-home"},
		{Type: "button", Name: "Devices Button Selected", AutomationID: "nav-devices"},
	}
	if v := navView(elems); v != "Devices" {
		t.Fatalf("view = %q", v)
	}
}

func TestFindConnectMenuItem(t *testing.T) {
	elems := []uia.Element{
		{Type: "control(50011)", Name: "Connect", ClassName: "fui-MenuItem rfoezjv"},
		{Type: "control(50011)", Name: "Favorite", ClassName: "fui-MenuItem rfoezjv"},
	}
	if i := findConnectMenuItem(elems); i != 0 {
		t.Fatalf("index = %d", i)
	}
	if i := findConnectMenuItem(nil); i != -1 {
		t.Fatalf("empty index = %d", i)
	}
}

func TestInAppPrompt(t *testing.T) {
	elems := []uia.Element{
		{Type: "text", Name: "Devices"},
		{Type: "text", Name: "Enter your credentials to connect"},
		{Type: "text", Name: "Password"},
		{Type: "button", Name: "Connect"},
		{Type: "button", Name: "Cancel"},
	}
	p := inAppPrompt(elems)
	if p == nil || p.Text == "" || len(p.Buttons) != 2 {
		t.Fatalf("prompt = %+v", p)
	}
	if p := inAppPrompt([]uia.Element{{Type: "text", Name: "Devices"}}); p != nil {
		t.Fatalf("false positive prompt = %+v", p)
	}
}
