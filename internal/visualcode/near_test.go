package visualcode

import (
	"image"
	"image/color"
	"testing"
)

func TestDecodeNearFastAndFallback(t *testing.T) {
	p := Default()
	code, err := p.Encode(Header{Ver: gvcVersion, Seq: 5, Total: 1}, []byte("idle"))
	if err != nil {
		t.Fatal(err)
	}
	W, H := 1200, 900
	screen := image.NewGray(image.Rect(0, 0, W, H))
	fill(screen, color.Gray{0xFF})
	ox, oy := 600, 300
	cb := code.Bounds()
	for y := 0; y < cb.Dy(); y++ {
		for x := 0; x < cb.Dx(); x++ {
			screen.SetGray(ox+x, oy+y, code.GrayAt(cb.Min.X+x, cb.Min.Y+y))
		}
	}
	// Right hint: found at the tracked spot.
	box, h, got, err := p.DecodeNear(screen, image.Rect(ox, oy, ox+cb.Dx(), oy+cb.Dy()))
	if err != nil || h.Seq != 5 || string(got) != "idle" {
		t.Fatalf("near hint: %v seq=%d payload=%q", err, h.Seq, got)
	}
	if want := p.N * p.Module; box.Dx() < want-2 || box.Dx() > want+2 {
		t.Fatalf("outline box %v, want about %d px", box, p.N*p.Module)
	}
	// Wrong hint: the code moved, so the full search must find it.
	if _, h, got, err := p.DecodeNear(screen, image.Rect(0, 0, 100, 100)); err != nil || h.Seq != 5 || string(got) != "idle" {
		t.Fatalf("fallback: %v seq=%d payload=%q", err, h.Seq, got)
	}
}
