// Package visualcode implements GVC-1, the screen-based framed code the remote
// helper renders and the host decodes (see WINDOWS_APP_PLAN.md). It is the
// optical uplink's physical layer: bytes in, a high-contrast monochrome module
// grid out, and bytes back from a (possibly scaled, blurred and noisy) capture.
//
// We control both ends and the capture is axis-aligned (a screenshot of our own
// window, only ever scaled by DPI, never rotated or perspective-warped), so
// GVC-1 is simpler than a QR code: a solid black border ring gives the bounding
// box, the module pitch is the box width over the known module count, and each
// module centre is sampled with a neighbourhood vote. A 16-bit magic plus a
// CRC32 reject a mislocated or damaged frame. The same box geometry also
// calibrates host->remote click coordinates (pitch = DPI scale, origin = offset).
//
// This file is pure Go (image stdlib only); nothing here is Windows-specific, so
// the render/decode round trip is tested with synthetic scaling, blur and noise.
package visualcode

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"strings"
)

// Params describes a GVC-1 grid. A code is N*N modules with a 1-module black
// border ring; Quiet white modules surround it so the ring's bounding box is
// findable; each module is Module pixels square when rendered. Resistance
// repeats the frame in separate regions of the board.
type Params struct {
	N          int        // modules per side (including the border ring), e.g. 32
	Module     int        // pixels per module when rendering, e.g. 12
	Quiet      int        // white margin in modules, e.g. 4
	Resistance Resistance // how many copies of the frame are spread over the board
}

// Resistance trades payload capacity for tolerance to a damaged (occluded)
// part of the board: the whole frame is repeated in spatially separate
// regions, so a mouse cursor or a window over one region leaves the others
// readable (QR-style redundancy, sized by a flag or GOUI_CODE_RESISTANCE).
type Resistance int

const (
	ResistanceLow    Resistance = iota // one copy (no redundancy)
	ResistanceMedium                   // two copies
	ResistanceHigh                     // three copies
)

// Copies is the number of frame copies on the board.
func (r Resistance) Copies() int {
	switch r {
	case ResistanceMedium:
		return 2
	case ResistanceHigh:
		return 3
	}
	return 1
}

func (r Resistance) String() string {
	switch r {
	case ResistanceMedium:
		return "medium"
	case ResistanceHigh:
		return "high"
	}
	return "low"
}

// ParseResistance reads low, medium or high (or 1, 2, 3); empty is low.
func ParseResistance(s string) (Resistance, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "low", "1", "none":
		return ResistanceLow, nil
	case "medium", "2":
		return ResistanceMedium, nil
	case "high", "3":
		return ResistanceHigh, nil
	}
	return ResistanceLow, fmt.Errorf("visualcode: resistance must be low, medium or high, not %q", s)
}

// Default returns the 32x32, 12px, 4-module-quiet grid from the plan: ~400px
// square, ~100 payload bytes per frame.
func Default() Params { return Params{N: 32, Module: 12, Quiet: 4} }

// Header rides in front of the payload. Seq/Chunk/Total let the link layer and
// the chunker (milestone 3) reassemble multi-frame messages.
type Header struct {
	Ver   uint8
	Seq   uint16
	Chunk uint8
	Total uint8
}

const (
	gvcVersion = 1
	gvcMagic   = 0x4756 // "GV"
	magicBits  = 16
	headerLen  = 8 // bytes: magic16 ver8 seq16 chunk8 total8 len8
	crcLen     = 4
)

// Codec errors.
var (
	ErrPayloadTooBig = errors.New("visualcode: payload exceeds grid capacity")
	ErrTooSmall      = errors.New("visualcode: grid too small")
	ErrNotFound      = errors.New("visualcode: no code found in image")
	ErrBadMagic      = errors.New("visualcode: bad magic")
	ErrBadVersion    = errors.New("visualcode: unsupported version")
	ErrBadLength     = errors.New("visualcode: length exceeds capacity")
	ErrBadCRC        = errors.New("visualcode: crc mismatch")
)

// interiorModules is the count of data-carrying modules (everything inside the
// border ring).
func (p Params) interiorModules() int { return (p.N - 2) * (p.N - 2) }

// CapacityBytes is the largest payload one frame can carry (per copy, which is
// the whole board at low resistance).
func (p Params) CapacityBytes() int {
	c := p.interiorModules()/p.Resistance.Copies()/8 - headerLen - crcLen
	if c < 0 {
		return 0
	}
	return c
}

