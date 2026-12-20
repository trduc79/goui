package visualcode

import "image"

// Tint is the colour a code's dark modules are drawn in. The helper's billboard
// uses it as a status light the host can read off the screen.
type Tint int

const (
	TintUnknown Tint = iota // too few dark pixels to judge
	TintBlack               // the billboard has keyboard focus and is idle: typing reaches it
	TintRed                 // the billboard lacks keyboard focus: typing would go elsewhere
	TintYellow              // the helper is running a task: nobody should type
)

func (t Tint) String() string {
	switch t {
	case TintBlack:
		return "black"
	case TintRed:
		return "red"
	case TintYellow:
		return "yellow"
	}
	return "unknown"
}

// DarkTint judges the colour of the dark modules inside box. Only dark pixels
// count, and a tint must stand clear of gray, so ordinary compression noise on
// black modules stays black. The yellow is a dark amber, so its brightness is
// still well below the white background and the code decodes.
func DarkTint(img image.Image, box image.Rectangle) Tint {
	r := box.Intersect(img.Bounds())
	if r.Empty() {
		return TintUnknown
	}
	dark, red, yellow := 0, 0, 0
	for y := r.Min.Y; y < r.Max.Y; y += 2 {
		for x := r.Min.X; x < r.Max.X; x += 2 {
			pr, pg, pb, _ := img.At(x, y).RGBA()
			cr, cg, cb := int(pr>>8), int(pg>>8), int(pb>>8)
			if (cr+cg+cb)/3 >= 128 {
				continue // a light module or background
			}
			dark++
			switch {
			case cr-cg > 90 && cr-cb > 90:
				red++
			case cr-cb > 80 && cg-cb > 50:
				yellow++
			}
		}
	}
	if dark < 50 {
		return TintUnknown
	}
	switch {
	case red*2 > dark:
		return TintRed
	case yellow*2 > dark:
		return TintYellow
	}
	return TintBlack
}

// DarkIsRed reports whether the dark modules inside box are mostly red.
func DarkIsRed(img image.Image, box image.Rectangle) bool {
	return DarkTint(img, box) == TintRed
}
