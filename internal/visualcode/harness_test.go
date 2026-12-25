package visualcode

// The reader harness: codes drawn on a desktop-like picture, then damaged the
// way a remote session damages them. TestHarness runs a small sample; set
// GOUI_CODE_HARNESS=1 for the full sweep and its tables:
//
//	GOUI_CODE_HARNESS=1 go test -run 'TestHarness$' -v ./internal/visualcode

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"math"
	"math/rand"
	"os"
	"sort"
	"strings"
	"testing"
)

type harnessCase struct {
	p       Params
	scale   float64
	smooth  bool
	dark    bool // dark desktop
	tint    int  // 0 black, 1 red, 2 amber
	cond    string
	seed    int64
	withTab bool // also place an N=16 status tab on the desktop
}

var harnessTints = []color.RGBA{
	{0, 0, 0, 255},
	{255, 0, 0, 255},
	{190, 140, 0, 255},
}

var harnessConds = []string{"clean", "blur", "noise", "jpeg", "all", "pointer"}

func fillRect(img *image.RGBA, r image.Rectangle, c color.RGBA) {
	draw.Draw(img, r, image.NewUniform(c), image.Point{}, draw.Src)
}

// textLine draws something with the grain of a line of text: thin dark strokes.
func textLine(img *image.RGBA, rng *rand.Rand, x, y, w int, c color.RGBA) {
	for cx := x; cx < x+w-5; cx += 7 {
		if rng.Intn(6) == 0 {
			continue // a space
		}
		fillRect(img, image.Rect(cx, y, cx+1+rng.Intn(2), y+9), c)
		fillRect(img, image.Rect(cx, y+rng.Intn(8), cx+5, y+rng.Intn(8)+1), c)
	}
}

// stamp draws a code image at (x,y) with its dark modules in tint.
func stamp(img *image.RGBA, code *image.Gray, x, y int, tint color.RGBA) {
	b := code.Bounds()
	for cy := 0; cy < b.Dy(); cy++ {
		for cx := 0; cx < b.Dx(); cx++ {
			c := color.RGBA{255, 255, 255, 255}
			if code.GrayAt(cx, cy).Y < 128 {
				c = tint
			}
			img.SetRGBA(x+cx, y+cy, c)
		}
	}
}

// pointer draws an arrow the size of a mouse pointer with its tip at (x,y).
func pointer(img *image.RGBA, x, y int) {
	for dy := 0; dy < 18; dy++ {
		w := min(dy*2/3+1, 12)
		for dx := 0; dx < w; dx++ {
			c := color.RGBA{255, 255, 255, 255}
			if dx == 0 || dx >= w-1 || dy == 17 {
				c = color.RGBA{0, 0, 0, 255}
			}
			img.SetRGBA(x+dx, y+dy, c)
		}
	}
}

