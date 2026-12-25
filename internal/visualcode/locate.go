package visualcode

import (
	"image"
	"sort"
)

// A code is found by its dark border: every connected region of dark pixels is
// a candidate, and each is tried in turn. Taking one box around all dark pixels
// instead would fail on a real screen, where any dark window or text stretches
// that box over the code.
const (
	maxCandidates    = 24 // largest regions tried per image
	minCandidateSide = 24 // pixels; smaller regions cannot be a code
	locateStride     = 2  // grid step for region search; fine enough for a scaled-down small code
)

// codeCandidates returns the bounding boxes of the largest connected dark
// regions of img (4-connected, dark means luma below thr), largest first. The
// search runs on a grid sampled every locateStride pixels, so it stays cheap on
// full-screen captures; boxes are returned in image coordinates.
func codeCandidates(img image.Image, thr int) []image.Rectangle {
	b := img.Bounds()
	if b.Dx() <= 0 || b.Dy() <= 0 {
		return nil
	}
	s := locateStride
	w := (b.Dx() + s - 1) / s
	h := (b.Dy() + s - 1) / s
	dark := make([]bool, w*h)
	for gy := 0; gy < h; gy++ {
		for gx := 0; gx < w; gx++ {
			dark[gy*w+gx] = lumaAt(img, b.Min.X+gx*s, b.Min.Y+gy*s) < thr
		}
	}
	seen := make([]bool, w*h)
	var boxes []image.Rectangle
	var stack []int
	for start := range dark {
		if !dark[start] || seen[start] {
			continue
		}
		seen[start] = true
		stack = append(stack[:0], start)
		minX, minY, maxX, maxY := w, h, -1, -1
		for len(stack) > 0 {
			i := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			x, y := i%w, i/w
			if x < minX {
				minX = x
			}
			if x > maxX {
				maxX = x
			}
			if y < minY {
				minY = y
			}
			if y > maxY {
				maxY = y
			}
			if x > 0 && dark[i-1] && !seen[i-1] {
				seen[i-1] = true
				stack = append(stack, i-1)
			}
			if x < w-1 && dark[i+1] && !seen[i+1] {
				seen[i+1] = true
				stack = append(stack, i+1)
			}
			if y > 0 && dark[i-w] && !seen[i-w] {
				seen[i-w] = true
				stack = append(stack, i-w)
			}
			if y < h-1 && dark[i+w] && !seen[i+w] {
				seen[i+w] = true
				stack = append(stack, i+w)
			}
		}
		box := image.Rect(
			b.Min.X+minX*s, b.Min.Y+minY*s,
			min(b.Min.X+(maxX+1)*s, b.Max.X), min(b.Min.Y+(maxY+1)*s, b.Max.Y),
		)
		box = tightBox(img, box, thr)
		// A code is square. Dropping the rest here keeps bars, lines of text
		// and window edges from using up the candidate limit.
		if box.Dx() >= minCandidateSide && box.Dy() >= minCandidateSide && squarish(box) {
			boxes = append(boxes, box)
		}
	}
	sort.Slice(boxes, func(i, j int) bool {
		return boxes[i].Dx()*boxes[i].Dy() > boxes[j].Dx()*boxes[j].Dy()
	})
	if len(boxes) > maxCandidates {
		boxes = boxes[:maxCandidates]
	}
	return boxes
}

// squarish reports whether box's sides differ by at most a fifth.
func squarish(box image.Rectangle) bool {
	w, h := box.Dx(), box.Dy()
	return 5*max(w-h, h-w) <= max(w, h)
}

