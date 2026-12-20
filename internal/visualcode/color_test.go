package visualcode

import (
	"image"
	"image/color"
	"testing"
)

// A code whose dark modules are red on white must still decode: the decoder
// works from brightness, and pure red is darker than white. The billboard uses
// this to show that it has lost focus.
func TestDecodeRedDarkModules(t *testing.T) {
	p := Default()
	payload := []byte("pong")
	gray, err := p.Encode(Header{Ver: gvcVersion, Seq: 3, Total: 1}, payload)
	if err != nil {
		t.Fatal(err)
	}
	b := gray.Bounds()
	rgba := image.NewRGBA(b)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if gray.GrayAt(x, y).Y < 128 {
				rgba.Set(x, y, color.RGBA{0xFF, 0, 0, 0xFF})
			} else {
				rgba.Set(x, y, color.RGBA{0xFF, 0xFF, 0xFF, 0xFF})
			}
		}
	}
	h, got, err := p.Decode(rgba)
	if err != nil {
		t.Fatalf("decode red code: %v", err)
	}
	if h.Seq != 3 || string(got) != "pong" {
		t.Fatalf("got seq %d payload %q", h.Seq, got)
	}
}

// DarkIsRed tells a focused (black) billboard from an unfocused (red) one.
func TestDarkIsRed(t *testing.T) {
	p := Default()
	gray, err := p.Encode(Header{Ver: gvcVersion, Seq: 1, Total: 1}, []byte("pong"))
	if err != nil {
		t.Fatal(err)
	}
	paint := func(dark color.RGBA) *image.RGBA {
		b := gray.Bounds()
		img := image.NewRGBA(b)
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				if gray.GrayAt(x, y).Y < 128 {
					img.Set(x, y, dark)
				} else {
					img.Set(x, y, color.RGBA{0xFF, 0xFF, 0xFF, 0xFF})
				}
			}
		}
		return img
	}
	black, red := paint(color.RGBA{0, 0, 0, 0xFF}), paint(color.RGBA{0xFF, 0, 0, 0xFF})
	noisy := paint(color.RGBA{0x30, 0x2A, 0x2C, 0xFF}) // dark gray with a little tint
	box := black.Bounds()
	if DarkIsRed(black, box) {
		t.Error("black code reported as red")
	}
	if !DarkIsRed(red, box) {
		t.Error("red code not detected")
	}
	if DarkIsRed(noisy, box) {
		t.Error("dark gray code reported as red")
	}
	if DarkIsRed(image.NewRGBA(image.Rect(0, 0, 4, 4)), image.Rect(0, 0, 4, 4)) {
		t.Error("an empty image has no red code")
	}
}

// The busy light is a dark amber: it must decode, and it must read as yellow
// rather than red or black.
func TestDarkTintYellowDecodesAndIsDetected(t *testing.T) {
	p := Default()
	gray, err := p.Encode(Header{Ver: gvcVersion, Seq: 5, Total: 1}, []byte("busy"))
	if err != nil {
		t.Fatal(err)
	}
	b := gray.Bounds()
	paint := func(dark color.RGBA) *image.RGBA {
		img := image.NewRGBA(b)
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				if gray.GrayAt(x, y).Y < 128 {
					img.Set(x, y, dark)
				} else {
					img.Set(x, y, color.RGBA{0xFF, 0xFF, 0xFF, 0xFF})
				}
			}
		}
		return img
	}
	amber := paint(color.RGBA{190, 140, 0, 0xFF})
	if _, got, err := p.Decode(amber); err != nil || string(got) != "busy" {
		t.Fatalf("decode amber code: %q, %v", got, err)
	}
	for name, c := range map[string]struct {
		dark color.RGBA
		want Tint
	}{
		"black":  {color.RGBA{0, 0, 0, 0xFF}, TintBlack},
		"red":    {color.RGBA{0xFF, 0, 0, 0xFF}, TintRed},
		"yellow": {color.RGBA{190, 140, 0, 0xFF}, TintYellow},
		"noisy":  {color.RGBA{0x30, 0x2A, 0x2C, 0xFF}, TintBlack},
		// A little drift from screen compression must not change the verdict.
		"red-drift":    {color.RGBA{0xE0, 0x30, 0x25, 0xFF}, TintRed},
		"yellow-drift": {color.RGBA{0xB0, 0x88, 0x18, 0xFF}, TintYellow},
	} {
		if got := DarkTint(paint(c.dark), b); got != c.want {
			t.Errorf("%s: tint %v, want %v", name, got, c.want)
		}
	}
}
