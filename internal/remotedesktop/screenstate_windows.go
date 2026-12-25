//go:build windows

package remotedesktop

import (
	"image"
	"time"

	"goui/internal/w32"
)

// ScreenState inspects a session capture locally. The image is discarded before
// this function returns; only unlocked or locked reaches the caller.
func ScreenState(session uintptr) (string, bool) {
	img, err := w32.CaptureWindow(session)
	if err != nil {
		return "", false
	}
	return screenStateFromImage(img)
}

// ProbeScreenState posts one right-click into an empty corner of the remote
// session and compares a local capture patch before and after it. Escape
// dismisses any menu. The images are never written or returned.
func ProbeScreenState(session uintptr) (string, bool) {
	input := inputWindow(session)
	if input == 0 {
		return "", false
	}
	before, err := w32.CaptureWindow(session)
	if err != nil {
		return "", false
	}
	rect, err := w32.GetWindowRect(input)
	if err != nil || rect.Width() < 4 || rect.Height() < 4 {
		return "", false
	}
	x, y := int32(rect.Width()-4), int32(rect.Height()-4)
	if err := w32.PostMouseClick(input, x, y, "right", false); err != nil {
		return "", false
	}
	time.Sleep(250 * time.Millisecond)
	after, err := w32.CaptureWindow(session)
	_ = w32.SendKeyBackground(input, w32.VK_ESCAPE, false)
	if err != nil {
		return "", false
	}
	changed := imageChanged(image.Rect(before.Bounds().Max.X-180, before.Bounds().Max.Y-180,
		before.Bounds().Max.X, before.Bounds().Max.Y), before, after)
	if changed {
		return "unlocked", true
	}
	return "locked", true
}

func inputWindow(session uintptr) uintptr {
	var found uintptr
	w32.EnumChildren(session, func(h uintptr) bool {
		if w32.ClassName(h) == "IHWindowClass" {
			found = h
			return false
		}
		return true
	})
	return found
}

func imageChanged(r image.Rectangle, before, after image.Image) bool {
	r = r.Intersect(before.Bounds()).Intersect(after.Bounds())
	if r.Empty() {
		return false
	}
	var changed, sampled int
	for y := r.Min.Y; y < r.Max.Y; y += 2 {
		for x := r.Min.X; x < r.Max.X; x += 2 {
			br, bg, bb, _ := before.At(x, y).RGBA()
			ar, ag, ab, _ := after.At(x, y).RGBA()
			sampled++
			d := abs(int32(br)-int32(ar)) + abs(int32(bg)-int32(ag)) + abs(int32(bb)-int32(ab))
			if d > 3*2000 {
				changed++
			}
		}
	}
	return sampled > 0 && float64(changed)/float64(sampled) >= 0.002
}

func abs(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}

func screenStateFromImage(img image.Image) (string, bool) {
	b := img.Bounds()
	if b.Dx() < 8 || b.Dy() < 8 {
		return "", false
	}
	thirdY := b.Min.Y + b.Dy()/3
	halfX := b.Min.X + b.Dx()/2
	var pixels, black, white, centerPixels, centerBlack, bottomPixels, bottomBlack int
	var bottomLeftPixels, bottomLeftLit, bottomRightPixels, bottomRightLit int
	for y := b.Min.Y; y < b.Max.Y; y += 4 {
		for x := b.Min.X; x < b.Max.X; x += 4 {
			r, g, bl, _ := img.At(x, y).RGBA()
			r, g, bl = r>>8, g>>8, bl>>8
			pixels++
			dark := r < 20 && g < 20 && bl < 20
			bright := r > 220 && g > 220 && bl > 220
			if dark {
				black++
			}
			if bright {
				white++
			}
			if x >= b.Min.X+b.Dx()/4 && x < b.Min.X+3*b.Dx()/4 &&
				y >= b.Min.Y+b.Dy()/4 && y < b.Min.Y+3*b.Dy()/4 {
				centerPixels++
				if dark {
					centerBlack++
				}
			}
			if y >= thirdY && x >= halfX {
				bottomPixels++
				if dark {
					bottomBlack++
				}
			}
			if y >= b.Max.Y-max(4, b.Dy()/20) {
				if x < b.Min.X+b.Dx()/8 {
					bottomLeftPixels++
					if !dark {
						bottomLeftLit++
					}
				}
				if x >= b.Max.X-b.Dx()/8 {
					bottomRightPixels++
					if !dark {
						bottomRightLit++
					}
				}
			}
		}
	}
	if pixels == 0 || centerPixels == 0 || bottomPixels == 0 {
		return "", false
	}
	blackRatio := float64(black) / float64(pixels)
	whiteRatio := float64(white) / float64(pixels)
	centerRatio := float64(centerBlack) / float64(centerPixels)
	bottomRatio := float64(bottomBlack) / float64(bottomPixels)
	leftTaskbarRatio := float64(bottomLeftLit) / float64(max(bottomLeftPixels, 1))
	rightControlsRatio := float64(bottomRightLit) / float64(max(bottomRightPixels, 1))
	if blackRatio >= 0.72 && whiteRatio >= 0.05 && centerRatio >= 0.95 && bottomRatio >= 0.95 {
		return "locked", true
	}
	// A Windows lock screen commonly has right-side lock controls but no lit
	// Start/taskbar area at bottom-left. This structural check avoids treating a
	// dark application as locked merely because its pixels are black.
	if blackRatio >= 0.55 && centerRatio >= 0.85 && rightControlsRatio >= 0.03 &&
		leftTaskbarRatio < 0.03 {
		return "locked", true
	}
	return "unlocked", true
}