// tightBox shrinks a coarse box to the exact extent of its dark pixels at full
// resolution. The grid search is only accurate to locateStride pixels, which is
// too coarse for small modules.
func tightBox(img image.Image, box image.Rectangle, thr int) image.Rectangle {
	pad := locateStride
	b := img.Bounds()
	r := image.Rect(box.Min.X-pad, box.Min.Y-pad, box.Max.X+pad, box.Max.Y+pad).Intersect(b)
	minX, minY, maxX, maxY := r.Max.X, r.Max.Y, r.Min.X-1, r.Min.Y-1
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			if lumaAt(img, x, y) < thr {
				if x < minX {
					minX = x
				}
				if x > maxX {
					maxX = x
				}
				if y < minY {
					minY = y
				}
				if y > maxY {
					maxY = y
				}
			}
		}
	}
	if maxX < minX || maxY < minY {
		return box
	}
	return image.Rect(minX, minY, maxX+1, maxY+1)
}

// DecodeNear reads a code expected near hint, the box it was found in last
// time. It tries that spot first, which is fast enough to run on every frame,
// and falls back to a full search when the code has moved. The returned box is
// where the code was actually read.
func (p Params) DecodeNear(img image.Image, hint image.Rectangle) (image.Rectangle, Header, []byte, error) {
	_, box, h, payload, err := DecodeNearAny(img, hint, p)
	return box, h, payload, err
}

// DecodeNearAny is DecodeNear over several grids, as DecodeAny.
func DecodeNearAny(img image.Image, hint image.Rectangle, grids ...Params) (int, image.Rectangle, Header, []byte, error) {
	if i, box, h, payload, ok := decodeAt(img, hint, grids); ok {
		return i, box, h, payload, nil
	}
	return DecodeAny(img, grids...)
}

// decodeAt reads a code at the spot hint only.
func decodeAt(img image.Image, hint image.Rectangle, grids []Params) (int, image.Rectangle, Header, []byte, bool) {
	// The margin must stay inside the quiet zone, or the text around the board
	// is taken for part of the code: under one module of the smallest grid.
	n := 0
	for _, p := range grids {
		if !p.valid() {
			return -1, image.Rectangle{}, Header{}, nil, false
		}
		n = max(n, p.N)
	}
	if !hint.Empty() && n > 0 {
		around := hint.Inset(-max(2, hint.Dx()*3/(4*n)))
		if lo, hi, ok := lumaRangeIn(img, around); ok {
			for _, thr := range []int{(lo + hi) / 2, lo + (hi-lo)/4, lo + 3*(hi-lo)/4} {
				box := darkExtentIn(img, around, thr)
				if i, h, payload, err := decodeGrids(img, box, thr, grids); err == nil {
					return i, box, h, payload, true
				}
			}
		}
	}
	return -1, image.Rectangle{}, Header{}, nil, false
}

// lumaRangeIn is lumaRange over the part of img inside r.
func lumaRangeIn(img image.Image, r image.Rectangle) (lo, hi int, ok bool) {
	r = r.Intersect(img.Bounds())
	if r.Empty() {
		return 0, 0, false
	}
	lo, hi = 255, 0
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			v := lumaAt(img, x, y)
			if v < lo {
				lo = v
			}
			if v > hi {
				hi = v
			}
		}
	}
	if hi-lo < 40 {
		return 0, 0, false
	}
	return lo, hi, true
}

// darkExtentIn returns the bounding box of the dark pixels inside r, or r itself
// when there are none. It finds the outline of a code whose quiet zone is r's
// margin.
func darkExtentIn(img image.Image, r image.Rectangle, thr int) image.Rectangle {
	r = r.Intersect(img.Bounds())
	minX, minY, maxX, maxY := r.Max.X, r.Max.Y, r.Min.X-1, r.Min.Y-1
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			if lumaAt(img, x, y) < thr {
				if x < minX {
					minX = x
				}
				if x > maxX {
					maxX = x
				}
				if y < minY {
					minY = y
				}
				if y > maxY {
					maxY = y
				}
			}
		}
	}
	if maxX < minX || maxY < minY {
		return r
	}
	return image.Rect(minX, minY, maxX+1, maxY+1)
}