// desktop draws a cluttered desktop with the billboard window on it: the code
// at the top left of a white window, log text just under it and more text to its
// right, and a button bar. It returns the picture and the code's outline.
func desktop(rng *rand.Rand, c harnessCase, code, tab *image.Gray) (*image.RGBA, image.Rectangle) {
	side := code.Bounds().Dx()
	winW, winH := side+90, side+4+3*14+44
	w, h := winW+260, max(winH+90, 420)
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	bg, ink := color.RGBA{225, 230, 238, 255}, color.RGBA{30, 30, 30, 255}
	if c.dark {
		bg = color.RGBA{24, 26, 34, 255}
	}
	fillRect(img, img.Bounds(), bg)
	// Other windows, with title bars and text, and some square icons.
	for range 4 {
		x, y := rng.Intn(w-120), rng.Intn(h-90)
		ww, wh := 90+rng.Intn(180), 60+rng.Intn(140)
		body := color.RGBA{250, 250, 250, 255}
		if c.dark {
			body = color.RGBA{40, 42, 50, 255}
		}
		fillRect(img, image.Rect(x, y, x+ww, y+wh), body)
		fillRect(img, image.Rect(x, y, x+ww, y+18), color.RGBA{50, 60, 90, 255})
		tc := ink
		if c.dark {
			tc = color.RGBA{200, 200, 200, 255}
		}
		for ly := y + 24; ly < y+wh-10; ly += 14 {
			textLine(img, rng, x+6, ly, ww-12, tc)
		}
	}
	for i := range 6 {
		s := 28 + rng.Intn(24)
		x, y := w-70-rng.Intn(60), 10+i*(s+14)
		fillRect(img, image.Rect(x, y, x+s, y+s), color.RGBA{uint8(rng.Intn(90)), uint8(rng.Intn(90)), uint8(rng.Intn(90)), 255})
	}
	// The billboard window.
	wx, wy := 30+rng.Intn(20), 30+rng.Intn(20)
	win := image.Rect(wx, wy, wx+winW, wy+winH)
	fillRect(img, win, color.RGBA{255, 255, 255, 255})
	fillRect(img, image.Rect(wx, wy-22, wx+winW, wy), color.RGBA{60, 70, 100, 255})
	stamp(img, code, wx, wy, harnessTints[c.tint])
	for i := range 3 {
		textLine(img, rng, wx+4, wy+side+4+i*14, side-8, ink)
	}
	for ly := wy + 8; ly < wy+side-12; ly += 18 {
		textLine(img, rng, wx+side+6, ly, 80, ink)
	}
	bar := image.Rect(wx, win.Max.Y-44, win.Max.X, win.Max.Y)
	fillRect(img, bar, color.RGBA{240, 240, 240, 255})
	for bx := wx + 8; bx+70 < win.Max.X; bx += 80 {
		fillRect(img, image.Rect(bx, bar.Min.Y+6, bx+72, bar.Min.Y+38), color.RGBA{216, 216, 216, 255})
		textLine(img, rng, bx+10, bar.Min.Y+17, 56, ink)
	}
	if tab != nil {
		stamp(img, tab, w-tab.Bounds().Dx()-12, h-tab.Bounds().Dy()-12, harnessTints[c.tint])
	}
	q, m := c.p.Quiet*c.p.Module, c.p.Module
	box := image.Rect(wx+q, wy+q, wx+q+c.p.N*m, wy+q+c.p.N*m)
	if c.cond == "pointer" {
		pointer(img, box.Min.X+rng.Intn(box.Dx()-12), box.Min.Y+rng.Intn(box.Dy()-18))
	}
	return img, box
}

// areaWeights lists, for each of n output pixels, the source pixels it covers.
func areaWeights(src, n int, f float64) (idx [][]int, wt [][]float64) {
	idx, wt = make([][]int, n), make([][]float64, n)
	for i := range n {
		a, b := float64(i)/f, float64(i+1)/f
		sum := 0.0
		for s := int(a); s < src && float64(s) < b; s++ {
			w := math.Min(b, float64(s+1)) - math.Max(a, float64(s))
			if w <= 0 {
				continue
			}
			idx[i], wt[i] = append(idx[i], s), append(wt[i], w)
			sum += w
		}
		for j := range wt[i] {
			wt[i][j] /= sum
		}
	}
	return idx, wt
}

func resize(src *image.RGBA, f float64, smooth bool) *image.RGBA {
	if f == 1 {
		return src
	}
	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()
	dw, dh := int(float64(sw)*f), int(float64(sh)*f)
	out := image.NewRGBA(image.Rect(0, 0, dw, dh))
	if !smooth {
		for y := range dh {
			sy := min(int((float64(y)+0.5)/f), sh-1)
			for x := range dw {
				out.SetRGBA(x, y, src.RGBAAt(min(int((float64(x)+0.5)/f), sw-1), sy))
			}
		}
		return out
	}
	xi, xw := areaWeights(sw, dw, f)
	yi, yw := areaWeights(sh, dh, f)
	mid := make([]float64, dw*sh*3)
	for y := range sh {
		row := src.Pix[y*src.Stride:]
		for x := range dw {
			for j, s := range xi[x] {
				for k := range 3 {
					mid[(y*dw+x)*3+k] += float64(row[s*4+k]) * xw[x][j]
				}
			}
		}
	}
	for y := range dh {
		for x := range dw {
			var v [3]float64
			for j, s := range yi[y] {
				for k := range 3 {
					v[k] += mid[(s*dw+x)*3+k] * yw[y][j]
				}
			}
			o := y*out.Stride + x*4
			out.Pix[o], out.Pix[o+1], out.Pix[o+2], out.Pix[o+3] = uint8(v[0]+0.5), uint8(v[1]+0.5), uint8(v[2]+0.5), 255
		}
	}
	return out
}

