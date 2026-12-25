package rdpbridge

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"sync"
	"testing"
	"time"

	"goui/internal/visualcode"
)

// fakeScreen models the billboard: last-value semantics (a render overwrites the
// previous one), as a real screen behaves.
type fakeScreen struct {
	mu  sync.Mutex
	img image.Image
}

func (s *fakeScreen) Render(img image.Image) error {
	s.mu.Lock()
	s.img = img
	s.mu.Unlock()
	return nil
}

func (s *fakeScreen) Capture() (image.Image, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.img == nil {
		return blankBillboard(), nil
	}
	return s.img, nil
}

// fakeKeyboard models the typed input sink: an ordered, reliable queue of lines.
type fakeKeyboard struct {
	ch chan string
}

func (k *fakeKeyboard) TypeLine(ctx context.Context, line string) error {
	select {
	case k.ch <- line:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (k *fakeKeyboard) ReadLine(ctx context.Context) (string, error) {
	select {
	case l := <-k.ch:
		return l, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// TestOpticalLinkEndToEnd drives the whole milestone 1-3 stack over the optical
// carrier: a hello/exec/result handshake, encrypted and compacted, across the
// polled last-value screen and the typed keyboard, with the Link's retransmit
// absorbing overwritten renders.
func TestOpticalLinkEndToEnd(t *testing.T) {
	screen := &fakeScreen{}
	kb := &fakeKeyboard{ch: make(chan string, 256)}
	opt := OpticalOptions{Poll: time.Millisecond}

	hostT := NewHostTransport(kb, screen, opt)     // host types, reads the screen
	helperT := NewHelperTransport(screen, kb, opt) // helper renders, reads typing

	hostKey, _ := NewAESGCM(testKey(), 0, 1, 12)
	helperKey, _ := NewAESGCM(testKey(), 1, 0, 12)
	hostLink := NewLink(hostT, LinkOptions{Retransmit: 15 * time.Millisecond, Sealer: hostKey})
	helperLink := NewLink(helperT, LinkOptions{Retransmit: 15 * time.Millisecond, Sealer: helperKey})
	defer hostLink.Close()
	defer helperLink.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Each exchange runs the sender in a goroutine (stop-and-wait blocks until
	// acked) and waits for both the receive and the ack before moving on.
	sendAsync := func(l *Link, payload []byte) <-chan error {
		errc := make(chan error, 1)
		go func() { errc <- l.Send(ctx, payload) }()
		return errc
	}

	// 1. helper -> host: hello (over the screen).
	hello := Hello{Host: "RDP-01", User: "edwin", Caps: 0b11, Ver: 1}
	helloErr := sendAsync(helperLink, Pack(hello.Encode()))
	if gotHello := recvHello(t, ctx, hostLink); gotHello != hello {
		t.Fatalf("hello: %+v want %+v", gotHello, hello)
	}
	if err := <-helloErr; err != nil {
		t.Fatalf("hello send: %v", err)
	}

	// 2. host -> helper: exec (over the keyboard).
	exec := Exec{ID: 1, Op: ExecReadFile, Arg: `C:\logs\deploy.log`}
	execErr := sendAsync(hostLink, Pack(exec.Encode()))
	if gotExec := recvExec(t, ctx, helperLink); gotExec != exec {
		t.Fatalf("exec: %+v want %+v", gotExec, exec)
	}
	if err := <-execErr; err != nil {
		t.Fatalf("exec send: %v", err)
	}

	// 3. helper -> host: result (over the screen).
	res := Result{ID: 1, OK: true, Data: []byte("line1\nline2\n")}
	resErr := sendAsync(helperLink, Pack(res.Encode()))
	gotRes := recvResult(t, ctx, hostLink)
	if gotRes.ID != res.ID || gotRes.OK != res.OK || !bytes.Equal(gotRes.Data, res.Data) {
		t.Fatalf("result: %+v want %+v", gotRes, res)
	}
	if err := <-resErr; err != nil {
		t.Fatalf("result send: %v", err)
	}
}

// TestOpticalFrameTooBig confirms the helper refuses a frame larger than one GVC
// code can carry (until chunking lands).
func TestOpticalFrameTooBig(t *testing.T) {
	screen := &fakeScreen{}
	kb := &fakeKeyboard{ch: make(chan string, 4)}
	helperT := NewHelperTransport(screen, kb, OpticalOptions{})
	big := make([]byte, 200) // > 100-byte default GVC capacity
	if err := helperT.WriteFrame(context.Background(), big); err == nil {
		t.Fatal("expected an over-capacity error")
	}
}

func recvHello(t *testing.T, ctx context.Context, l *Link) Hello {
	t.Helper()
	raw, err := l.Receive(ctx)
	if err != nil {
		t.Fatalf("receive hello: %v", err)
	}
	msg, err := Unpack(raw)
	if err != nil {
		t.Fatalf("unpack hello: %v", err)
	}
	h, err := DecodeHello(msg)
	if err != nil {
		t.Fatalf("decode hello: %v", err)
	}
	return h
}

func recvExec(t *testing.T, ctx context.Context, l *Link) Exec {
	t.Helper()
	raw, err := l.Receive(ctx)
	if err != nil {
		t.Fatalf("receive exec: %v", err)
	}
	msg, err := Unpack(raw)
	if err != nil {
		t.Fatalf("unpack exec: %v", err)
	}
	e, err := DecodeExec(msg)
	if err != nil {
		t.Fatalf("decode exec: %v", err)
	}
	return e
}

func recvResult(t *testing.T, ctx context.Context, l *Link) Result {
	t.Helper()
	raw, err := l.Receive(ctx)
	if err != nil {
		t.Fatalf("receive result: %v", err)
	}
	msg, err := Unpack(raw)
	if err != nil {
		t.Fatalf("unpack result: %v", err)
	}
	r, err := DecodeResult(msg)
	if err != nil {
		t.Fatalf("decode result: %v", err)
	}
	return r
}

// TestHostReadsAnyResistance: the host reads a helper that draws its code with
// another error-correction level, and tries the one that worked first.
func TestHostReadsAnyResistance(t *testing.T) {
	var m resistanceMemory
	host := visualcode.Default()
	for _, res := range []visualcode.Resistance{visualcode.ResistanceHigh, visualcode.ResistanceLow, visualcode.ResistanceMedium} {
		helper := host
		helper.Resistance = res
		img, err := helper.Encode(visualcode.Header{Ver: 1, Seq: 1, Total: 1}, []byte("idle"))
		if err != nil {
			t.Fatal(err)
		}
		// Damage a byte, so only the right level can correct it.
		if res != visualcode.ResistanceLow {
			x0 := (helper.Quiet + 1) * helper.Module
			for y := x0; y < x0+helper.Module; y++ {
				for x := x0 + 9*helper.Module; x < x0+10*helper.Module; x++ {
					img.SetGray(x, y, color.Gray{Y: 255 - img.GrayAt(x, y).Y})
				}
			}
		}
		grids := m.grids(host)
		i, _, _, payload, err := visualcode.DecodeAny(img, grids...)
		if err != nil || string(payload) != "idle" {
			t.Fatalf("%v: decode = %q, %v", res, payload, err)
		}
		m.worked(host, i)
		if got := m.grids(host)[0]; got != grids[i] {
			t.Fatalf("%v: %v read the code but %v is tried first", res, grids[i].Resistance, got.Resistance)
		}
	}
}
