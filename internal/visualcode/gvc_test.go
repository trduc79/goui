package visualcode

import (
	"bytes"
	"image"
	"image/color"
	"math/rand"
	"testing"
)

func TestCapacity(t *testing.T) {
	p := Default()
	// 32x32: interior 30x30 = 900 bits = 112 bytes, minus 12 overhead = 100.
	if got := p.CapacityBytes(); got != 100 {
		t.Fatalf("CapacityBytes = %d, want 100", got)
	}
}

func TestEncodeDecodeRoundTrip(t *testing.T) {
	p := Default()
	h := Header{Ver: gvcVersion, Seq: 1234, Chunk: 2, Total: 5}
	payload := []byte("exec read_file C:\\logs\\deploy.log -> 100 bytes ok")

	img, err := p.Encode(h, payload)
	if err != nil {
		t.Fatal(err)
	}
	gotH, gotP, err := p.Decode(img)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if gotH != h {
		t.Fatalf("header: %+v want %+v", gotH, h)
	}
	if !bytes.Equal(gotP, payload) {
		t.Fatalf("payload: %q want %q", gotP, payload)
	}
}

func TestEmptyAndFullPayload(t *testing.T) {
	p := Default()
	for _, n := range []int{0, 1, p.CapacityBytes()} {
		payload := bytes.Repeat([]byte{0x5A}, n)
		img, err := p.Encode(Header{Ver: gvcVersion, Seq: uint16(n)}, payload)
		if err != nil {
			t.Fatalf("encode n=%d: %v", n, err)
		}
		_, got, err := p.Decode(img)
		if err != nil {
			t.Fatalf("decode n=%d: %v", n, err)
		}
		if !bytes.Equal(got, payload) {
			t.Fatalf("n=%d mismatch", n)
		}
	}
	if _, err := p.Encode(Header{}, make([]byte, p.CapacityBytes()+1)); err != ErrPayloadTooBig {
		t.Fatalf("over-capacity: got %v", err)
	}
}

// TestDistortions is the point of GVC-1: survive what a capture over RDP does to
// the rendered frame - fractional DPI scaling, H.264-style blur, and noise.
func TestDistortions(t *testing.T) {
	p := Default()
	h := Header{Ver: gvcVersion, Seq: 42, Chunk: 1, Total: 1}
	payload := []byte("status: deploy ok; rate=0.998; node=rdp-01")
	base, err := p.Encode(h, payload)
	if err != nil {
		t.Fatal(err)
	}

	check := func(name string, img image.Image) {
		t.Helper()
		gh, gp, err := p.Decode(img)
		if err != nil {
			t.Fatalf("%s: decode: %v", name, err)
		}
		if gh != h || !bytes.Equal(gp, payload) {
			t.Fatalf("%s: content mismatch", name)
		}
	}

	check("scale-1.5x", scale(base, 1.5))
	check("scale-0.8x", scale(base, 0.8))
	check("scale-1.25x", scale(base, 1.25))
	check("blur", boxBlur(base))
	check("blur+scale", boxBlur(scale(base, 1.25)))
	check("noise", addNoise(base, 28, 1))
	check("noise+blur", boxBlur(addNoise(base, 24, 2)))
}

func TestDecodeErrors(t *testing.T) {
	p := Default()

	// Blank white image: nothing to find.
	blank := image.NewGray(image.Rect(0, 0, 100, 100))
	fill(blank, color.Gray{Y: 0xFF})
	if _, _, err := p.Decode(blank); err != ErrNotFound {
		t.Fatalf("blank: got %v", err)
	}

	// Corrupting a data-region module must be caught. Module (1,1) is the top
	// bit of the magic, so flipping it is a deterministic magic failure
	// regardless of payload length. (Flipping a module out in the unused
	// padding region is correctly a no-op: CRC covers only header+payload.)
	img, _ := p.Encode(Header{Ver: gvcVersion, Seq: 7}, []byte("hello world"))
	flipModule(img, p, 1, 1)
	if _, _, err := p.Decode(img); err != ErrBadMagic {
		t.Fatalf("expected ErrBadMagic after corrupting the magic module, got %v", err)
	}

	// Corrupting a payload module trips the CRC.
	img2, _ := p.Encode(Header{Ver: gvcVersion, Seq: 7}, []byte("hello world"))
	flipModule(img2, p, 2, 2) // interior index 31: within header+payload
	if _, _, err := p.Decode(img2); err != ErrBadCRC {
		t.Fatalf("expected ErrBadCRC after corrupting a payload module, got %v", err)
	}
}

