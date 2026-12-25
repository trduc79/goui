// Package visualcode implements GVC-1, the screen-based framed code the remote
// helper renders and the host decodes (see docs/WINDOWS_APP_PLAN.md). It is the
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
// findable; each module is Module pixels square when rendered. Resistance adds
// Reed-Solomon parity bytes for error correction.
type Params struct {
	N          int        // modules per side (including the border ring), e.g. 32
	Module     int        // pixels per module when rendering, e.g. 12
	Quiet      int        // white margin in modules, e.g. 4
	Resistance Resistance // Reed-Solomon parity strength
}

// Resistance trades payload capacity for Reed-Solomon error correction, so a
// damaged (occluded, blurred) part of the board is recovered the way a QR
// code's redundancy recovers it: low = no correction (CRC detection only),
// medium = 16 check bytes (corrects 8 damaged bytes), high = 32 check bytes
// (corrects 16). Configured by a flag or GOUI_CODE_RESISTANCE.
type Resistance int

const (
	ResistanceLow    Resistance = iota // no correction (CRC only)
	ResistanceMedium                   // 16 parity bytes
	ResistanceHigh                     // 32 parity bytes
)

// ParityBytes is the Reed-Solomon check length for the level.
func (r Resistance) ParityBytes() int {
	switch r {
	case ResistanceMedium:
		return 16
	case ResistanceHigh:
		return 32
	}
	return 0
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

// codewordBytes is the number of whole bytes the interior carries.
func (p Params) codewordBytes() int { return p.interiorModules() / 8 }

// dataBytes is the message length after the Reed-Solomon parity bytes.
func (p Params) dataBytes() int { return p.codewordBytes() - p.Resistance.ParityBytes() }

// CapacityBytes is the largest payload one frame can carry.
func (p Params) CapacityBytes() int {
	c := p.dataBytes() - headerLen - crcLen
	if c < 0 {
		return 0
	}
	return c
}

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

	// Pad the frame to the message length, add Reed-Solomon parity, and lay the
	// codeword out over the interior. Damage anywhere is corrected on decode.
	msg := make([]byte, p.dataBytes())
	copy(msg, buf)
	code := rsEncode(msg, p.Resistance.ParityBytes())
	bits := bytesToBits(code, p.interiorModules())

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
				if bits[bitIdx] {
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
	_, box, h, payload, err := DecodeAny(img, p)
	return box, h, payload, err
}

// DecodeAny searches img once for a code of any of the given grids, which may
// differ in size and in resistance, and returns the index of the one that read
// it. For each candidate region the grids are tried in the order given.
func DecodeAny(img image.Image, grids ...Params) (int, image.Rectangle, Header, []byte, error) {
	fail := func(err error) (int, image.Rectangle, Header, []byte, error) {
		return -1, image.Rectangle{}, Header{}, nil, err
	}
	for _, p := range grids {
		if !p.valid() {
			return fail(ErrTooSmall)
		}
	}
	lo, hi, ok := lumaRange(img)
	if !ok {
		return fail(ErrNotFound)
	}
	// Try the midpoint first, then darker and lighter cuts: scaling or
	// compression can grey the code's edges, which moves the best threshold.
	var firstErr error
	for _, thr := range []int{(lo + hi) / 2, lo + (hi-lo)/4, lo + 3*(hi-lo)/4} {
		for _, box := range codeCandidates(img, thr) {
			i, h, payload, err := decodeGrids(img, box, thr, grids)
			if err == nil {
				return i, box, h, payload, nil
			}
			if err != ErrNotFound && firstErr == nil {
				firstErr = err
			}
		}
	}
	if firstErr != nil {
		return fail(firstErr)
	}
	return fail(ErrNotFound)
}

// decodeGrids reads the code outlined by box with each grid in turn. Grids of
// the same size share one sampling of the modules.
func decodeGrids(img image.Image, box image.Rectangle, thr int, grids []Params) (int, Header, []byte, error) {
	var levels []int
	var cuts [2]int
	n, firstErr := 0, ErrNotFound
	for i, p := range grids {
		if p.N != n {
			n = p.N
			if levels = p.sampleBox(img, box); levels != nil {
				cuts = [2]int{thr, localThreshold(levels, thr)}
			}
		}
		if levels == nil {
			continue
		}
		// The image's threshold first; then one taken from this code's own
		// modules, which a dark desktop or a tinted code can move far from it.
		for k, cut := range cuts {
			if k > 0 && cut == cuts[0] {
				break
			}
			code := p.codeBytes(levels, cut)
			if code == nil {
				continue
			}
			// Correct damaged bytes with the Reed-Solomon parity, then parse.
			msg, err := rsDecode(code, p.Resistance.ParityBytes())
			if err == nil {
				var h Header
				var payload []byte
				if h, payload, err = parseFrame(msg); err == nil {
					return i, h, payload, nil
				}
			}
			if firstErr == ErrNotFound {
				firstErr = err
			}
		}
	}
	return -1, Header{}, nil, firstErr
}

// sampleBox returns the brightness at each module of a code whose outline (its
// dark border) fills box, row by row, or nil if box is too small to hold one.
func (p Params) sampleBox(img image.Image, box image.Rectangle) []int {
	pitchX := float64(box.Dx()) / float64(p.N)
	pitchY := float64(box.Dy()) / float64(p.N)
	if pitchX < 1 || pitchY < 1 {
		return nil
	}
	pitch := min(pitchX, pitchY)
	win := int(pitch * 0.3)
	levels := make([]int, 0, p.N*p.N)
	for r := 0; r < p.N; r++ {
		for c := 0; c < p.N; c++ {
			x := int(float64(box.Min.X) + (float64(c)+0.5)*pitchX)
			y := int(float64(box.Min.Y) + (float64(r)+0.5)*pitchY)
			// Under smallPitch a 3x3 vote reaches into the neighbouring
			// modules, so only the centre pixel is read.
			if pitch < smallPitch {
				levels = append(levels, lumaAt(img, x, y))
			} else {
				levels = append(levels, meanLuma(img, x, y, win))
			}
		}
	}
	return levels
}

// smallPitch is the module size, in captured pixels, under which a module is
// read from its centre pixel alone.
const smallPitch = 4

// localThreshold moves thr to midway between the means of the dark and the light
// modules in levels.
func localThreshold(levels []int, thr int) int {
	for range 4 {
		dark, nd, light, nl := 0, 0, 0, 0
		for _, v := range levels {
			if v < thr {
				dark, nd = dark+v, nd+1
			} else {
				light, nl = light+v, nl+1
			}
		}
		if nd == 0 || nl == 0 {
			break
		}
		thr = (dark/nd + light/nl) / 2
	}
	return thr
}

// codeBytes returns the interior's bytes from the sampled levels, or nil if the
// border ring is not mostly dark: then there is no code here.
func (p Params) codeBytes(levels []int, thr int) []byte {
	ringDark, ringTotal := 0, 0
	full := make([]bool, 0, p.interiorModules())
	for i, v := range levels {
		r, c := i/p.N, i%p.N
		if r == 0 || c == 0 || r == p.N-1 || c == p.N-1 {
			ringTotal++
			if v < thr {
				ringDark++
			}
			continue
		}
		// Interior modules, in the order Encode wrote them.
		full = append(full, v < thr)
	}
	if ringDark*100 < ringTotal*85 {
		return nil
	}
	return bitsToBytes(full)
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
	if !(image.Point{x, y}.In(img.Bounds())) {
		return 0xFF // outside the image reads as background white
	}
	// Captures are NRGBA: reading the pixels directly is much faster than At.
	switch m := img.(type) {
	case *image.NRGBA:
		p := m.Pix[m.PixOffset(x, y):]
		if p[3] == 0xFF {
			return (int(p[0]) + int(p[1]) + int(p[2])) / 3
		}
	case *image.Gray:
		return int(m.Pix[m.PixOffset(x, y)])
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