// regionBits is the number of modules of one frame copy.
func (p Params) regionBits() int { return p.interiorModules() / p.Resistance.Copies() }

func (p Params) valid() bool { return p.N >= 8 && p.Module >= 3 && p.Quiet >= 1 }

// Encode renders a GVC-1 frame carrying h and payload to a grayscale image.
func (p Params) Encode(h Header, payload []byte) (*image.Gray, error) {
	if !p.valid() {
		return nil, ErrTooSmall
	}
	if len(payload) > p.CapacityBytes() {
		return nil, ErrPayloadTooBig
	}

	// Assemble header || payload || crc32(header||payload) as bytes.
	buf := make([]byte, headerLen+len(payload))
	binary.BigEndian.PutUint16(buf[0:], gvcMagic)
	buf[2] = gvcVersion
	binary.BigEndian.PutUint16(buf[3:], h.Seq)
	buf[5] = h.Chunk
	buf[6] = h.Total
	buf[7] = byte(len(payload))
	copy(buf[headerLen:], payload)
	crc := crc32.ChecksumIEEE(buf)
	buf = binary.BigEndian.AppendUint32(buf, crc)

	// Each copy of the frame goes in its own contiguous region of the interior,
	// so damage to one region leaves the others intact.
	m := p.interiorModules()
	seg := p.regionBits()
	copyBits := bytesToBits(buf, seg)
	full := make([]bool, m)
	for k := 0; k < p.Resistance.Copies(); k++ {
		copy(full[k*seg:], copyBits)
	}

	// Render: white canvas, black border ring, data modules black where bit=1.
	side := (p.N + 2*p.Quiet) * p.Module
	img := image.NewGray(image.Rect(0, 0, side, side))
	fill(img, color.Gray{Y: 0xFF})
	bitIdx := 0
	for r := 0; r < p.N; r++ {
		for c := 0; c < p.N; c++ {
			ring := r == 0 || c == 0 || r == p.N-1 || c == p.N-1
			dark := ring
			if !ring {
				if full[bitIdx] {
					dark = true
				}
				bitIdx++
			}
			if dark {
				p.fillModule(img, r, c)
			}
		}
	}
	return img, nil
}

// Decode locates and reads a GVC-1 frame from img.
func (p Params) Decode(img image.Image) (Header, []byte, error) {
	_, h, payload, err := p.DecodeLocated(img)
	return h, payload, err
}

// DecodeLocated is Decode that also returns the box the code was found in, in
// img coordinates, so a caller can point at it.
func (p Params) DecodeLocated(img image.Image) (image.Rectangle, Header, []byte, error) {
	if !p.valid() {
		return image.Rectangle{}, Header{}, nil, ErrTooSmall
	}
	lo, hi, ok := lumaRange(img)
	if !ok {
		return image.Rectangle{}, Header{}, nil, ErrNotFound
	}
	// Try the midpoint first, then darker and lighter cuts: scaling or
	// compression can grey the code's edges, which moves the best threshold.
	var firstErr error
	for _, thr := range []int{(lo + hi) / 2, lo + (hi-lo)/4, lo + 3*(hi-lo)/4} {
		for _, box := range codeCandidates(img, thr) {
			h, payload, err := p.decodeBox(img, box, thr)
			if err == nil {
				return box, h, payload, nil
			}
			if err != ErrNotFound && firstErr == nil {
				firstErr = err
			}
		}
	}
	if firstErr != nil {
		return image.Rectangle{}, Header{}, nil, firstErr
	}
	return image.Rectangle{}, Header{}, nil, ErrNotFound
}