// --- in-test image transforms (no external deps) ---

func lumaGray(img image.Image, x, y int) uint8 {
	r, g, b, _ := img.At(x, y).RGBA()
	return uint8((r>>8 + g>>8 + b>>8) / 3)
}

func toGray(img image.Image) *image.Gray {
	b := img.Bounds()
	out := image.NewGray(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			out.SetGray(x, y, color.Gray{Y: lumaGray(img, b.Min.X+x, b.Min.Y+y)})
		}
	}
	return out
}

// scale resamples by factor f with nearest-neighbour (the harshest common case:
// no smoothing to hide aliasing).
func scale(src image.Image, f float64) *image.Gray {
	s := toGray(src)
	sw, sh := s.Bounds().Dx(), s.Bounds().Dy()
	dw, dh := int(float64(sw)*f), int(float64(sh)*f)
	out := image.NewGray(image.Rect(0, 0, dw, dh))
	for y := 0; y < dh; y++ {
		sy := int(float64(y) / f)
		for x := 0; x < dw; x++ {
			sx := int(float64(x) / f)
			out.SetGray(x, y, s.GrayAt(sx, sy))
		}
	}
	return out
}

// boxBlur applies one 3x3 average pass, approximating codec smear.
func boxBlur(src image.Image) *image.Gray {
	s := toGray(src)
	w, h := s.Bounds().Dx(), s.Bounds().Dy()
	out := image.NewGray(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			sum, n := 0, 0
			for dy := -1; dy <= 1; dy++ {
				for dx := -1; dx <= 1; dx++ {
					nx, ny := x+dx, y+dy
					if nx >= 0 && nx < w && ny >= 0 && ny < h {
						sum += int(s.GrayAt(nx, ny).Y)
						n++
					}
				}
			}
			out.SetGray(x, y, color.Gray{Y: uint8(sum / n)})
		}
	}
	return out
}

// addNoise adds uniform +/-amp noise with a fixed seed.
func addNoise(src image.Image, amp int, seed int64) *image.Gray {
	s := toGray(src)
	w, h := s.Bounds().Dx(), s.Bounds().Dy()
	out := image.NewGray(image.Rect(0, 0, w, h))
	rng := rand.New(rand.NewSource(seed))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v := int(s.GrayAt(x, y).Y) + rng.Intn(2*amp+1) - amp
			if v < 0 {
				v = 0
			}
			if v > 255 {
				v = 255
			}
			out.SetGray(x, y, color.Gray{Y: uint8(v)})
		}
	}
	return out
}

func flipModule(img *image.Gray, p Params, r, c int) {
	x0 := (p.Quiet + c) * p.Module
	y0 := (p.Quiet + r) * p.Module
	for y := y0; y < y0+p.Module; y++ {
		for x := x0; x < x0+p.Module; x++ {
			img.SetGray(x, y, color.Gray{Y: 0xFF - img.GrayAt(x, y).Y})
		}
	}
}