func blurRGBA(src *image.RGBA) *image.RGBA {
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	out := image.NewRGBA(src.Bounds())
	for y := range h {
		for x := range w {
			o := y*out.Stride + x*4
			for k := range 3 {
				sum, n := 0, 0
				for yy := max(y-1, 0); yy <= min(y+1, h-1); yy++ {
					for xx := max(x-1, 0); xx <= min(x+1, w-1); xx++ {
						sum += int(src.Pix[yy*src.Stride+xx*4+k])
						n++
					}
				}
				out.Pix[o+k] = uint8(sum / n)
			}
			out.Pix[o+3] = 255
		}
	}
	return out
}

func noiseRGBA(img *image.RGBA, rng *rand.Rand, amp int) {
	for i := range img.Pix {
		if i%4 == 3 {
			continue
		}
		img.Pix[i] = uint8(max(0, min(255, int(img.Pix[i])+rng.Intn(2*amp+1)-amp)))
	}
}

// jpegRoundTrip runs img through Go's encoder, which subsamples colour 4:2:0,
// and returns it as the NRGBA that a window capture gives.
func jpegRoundTrip(t testing.TB, img image.Image, quality int) *image.NRGBA {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		t.Fatal(err)
	}
	dec, err := jpeg.Decode(&buf)
	if err != nil {
		t.Fatal(err)
	}
	return toNRGBA(dec)
}

func toNRGBA(img image.Image) *image.NRGBA {
	out := image.NewNRGBA(img.Bounds())
	draw.Draw(out, out.Bounds(), img, img.Bounds().Min, draw.Src)
	return out
}

// render returns the damaged picture of a case, the header and payload its code
// carries, and the code's outline in the picture.
func (c harnessCase) render(t testing.TB) (*image.NRGBA, Header, []byte, image.Rectangle) {
	rng := rand.New(rand.NewSource(c.seed))
	payload := make([]byte, c.p.CapacityBytes())
	rng.Read(payload)
	h := Header{Ver: gvcVersion, Seq: uint16(c.seed), Total: 1}
	code, err := c.p.Encode(h, payload)
	if err != nil {
		t.Fatal(err)
	}
	var tab *image.Gray
	if c.withTab {
		tab, err = tabParams.Encode(Header{Ver: gvcVersion, Total: 1}, []byte("tab"))
		if err != nil {
			t.Fatal(err)
		}
	}
	img, box := desktop(rng, c, code, tab)
	img = resize(img, c.scale, c.smooth)
	f := c.scale
	box = image.Rect(int(float64(box.Min.X)*f), int(float64(box.Min.Y)*f), int(math.Ceil(float64(box.Max.X)*f)), int(math.Ceil(float64(box.Max.Y)*f)))
	all := c.cond == "all"
	if c.cond == "blur" || all {
		img = blurRGBA(img)
	}
	if c.cond == "noise" || all {
		noiseRGBA(img, rng, 16)
	}
	if c.cond == "jpeg" || all {
		return jpegRoundTrip(t, img, 60), h, payload, box
	}
	return toNRGBA(img), h, payload, box
}

var tabParams = Params{N: 16, Module: 4, Quiet: 2}

type tally struct{ ok, n int }

func (t *tally) add(ok bool) {
	t.n++
	if ok {
		t.ok++
	}
}

type tallies map[string]*tally

func (m tallies) add(key string, ok bool) {
	if m[key] == nil {
		m[key] = &tally{}
	}
	m[key].add(ok)
}

func (m tallies) String() string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&b, "%-28s %5.1f%%  (%d/%d)\n", k, 100*float64(m[k].ok)/float64(m[k].n), m[k].ok, m[k].n)
	}
	return b.String()
}

