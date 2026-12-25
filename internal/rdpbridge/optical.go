package rdpbridge

import (
	"context"
	"encoding/base32"
	"fmt"
	"image"
	"sync/atomic"
	"time"

	"goui/internal/visualcode"
)

// OpticalHIDTransport is the always-available carrier: host->remote over the
// keyboard, remote->host over the screen (see docs/WINDOWS_APP_PLAN.md). It is a
// mirror pair sharing two one-way media:
//
//   - Keyboard (host types, helper reads): reliable and ordered, like a queue of
//     lines landing in the helper's focused input sink. A Link frame is sent as
//     one Base32 line (A-Z,2-7: no shift/dead-key/layout hazards).
//   - Screen (helper renders, host captures): last-value and polled. A Link
//     frame is a GVC-1 code on the helper's billboard; the host screenshots,
//     decodes, and dedupes on the GVC render counter. A render overwritten
//     before the host polls is simply a lost frame, which the Link retransmits.
//
// Each side implements Transport from four narrow primitives, so the stack is
// testable with in-memory fakes; the real Windows bindings (w32.SendText /
// PostChars and w32.CaptureWindow, plus the helper's billboard window) implement
// these same interfaces.

// LineWriter types one newline-terminated line into the remote input sink (host).
type LineWriter interface {
	TypeLine(ctx context.Context, line string) error
}

// LineReader returns the next complete line from the input sink (helper).
type LineReader interface {
	ReadLine(ctx context.Context) (string, error)
}

// ScreenWriter replaces the billboard with an image (helper).
type ScreenWriter interface {
	Render(img image.Image) error
}

// ScreenReader captures the current billboard pixels (host).
type ScreenReader interface {
	Capture() (image.Image, error)
}

// OpticalOptions tunes the optical carrier.
type OpticalOptions struct {
	Params visualcode.Params // GVC grid; zero means visualcode.Default()
	Poll   time.Duration     // host screen poll interval; zero means 5ms
	// Dwell is the least time the helper keeps one code on screen before drawing
	// the next, so the host's screen capture can read every frame of a burst. Zero
	// draws as fast as frames arrive.
	Dwell time.Duration
	// OnFound, when set, is told the box of each code the host reads, in capture
	// coordinates. The host uses it to click the code.
	OnFound func(box image.Rectangle)
	// OnTint, when set, is told on each code the host reads the colour of its dark
	// modules: black (the billboard is focused and idle), red (it lacks keyboard
	// focus) or yellow (the helper is running a task). It is called before
	// OnFound for the same capture.
	OnTint func(t visualcode.Tint)
}

func (o OpticalOptions) withDefaults() OpticalOptions {
	if o.Params.N == 0 {
		o.Params = visualcode.Default()
	}
	if o.Poll <= 0 {
		o.Poll = 5 * time.Millisecond
	}
	return o
}

// b32 is the padding-free Base32 alphabet (A-Z,2-7) used for typed frames.
var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// NewHostTransport builds the host end: it types frames and reads frames off the
// screen.
func NewHostTransport(kb LineWriter, scr ScreenReader, o OpticalOptions) Transport {
	return &hostOptical{kb: kb, scr: scr, opt: o.withDefaults(), lastSeq: -1}
}

type hostOptical struct {
	kb      LineWriter
	scr     ScreenReader
	opt     OpticalOptions
	lastSeq int // GVC render counter last returned; -1 = none yet
	levels  resistanceMemory
}

func (h *hostOptical) Name() string { return "optical-host" }

func (h *hostOptical) Probe(ctx context.Context) (bool, time.Duration, error) {
	return true, h.opt.Poll, nil
}

func (h *hostOptical) WriteFrame(ctx context.Context, frame []byte) error {
	return h.kb.TypeLine(ctx, b32.EncodeToString(frame))
}

