package visualcode

import (
	"image"
	"image/color"
	"math/rand"
	"testing"
)

// fullScreen is a 1920x1080 capture of a cluttered desktop, with a code on it
// when module is not zero.
func fullScreen(b *testing.B, module int) *image.NRGBA {
	rng := rand.New(rand.NewSource(1))
	img := image.NewRGBA(image.Rect(0, 0, 1920, 1080))
	fillRect(img, img.Bounds(), color.RGBA{225, 230, 238, 255})
	for range 12 {
		x, y := rng.Intn(1500), rng.Intn(800)
		fillRect(img, image.Rect(x, y, x+400, y+20), color.RGBA{50, 60, 90, 255})
		for ly := y + 26; ly < y+250; ly += 14 {
			textLine(img, rng, x+6, ly, 380, color.RGBA{30, 30, 30, 255})
		}
	}
	if module > 0 {
		p := Params{N: 32, Module: module, Quiet: 2}
		code, err := p.Encode(Header{Ver: gvcVersion, Total: 1}, []byte("idle"))
		if err != nil {
			b.Fatal(err)
		}
		stamp(img, code, 1200, 600, color.RGBA{0, 0, 0, 255})
	}
	return toNRGBA(img)
}

func BenchmarkFullScreenFound(b *testing.B) {
	img, p := fullScreen(b, 6), Params{N: 32, Module: 6, Quiet: 2}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := p.Decode(img); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkFullScreenNoCode(b *testing.B) {
	img, p := fullScreen(b, 0), Params{N: 32, Module: 6, Quiet: 2}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		p.Decode(img)
	}
}

func BenchmarkNear(b *testing.B) {
	img, p := fullScreen(b, 6), Params{N: 32, Module: 6, Quiet: 2}
	box, _, _, err := p.DecodeLocated(img)
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, _, err := p.DecodeNear(img, box); err != nil {
			b.Fatal(err)
		}
	}
}