func TestHarness(t *testing.T) {
	full := os.Getenv("GOUI_CODE_HARNESS") != ""
	modules, quiets := []int{6}, []int{2}
	levels := []Resistance{ResistanceLow}
	scales := []float64{0.75, 1, 1.25}
	smooths, desktops := []bool{true}, []bool{false, true}
	conds := []string{"clean", "jpeg"}
	if testing.Short() {
		scales = []float64{1}
	}
	if full {
		modules, quiets = []int{3, 4, 6, 12}, []int{1, 2, 4}
		levels = []Resistance{ResistanceLow, ResistanceMedium, ResistanceHigh}
		scales = []float64{0.5, 0.6, 0.67, 0.75, 0.8, 0.9, 1, 1.1, 1.25, 1.5}
		smooths, conds = []bool{true, false}, harnessConds
	}

	stats := tallies{}
	seed := int64(0)
	for _, m := range modules {
		for _, q := range quiets {
			for _, res := range levels {
				for _, s := range scales {
					for _, smooth := range smooths {
						for _, dark := range desktops {
							for _, cond := range conds {
								seed++
								c := harnessCase{p: Params{N: 32, Module: m, Quiet: q, Resistance: res}, scale: s,
									smooth: smooth, dark: dark, tint: int(seed % 3), cond: cond, seed: seed}
								img, h, payload, box := c.render(t)
								gh, got, err := c.p.Decode(img)
								ok := err == nil && gh == h && bytes.Equal(got, payload)
								if err == nil && !ok {
									t.Errorf("%+v: decoded wrong content", c)
								}
								if !full {
									if !ok {
										t.Errorf("%+v: %v", c, err)
									}
									continue
								}
								// How often the spot it was last seen at is enough,
								// without searching the whole picture again.
								_, _, _, _, near := decodeAt(img, box, []Params{c.p})
								if cond == "clean" || cond == "jpeg" {
									stats.add(fmt.Sprintf("F near quiet=%d module=%02d", q, m), near)
								}
								pointed := cond == "pointer"
								if !pointed {
									if res == ResistanceLow {
										stats.add(fmt.Sprintf("A module=%02d quiet=%d", m, q), ok)
										stats.add(fmt.Sprintf("B module=%02d scale=%.2f", m, s), ok)
										if m == 6 && q == 2 {
											stats.add("C 6/2 cond="+cond, ok)
											stats.add(fmt.Sprintf("C 6/2 smooth=%v", smooth), ok)
											stats.add(fmt.Sprintf("C 6/2 dark=%v", dark), ok)
											stats.add(fmt.Sprintf("C 6/2 tint=%d", c.tint), ok)
											stats.add(fmt.Sprintf("C 6/2 scale=%.2f", s), ok)
										}
									}
									stats.add("D resistance="+res.String(), ok)
								} else {
									stats.add("E pointer resistance="+res.String(), ok)
									if m == 6 && q == 2 {
										stats.add("E pointer 6/2 "+res.String(), ok)
									}
								}
							}
						}
					}
				}
			}
		}
	}
	if full {
		sweepTab(t, stats)
		t.Log("\n" + stats.String())
	}
}

// sweepTab looks for the status tab next to nothing but desktop clutter, with
// the board's grid searched for in the same pass.
func sweepTab(t *testing.T, stats tallies) {
	seed := int64(100000)
	for _, s := range []float64{0.5, 0.6, 0.67, 0.75, 0.8, 0.9, 1, 1.1, 1.25, 1.5} {
		for _, smooth := range []bool{true, false} {
			for _, dark := range []bool{false, true} {
				for _, cond := range harnessConds[:5] {
					for tint := range harnessTints {
						seed++
						img := tabScreen(t, seed, s, smooth, dark, tint, cond)
						i, _, _, payload, err := DecodeAny(img, boardParams, tabParams)
						ok := err == nil && i == 1 && string(payload) == "tab"
						stats.add(fmt.Sprintf("G tab scale=%.2f", s), ok)
						stats.add("G tab cond="+cond, ok)
					}
				}
			}
		}
	}
}

var boardParams = Params{N: 32, Module: 6, Quiet: 2}

// tabScreen is a cluttered desktop with only the status tab on it.
func tabScreen(t testing.TB, seed int64, scale float64, smooth, dark bool, tint int, cond string) *image.NRGBA {
	rng := rand.New(rand.NewSource(seed))
	tab, err := tabParams.Encode(Header{Ver: gvcVersion, Total: 1}, []byte("tab"))
	if err != nil {
		t.Fatal(err)
	}
	bg := color.RGBA{225, 230, 238, 255}
	if dark {
		bg = color.RGBA{24, 26, 34, 255}
	}
	img := image.NewRGBA(image.Rect(0, 0, 640, 480))
	fillRect(img, img.Bounds(), bg)
	for range 3 {
		x, y := rng.Intn(360), rng.Intn(200)
		fillRect(img, image.Rect(x, y, x+240, y+150), color.RGBA{250, 250, 250, 255})
		fillRect(img, image.Rect(x, y, x+240, y+18), color.RGBA{50, 60, 90, 255})
		for ly := y + 24; ly < y+140; ly += 14 {
			textLine(img, rng, x+6, ly, 228, color.RGBA{30, 30, 30, 255})
		}
	}
	stamp(img, tab, 640-tab.Bounds().Dx()-rng.Intn(20), 480-tab.Bounds().Dy()-rng.Intn(20), harnessTints[tint])
	img = resize(img, scale, smooth)
	all := cond == "all"
	if cond == "blur" || all {
		img = blurRGBA(img)
	}
	if cond == "noise" || all {
		noiseRGBA(img, rng, 16)
	}
	if cond == "jpeg" || all {
		return jpegRoundTrip(t, img, 60)
	}
	return toNRGBA(img)
}

