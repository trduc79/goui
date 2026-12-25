package automation

import (
	"fmt"
	"sync"
	"time"

	"goui/internal/w32"
)

// PinInfo describes a window pinned in the foreground.
type PinInfo struct {
	HWND    uintptr   `json:"hwnd"`
	Title   string    `json:"title"`
	PID     uint32    `json:"pid"`
	Since   time.Time `json:"since"`
	Expires time.Time `json:"expires,omitempty"`
	TopMost bool      `json:"topmost"`
}

const DefaultPinTimeout = 5 * time.Minute

func pinDeadline(since time.Time, timeout time.Duration) time.Time {
	if timeout <= 0 {
		return time.Time{}
	}
	return since.Add(timeout)
}

type pinState struct {
	info       PinInfo
	root       uintptr
	stop       chan struct{}
	done       chan struct{}
	wasTopMost bool
}

// Pins keeps one window in the foreground (topmost, re-activated whenever
// focus is stolen by the user or another app). A different window from the
// same process (e.g. a dialog opened by the pinned app) may stay foreground.
type Pins struct {
	mu  sync.Mutex
	cur *pinState
}

func NewPins() *Pins { return &Pins{} }

// Pin pins hwnd's top-level window in the foreground for DefaultPinTimeout.
func (p *Pins) Pin(hwnd uintptr) (PinInfo, error) {
	return p.PinFor(hwnd, DefaultPinTimeout)
}

// PinFor pins hwnd's top-level window in the foreground, replacing any previous
// pin. A non-positive timeout leaves it pinned until Unpin or window destruction.
func (p *Pins) PinFor(hwnd uintptr, timeout time.Duration) (PinInfo, error) {
	if !w32.IsWindow(hwnd) {
		return PinInfo{}, fmt.Errorf("window %#x does not exist", hwnd)
	}
	root := w32.RootWindow(hwnd)
	if !w32.IsWindow(root) {
		return PinInfo{}, fmt.Errorf("window %#x has no top-level window", hwnd)
	}
	p.Unpin()

	info := PinInfo{
		HWND:    root,
		Title:   w32.WindowCaption(root),
		PID:     w32.WindowPID(root),
		Since:   time.Now(),
		TopMost: true,
	}
	info.Expires = pinDeadline(info.Since, timeout)
	st := &pinState{
		info:       info,
		root:       root,
		stop:       make(chan struct{}),
		done:       make(chan struct{}),
		wasTopMost: w32.IsTopMost(root),
	}
	p.mu.Lock()
	p.cur = st
	p.mu.Unlock()

	w32.TopMost(root, true)
	go p.watch(st)
	return info, nil
}

func (p *Pins) watch(st *pinState) {
	defer close(st.done)
	defer p.finish(st)
	if w32.IsIconic(st.root) {
		w32.ShowWindow(st.root, w32.SW_RESTORE)
	}
	w32.Activate(st.root)
	ticker := time.NewTicker(75 * time.Millisecond)
	defer ticker.Stop()
	var expiry <-chan time.Time
	if !st.info.Expires.IsZero() {
		timer := time.NewTimer(time.Until(st.info.Expires))
		defer timer.Stop()
		expiry = timer.C
	}
	for {
		select {
		case <-st.stop:
			return
		case <-expiry:
			return
		case <-ticker.C:
		}
		if !w32.IsWindow(st.root) {
			return
		}
		fg := w32.GetForegroundWindow()
		fgRoot := w32.RootWindow(fg)
		sameApp := fgRoot != 0 && (fgRoot == st.root || w32.WindowPID(fgRoot) == st.info.PID)
		if !sameApp {
			if w32.IsIconic(st.root) {
				w32.ShowWindow(st.root, w32.SW_RESTORE)
			}
			w32.Activate(st.root)
		}
		if !w32.IsTopMost(st.root) {
			w32.TopMost(st.root, true)
		}
	}
}

func (p *Pins) finish(st *pinState) {
	p.mu.Lock()
	if p.cur == st {
		p.cur = nil
	}
	p.mu.Unlock()
	if w32.IsWindow(st.root) && !st.wasTopMost {
		w32.TopMost(st.root, false)
	}
}

// Unpin stops the current pin (if any) and restores the window's topmost flag.
func (p *Pins) Unpin() error {
	p.mu.Lock()
	st := p.cur
	p.cur = nil
	p.mu.Unlock()
	if st == nil {
		return nil
	}
	close(st.stop)
	<-st.done
	return nil
}

// Current returns the active pin, if any.
func (p *Pins) Current() (PinInfo, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cur == nil {
		return PinInfo{}, false
	}
	info := p.cur.info
	if w32.IsWindow(info.HWND) {
		info.Title = w32.WindowCaption(info.HWND)
		info.TopMost = w32.IsTopMost(info.HWND)
	}
	return info, true
}
