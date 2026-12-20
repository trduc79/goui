//go:build windows

package teams

import (
	"encoding/json"
	"os"
	"path/filepath"

	"goui/internal/appsnap"
)

// DefaultSnapshotMax caps how many UI elements a snapshot writes.
const DefaultSnapshotMax = appsnap.DefaultMax

// UIElement and UISnapshot are the shared app snapshot types.
type (
	UIElement  = appsnap.Element
	UISnapshot = appsnap.Snapshot
)

// DefaultSnapshotPath is where snapshots are written when no path is given.
func DefaultSnapshotPath() string {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		base = "."
	}
	return filepath.Join(base, "goui", "teams-snapshot.json")
}

// TakeSnapshot reads the UI Automation tree of Teams. hwnd may be zero to find
// the Teams window. It is read-only.
func TakeSnapshot(hwnd uintptr, max int) (UISnapshot, error) {
	return appsnap.Take(FindWindow, hwnd, max)
}

// SaveSnapshot writes snap as indented JSON to path, creating its folder. The
// file is readable only by the current user.
func SaveSnapshot(path string, snap UISnapshot) error {
	if path == "" {
		path = DefaultSnapshotPath()
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}
