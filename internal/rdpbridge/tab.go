package rdpbridge

import (
	"image"

	"goui/internal/visualcode"
)

// The tab is the small window a docking helper keeps on screen. Its code says
// where the billboard is and which keys wake it, so the two ends cannot
// disagree, and the host sends nothing to a docked helper unless it has just
// seen it.

// TabState is where the helper's billboard is, as its tab says.
type TabState byte

const (
	TabShown         TabState = iota + 1 // the board is on screen
	TabLeaving                           // about to dock: the code is red
	TabDocked                            // hidden; wake it before knocking
	TabBusy                              // hidden, a task is driving windows: do not wake it
	TabDockedSession                     // hidden in a session: wake it before sending
)

func (s TabState) String() string {
	switch s {
	case TabShown:
		return "shown"
	case TabLeaving:
		return "leaving"
	case TabDocked:
		return "docked"
	case TabBusy:
		return "busy"
	case TabDockedSession:
		return "docked in a session"
	}
	return "unknown"
}

// TabStatus is what a tab's code carries.
type TabStatus struct {
	State TabState
	InUse bool     // a person is using the session: send nothing
	Keys  []uint16 // the wake keys, F13 to F24
}

// tabInUseBit marks InUse in the state byte.
const tabInUseBit = 0x80

// TabParams is the tab's code: a 16x16 grid of 6 px modules (4 px reads badly
// on a client scaled below 0.75), 120 px with its quiet zone, 12 bytes.
var TabParams = visualcode.Params{N: 16, Module: 6, Quiet: 2, Resistance: visualcode.ResistanceLow}

// tabLabelHeight is the strip a greeting tab has under its code for the word.
const tabLabelHeight = 20

// TabSize is the size of the tab window: its code, and with greet the strip
// for the greeting.
func TabSize(greet bool) (w, h int) {
	side := CodeSide(TabParams)
	if greet {
		return side, side + tabLabelHeight
	}
	return side, side
}

const (
	tabMark    = 'D'
	tabVersion = 1
)

func (s TabStatus) payload() []byte {
	state := byte(s.State)
	if s.InUse {
		state |= tabInUseBit
	}
	b := []byte{tabMark, tabVersion, state}
	for _, k := range s.Keys {
		b = append(b, byte(k))
	}
	return b
}

// image draws the tab's code.
func (s TabStatus) image() (*image.Gray, error) {
	return TabParams.Encode(visualcode.Header{Ver: 1, Total: 1}, s.payload())
}

func parseTab(p []byte) (TabStatus, bool) {
	if len(p) < 4 || len(p) > 3+maxWakeKeys || p[0] != tabMark || p[1] != tabVersion {
		return TabStatus{}, false
	}
	s := TabStatus{State: TabState(p[2] &^ tabInUseBit), InUse: p[2]&tabInUseBit != 0}
	if s.State < TabShown || s.State > TabDockedSession {
		return TabStatus{}, false
	}
	for _, k := range p[3:] {
		if !IsWakeKey(uint16(k)) {
			return TabStatus{}, false
		}
		s.Keys = append(s.Keys, uint16(k))
	}
	return s, true
}

// findTab reads a tab's code anywhere in img and returns its outline.
func findTab(img image.Image) (TabStatus, image.Rectangle, bool) {
	_, box, _, payload, err := visualcode.DecodeAny(img, TabParams)
	if err != nil {
		return TabStatus{}, image.Rectangle{}, false
	}
	s, ok := parseTab(payload)
	return s, box, ok
}

// tabClickPoint is where the host clicks a tab, given its code's outline: the
// middle of the quiet zone under it, scaled with the client, so the pointer
// does not rest on the code. Both sizes of tab have that zone.
func tabClickPoint(box image.Rectangle) image.Point {
	outline := (TabParams.N) * TabParams.Module
	below := TabParams.Quiet * TabParams.Module / 2
	return image.Pt(box.Min.X+box.Dx()/2, box.Max.Y+box.Dy()*below/outline)
}