// TestTabFound: one pass finds the small tab on a light and a dark desktop, and
// neither grid ever reads the other's code.
func TestTabFound(t *testing.T) {
	scales := []float64{0.75, 1, 1.5}
	if testing.Short() {
		scales = []float64{1}
	}
	for _, s := range scales {
		for _, dark := range []bool{false, true} {
			for tint := range harnessTints {
				img := tabScreen(t, int64(tint)+1, s, true, dark, tint, "clean")
				i, _, _, payload, err := DecodeAny(img, boardParams, tabParams)
				if err != nil || i != 1 || string(payload) != "tab" {
					t.Errorf("tab scale=%v dark=%v tint=%d: grid %d %q %v", s, dark, tint, i, payload, err)
				}
				if _, _, err := boardParams.Decode(img); err == nil {
					t.Errorf("scale=%v dark=%v: the board's grid read the tab", s, dark)
				}
				board := harnessCase{p: boardParams, scale: s, smooth: true, dark: dark, tint: tint, cond: "clean", seed: int64(tint) + 7}
				shot, _, want, _ := board.render(t)
				i, _, _, payload, err = DecodeAny(shot, boardParams, tabParams)
				if err != nil || i != 0 || !bytes.Equal(payload, want) {
					t.Errorf("board scale=%v dark=%v tint=%d: grid %d %v", s, dark, tint, i, err)
				}
				if _, _, err := tabParams.Decode(shot); err == nil {
					t.Errorf("scale=%v dark=%v: the tab's grid read the board", s, dark)
				}
				// Both on screen: each is read by its own grid.
				board.withTab = true
				shot, _, want, _ = board.render(t)
				if _, got, err := boardParams.Decode(shot); err != nil || !bytes.Equal(got, want) {
					t.Errorf("both, scale=%v: board: %v", s, err)
				}
				if _, got, err := tabParams.Decode(shot); err != nil || string(got) != "tab" {
					t.Errorf("both, scale=%v: tab: %q %v", s, got, err)
				}
			}
		}
	}
}

// TestCandidatesSkipBars: many dark bars larger than a small code must not use
// up the candidate limit.
func TestCandidatesSkipBars(t *testing.T) {
	code, err := tabParams.Encode(Header{Ver: gvcVersion, Total: 1}, []byte("tab"))
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 700, 1100))
	fillRect(img, img.Bounds(), color.RGBA{255, 255, 255, 255})
	for i := range maxCandidates + 6 {
		fillRect(img, image.Rect(10, 10+i*36, 500, 38+i*36), color.RGBA{0, 0, 0, 255})
	}
	stamp(img, code, 560, 40, color.RGBA{0, 0, 0, 255})
	if _, got, err := tabParams.Decode(img); err != nil || string(got) != "tab" {
		t.Fatalf("decode = %q, %v", got, err)
	}
}

// TestDecodeNearSmallQuiet: with a small quiet zone the last spot is still
// enough, though text starts right outside it.
func TestDecodeNearSmallQuiet(t *testing.T) {
	for _, quiet := range []int{1, 2, 4} {
		c := harnessCase{p: Params{N: 32, Module: 6, Quiet: quiet}, scale: 1, cond: "clean", seed: int64(quiet)}
		img, _, want, box := c.render(t)
		_, got, _, payload, ok := decodeAt(img, box, []Params{c.p})
		if !ok || got != box || !bytes.Equal(payload, want) {
			t.Errorf("quiet %d: ok=%v box %v, want %v", quiet, ok, got, box)
		}
	}
}