func (h *hostOptical) ReadFrame(ctx context.Context) ([]byte, error) {
	for {
		t0 := time.Now()
		if img, err := h.scr.Capture(); err == nil {
			i, box, hdr, payload, derr := visualcode.DecodeAny(img, h.levels.grids(h.opt.Params)...)
			h.levels.worked(h.opt.Params, i)
			Stats.Since("capture.read", t0)
			if derr == nil {
				if h.opt.OnTint != nil {
					h.opt.OnTint(visualcode.DarkTint(img, box))
				}
				if h.opt.OnFound != nil {
					h.opt.OnFound(box)
				}
				if int(hdr.Seq) != h.lastSeq {
					h.lastSeq = int(hdr.Seq)
					Stats.Inc("capture.frames", 1)
					return payload, nil
				}
			}
		}
		select {
		case <-time.After(h.opt.Poll):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// resistanceMemory lets the host read a code whatever error-correction level
// the helper draws it with: it tries all three, the one that last worked first.
// The zero value starts with the configured level.
type resistanceMemory struct {
	last atomic.Int32 // the level that last worked, plus 1; 0 is none yet
}

// grids returns p at each resistance, in the order to try them.
func (m *resistanceMemory) grids(p visualcode.Params) []visualcode.Params {
	first := p.Resistance
	if v := m.last.Load(); v != 0 {
		first = visualcode.Resistance(v - 1)
	}
	p.Resistance = first
	grids := []visualcode.Params{p}
	for _, r := range []visualcode.Resistance{visualcode.ResistanceLow, visualcode.ResistanceMedium, visualcode.ResistanceHigh} {
		if r != first {
			p.Resistance = r
			grids = append(grids, p)
		}
	}
	return grids
}

// worked records that grid i of grids(p) read a code; i < 0 records nothing.
func (m *resistanceMemory) worked(p visualcode.Params, i int) {
	if i >= 0 {
		m.last.Store(int32(m.grids(p)[i].Resistance) + 1)
	}
}

// NewHelperTransport builds the in-session end: it renders frames to the
// billboard and reads frames from the typed input sink.
func NewHelperTransport(scr ScreenWriter, lines LineReader, o OpticalOptions) Transport {
	return &helperOptical{scr: scr, lines: lines, opt: o.withDefaults()}
}

type helperOptical struct {
	scr        ScreenWriter
	lines      LineReader
	opt        OpticalOptions
	counter    uint16 // GVC render counter; only the Link's serialized writer touches it
	lastRender time.Time
}

func (hp *helperOptical) Name() string { return "optical-helper" }

func (hp *helperOptical) Probe(ctx context.Context) (bool, time.Duration, error) {
	return true, hp.opt.Poll, nil
}

func (hp *helperOptical) WriteFrame(ctx context.Context, frame []byte) error {
	if len(frame) > hp.opt.Params.CapacityBytes() {
		return fmt.Errorf("rdpbridge: frame %d bytes exceeds GVC capacity %d (chunking is milestone 3+)",
			len(frame), hp.opt.Params.CapacityBytes())
	}
	if d := hp.opt.Dwell; d > 0 {
		if wait := time.Until(hp.lastRender.Add(d)); wait > 0 {
			Stats.Add("helper.dwell", wait)
			select {
			case <-time.After(wait):
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	hp.counter++
	img, err := hp.opt.Params.Encode(visualcode.Header{Ver: 1, Seq: hp.counter, Total: 1}, frame)
	if err != nil {
		return err
	}
	rt := time.Now()
	err = hp.scr.Render(img)
	Stats.Since("helper.render", rt)
	hp.lastRender = time.Now()
	return err
}

func (hp *helperOptical) ReadFrame(ctx context.Context) ([]byte, error) {
	for {
		line, err := hp.lines.ReadLine(ctx)
		if err != nil {
			return nil, err
		}
		if k, ok := parseKnock(line); ok {
			return nil, k
		}
		Stats.Inc("helper.lines", 1)
		b, derr := decodeB32(line)
		if derr != nil {
			continue // a garbled line: skip and resync on the next one
		}
		return b, nil
	}
}

// blankBillboard is what a ScreenReader should return before anything is
// rendered: low-contrast, so visualcode.Decode reports ErrNotFound.
func blankBillboard() *image.Gray {
	img := image.NewGray(image.Rect(0, 0, 8, 8))
	for i := range img.Pix {
		img.Pix[i] = 0xFF
	}
	return img
}

// CodeParams returns the GVC grid used for the optical link: the default 32x32
// grid with the given module size and quiet zone, in pixels and modules. Both
// ends must use the same values. The grid size itself is fixed, because the
// payload capacity and the protocol depend on it.
func CodeParams(module, quiet int, resistance visualcode.Resistance) (visualcode.Params, error) {
	p := visualcode.Default()
	p.Module = module
	p.Quiet = quiet
	p.Resistance = resistance
	if module < 3 {
		return p, fmt.Errorf("rdpbridge: code module must be at least 3 px, got %d", module)
	}
	if quiet < 1 {
		return p, fmt.Errorf("rdpbridge: code quiet zone must be at least 1 module, got %d", quiet)
	}
	return p, nil
}

// CodeSide returns the width and height in pixels of a code drawn with p.
func CodeSide(p visualcode.Params) int {
	return (p.N + 2*p.Quiet) * p.Module
}