func TestParseResistance(t *testing.T) {
	for in, want := range map[string]Resistance{"": ResistanceLow, "low": ResistanceLow, "MEDIUM": ResistanceMedium, "3": ResistanceHigh, "high": ResistanceHigh} {
		got, err := ParseResistance(in)
		if err != nil || got != want {
			t.Errorf("ParseResistance(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	if _, err := ParseResistance("extreme"); err == nil {
		t.Error("ParseResistance(extreme) accepted")
	}
}

func TestResistanceCapacity(t *testing.T) {
	low, med, high := Default(), Default(), Default()
	med.Resistance = ResistanceMedium
	high.Resistance = ResistanceHigh
	if !(low.CapacityBytes() > med.CapacityBytes() && med.CapacityBytes() > high.CapacityBytes()) {
		t.Fatalf("capacities low=%d medium=%d high=%d", low.CapacityBytes(), med.CapacityBytes(), high.CapacityBytes())
	}
}

// occlude blacks out a small block in the top-left of the code's interior,
// like a mouse cursor over the board.
func occlude(img *image.Gray, p Params) {
	x0 := (p.Quiet + 1) * p.Module
	y0 := (p.Quiet + 1) * p.Module
	w := 5 * p.Module
	for y := y0; y < y0+w; y++ {
		for x := x0; x < x0+w; x++ {
			img.SetGray(x, y, color.Gray{Y: 0x00})
		}
	}
}

func TestResistanceSurvivesOcclusion(t *testing.T) {
	payload := []byte("hello resistance")
	h := Header{Ver: 1, Seq: 3, Chunk: 1, Total: 2}
	for _, res := range []Resistance{ResistanceLow, ResistanceMedium, ResistanceHigh} {
		p := Default()
		p.Resistance = res
		img, err := p.Encode(h, payload)
		if err != nil {
			t.Fatalf("%v: %v", res, err)
		}
		occlude(img, p)
		gotH, got, err := p.Decode(img)
		if res == ResistanceLow {
			if err == nil {
				t.Logf("low with the occlusion decoded by luck")
			}
			continue // no correction: may or may not decode
		}
		if err != nil || string(got) != string(payload) || gotH.Seq != h.Seq {
			t.Errorf("%v: decode = %q %+v, %v", res, got, gotH, err)
		}
	}
}

// invertModule flips one data module completely (dark to white or back), so the
// sampled value is certainly wrong.
func invertModule(img *image.Gray, p Params, r, c int) {
	x0 := (p.Quiet + c) * p.Module
	y0 := (p.Quiet + r) * p.Module
	newY := uint8(0)
	if img.GrayAt(x0+p.Module/2, y0+p.Module/2).Y < 128 {
		newY = 255
	}
	for y := y0; y < y0+p.Module; y++ {
		for x := x0; x < x0+p.Module; x++ {
			img.SetGray(x, y, color.Gray{Y: newY})
		}
	}
}

// TestResistanceCorrectsByteErrors flips one module in each of several distinct
// bytes, which is exactly what Reed-Solomon correction is for.
func TestResistanceCorrectsByteErrors(t *testing.T) {
	payload := []byte("correct me")
	h := Header{Ver: 1, Seq: 7}
	for _, tt := range []struct {
		res    Resistance
		nerr   int
		wantOK bool
	}{
		{ResistanceMedium, 8, true},   // parity 16: corrects 8
		{ResistanceHigh, 16, true},    // parity 32: corrects 16
		{ResistanceMedium, 12, false}, // beyond the correction limit
	} {
		p := Default()
		p.Resistance = tt.res
		img, err := p.Encode(h, payload)
		if err != nil {
			t.Fatalf("%v: %v", tt.res, err)
		}
		// Module k*8 belongs to byte k, so flipping it damages one byte each.
		for k := 0; k < tt.nerr; k++ {
			r := 1 + (k*8)/(p.N-2)
			col := 1 + (k*8)%(p.N-2)
			invertModule(img, p, r, col)
		}
		gotH, got, err := p.Decode(img)
		if tt.wantOK {
			if err != nil || string(got) != string(payload) || gotH.Seq != h.Seq {
				t.Errorf("%v with %d bad bytes: decode = %q %+v, %v", tt.res, tt.nerr, got, gotH, err)
			}
		} else if err == nil && string(got) == string(payload) {
			t.Errorf("%v decoded %d bad bytes, which is beyond its parity", tt.res, tt.nerr)
		}
	}
}