// decodeBox reads a code whose outline (its dark border) fills box.
func (p Params) decodeBox(img image.Image, box image.Rectangle, thr int) (Header, []byte, error) {
	pitchX := float64(box.Dx()) / float64(p.N)
	pitchY := float64(box.Dy()) / float64(p.N)
	if pitchX < 1 || pitchY < 1 {
		return Header{}, nil, ErrNotFound
	}
	win := int(min(pitchX, pitchY) * 0.3)

	sample := func(r, c int) bool { // true = dark
		cx := float64(box.Min.X) + (float64(c)+0.5)*pitchX
		cy := float64(box.Min.Y) + (float64(r)+0.5)*pitchY
		return meanLuma(img, int(cx), int(cy), win) < thr
	}

	// Validate the border ring: if it is not mostly dark, we did not find a code.
	ringDark, ringTotal := 0, 0
	for r := 0; r < p.N; r++ {
		for c := 0; c < p.N; c++ {
			if r == 0 || c == 0 || r == p.N-1 || c == p.N-1 {
				ringTotal++
				if sample(r, c) {
					ringDark++
				}
			}
		}
	}
	if ringDark*100 < ringTotal*85 {
		return Header{}, nil, ErrNotFound
	}

	// Read interior data modules in the same order Encode wrote them.
	full := make([]bool, p.interiorModules())
	i := 0
	for r := 1; r < p.N-1; r++ {
		for c := 1; c < p.N-1; c++ {
			full[i] = sample(r, c)
			i++
		}
	}
	// Try every copy: a damaged region fails its CRC, the others still decode.
	seg := p.regionBits()
	var firstErr error
	for k := 0; k < p.Resistance.Copies(); k++ {
		h, payload, err := parseFrame(bitsToBytes(full[k*seg : (k+1)*seg]))
		if err == nil {
			return h, payload, nil
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	if firstErr == nil {
		firstErr = ErrTooSmall
	}
	return Header{}, nil, firstErr
}

// parseFrame validates one copy of a frame and returns its header and payload.
func parseFrame(buf []byte) (Header, []byte, error) {
	if len(buf) < headerLen+crcLen {
		return Header{}, nil, ErrTooSmall
	}
	if binary.BigEndian.Uint16(buf[0:]) != gvcMagic {
		return Header{}, nil, ErrBadMagic
	}
	if buf[2] != gvcVersion {
		return Header{}, nil, ErrBadVersion
	}
	plen := int(buf[7])
	if headerLen+plen+crcLen > len(buf) {
		return Header{}, nil, ErrBadLength
	}
	want := binary.BigEndian.Uint32(buf[headerLen+plen:])
	if crc32.ChecksumIEEE(buf[:headerLen+plen]) != want {
		return Header{}, nil, ErrBadCRC
	}
	h := Header{
		Ver:   buf[2],
		Seq:   binary.BigEndian.Uint16(buf[3:]),
		Chunk: buf[5],
		Total: buf[6],
	}
	payload := append([]byte(nil), buf[headerLen:headerLen+plen]...)
	return h, payload, nil
}

func (p Params) fillModule(img *image.Gray, r, c int) {
	x0 := (p.Quiet + c) * p.Module
	y0 := (p.Quiet + r) * p.Module
	for y := y0; y < y0+p.Module; y++ {
		for x := x0; x < x0+p.Module; x++ {
			img.SetGray(x, y, color.Gray{Y: 0x00})
		}
	}
}

// --- bit helpers ---

func bytesToBits(b []byte, n int) []bool {
	bits := make([]bool, n)
	for i := 0; i < len(b) && i*8 < n; i++ {
		for bit := 0; bit < 8; bit++ {
			idx := i*8 + bit
			if idx >= n {
				break
			}
			bits[idx] = b[i]&(1<<uint(7-bit)) != 0
		}
	}
	return bits
}

func bitsToBytes(bits []bool) []byte {
	out := make([]byte, len(bits)/8)
	for i := range out {
		var v byte
		for bit := 0; bit < 8; bit++ {
			if bits[i*8+bit] {
				v |= 1 << uint(7-bit)
			}
		}
		out[i] = v
	}
	return out
}

// --- image helpers ---

func fill(img *image.Gray, c color.Gray) {
	for i := range img.Pix {
		img.Pix[i] = c.Y
	}
}

func lumaAt(img image.Image, x, y int) int {
	b := img.Bounds()
	if x < b.Min.X || x >= b.Max.X || y < b.Min.Y || y >= b.Max.Y {
		return 0xFF // outside the image reads as background white
	}
	r, g, bl, _ := img.At(x, y).RGBA()
	return int((r>>8 + g>>8 + bl>>8) / 3)
}

func lumaRange(img image.Image) (lo, hi int, ok bool) {
	b := img.Bounds()
	lo, hi = 255, 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			v := lumaAt(img, x, y)
			if v < lo {
				lo = v
			}
			if v > hi {
				hi = v
			}
		}
	}
	if hi-lo < 40 { // too little contrast to be a code
		return 0, 0, false
	}
	return lo, hi, true
}

func meanLuma(img image.Image, cx, cy, win int) int {
	if win < 1 {
		win = 1
	}
	sum, n := 0, 0
	for y := cy - win; y <= cy+win; y++ {
		for x := cx - win; x <= cx+win; x++ {
			sum += lumaAt(img, x, y)
			n++
		}
	}
	if n == 0 {
		return 0xFF
	}
	return sum / n
}
