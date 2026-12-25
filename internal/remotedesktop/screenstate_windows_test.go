//go:build windows

package remotedesktop

import (
	"image"
	"image/color"
	"testing"
)

func TestScreenStateFromImageLocked(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 100, 100))
	for y := 0; y < 20; y++ {
		for x := 0; x < 100; x++ {
			img.Set(x, y, color.White)
		}
	}
	state, ok := screenStateFromImage(img)
	if !ok || state != "locked" {
		t.Fatalf("state = %q, %v; want locked, true", state, ok)
	}
}

func TestScreenStateFromImageDarkApplicationIsUnlocked(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 100, 100))
	for x := 0; x < 12; x++ {
		for y := 95; y < 100; y++ {
			img.Set(x, y, color.RGBA{R: 30, G: 30, B: 30, A: 255})
		}
	}
	state, ok := screenStateFromImage(img)
	if !ok || state != "unlocked" {
		t.Fatalf("state = %q, %v; want unlocked, true", state, ok)
	}
}

func TestScreenStateFromImageUnlocked(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 100, 100))
	for y := 0; y < 100; y++ {
		for x := 0; x < 100; x++ {
			img.Set(x, y, color.RGBA{R: 40, G: 80, B: 120, A: 255})
		}
	}

	state, ok := screenStateFromImage(img)
	if !ok || state != "unlocked" {
		t.Fatalf("state = %q, %v; want unlocked, true", state, ok)
	}
}

func TestImageChanged(t *testing.T) {
	before := image.NewNRGBA(image.Rect(0, 0, 100, 100))
	after := image.NewNRGBA(image.Rect(0, 0, 100, 100))
	for y := 80; y < 100; y++ {
		for x := 80; x < 100; x++ {
			after.Set(x, y, color.White)
		}
	}
	if !imageChanged(image.Rect(0, 0, 100, 100), before, after) {
		t.Fatal("changed patch was not detected")
	}
	if imageChanged(image.Rect(0, 0, 100, 100), before, before) {
		t.Fatal("identical images changed")
	}
}
