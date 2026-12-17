package rdpbridge

import (
	"context"
	"encoding/base32"
	"fmt"
	"image"
	"strings"
	"time"

	"goui/internal/visualcode"
)

// OpticalHIDTransport is the always-available carrier: host->remote over the
// keyboard, remote->host over the screen (see WINDOWS_APP_PLAN.md). It is a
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
		if img, err := h.scr.Capture(); err == nil {
			if hdr, payload, derr := h.opt.Params.Decode(img); derr == nil {
				if int(hdr.Seq) != h.lastSeq {
					h.lastSeq = int(hdr.Seq)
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

// NewHelperTransport builds the in-session end: it renders frames to the
// billboard and reads frames from the typed input sink.
func NewHelperTransport(scr ScreenWriter, lines LineReader, o OpticalOptions) Transport {
	return &helperOptical{scr: scr, lines: lines, opt: o.withDefaults()}
}

type helperOptical struct {
	scr     ScreenWriter
	lines   LineReader
	opt     OpticalOptions
	counter uint16 // GVC render counter; only the Link's serialized writer touches it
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
	hp.counter++
	img, err := hp.opt.Params.Encode(visualcode.Header{Ver: 1, Seq: hp.counter, Total: 1}, frame)
	if err != nil {
		return err
	}
	return hp.scr.Render(img)
}

func (hp *helperOptical) ReadFrame(ctx context.Context) ([]byte, error) {
	for {
		line, err := hp.lines.ReadLine(ctx)
		if err != nil {
			return nil, err
		}
		b, derr := b32.DecodeString(strings.TrimSpace(line))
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
