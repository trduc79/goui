package visualcode

import (
	"image"
	"image/color"
	"testing"
)

// A code on a busy screen: a large dark window and dark text nearby, not
// touching the code. The old whole-image box failed on exactly this.
func TestDecodeAmidDarkClutter(t *testing.T) {
	p := Default()
	payload := []byte("pong")
	code, err := p.Encode(Header{Ver: gvcVersion, Seq: 7, Total: 1}, payload)
	if err != nil {
		t.Fatal(err)
	}
	cw, ch := code.Bounds().Dx(), code.Bounds().Dy()
	W, H := 1200, 900
	screen := image.NewGray(image.Rect(0, 0, W, H))
	fill(screen, color.Gray{0xFF})
	// Dark window at top-left, dark text lines, all clear of the code.
	for y := 40; y < 400; y++ {
		for x := 40; x < 700; x++ {
			screen.SetGray(x, y, color.Gray{0x10})
		}
	}
	for y := 420; y < 440; y++ {
		for x := 40; x < 500; x += 3 {
			screen.SetGray(x, y, color.Gray{0x20})
		}
	}
	// Code bottom-right, with its quiet zone white around it.
	ox, oy := W-cw-60, H-ch-60
	for y := 0; y < ch; y++ {
		for x := 0; x < cw; x++ {
			screen.SetGray(ox+x, oy+y, code.GrayAt(code.Bounds().Min.X+x, code.Bounds().Min.Y+y))
		}
	}
	h, got, err := p.Decode(screen)
	if err != nil {
		t.Fatalf("decode on busy screen: %v", err)
	}
	if h.Seq != 7 || string(got) != "pong" {
		t.Fatalf("got seq %d payload %q", h.Seq, got)
	}
}
