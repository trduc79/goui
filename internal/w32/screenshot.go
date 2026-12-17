//go:build windows

package w32

import (
	"errors"
	"fmt"
	"image"
	"unsafe"
)

type bitmapInfoHeader struct {
	Size          uint32
	Width         int32
	Height        int32
	Planes        uint16
	BitCount      uint16
	Compression   uint32
	SizeImage     uint32
	XPelsPerMeter int32
	YPelsPerMeter int32
	ClrUsed       uint32
	ClrImportant  uint32
}

// CaptureScreen captures a rectangle of the screen in physical pixels. A zero
// rect captures the entire virtual desktop.
func CaptureScreen(rect RECT) (*image.NRGBA, error) {
	if rect.Width() <= 0 || rect.Height() <= 0 {
		rect = VirtualScreenRect()
	}
	if rect.Width() <= 0 || rect.Height() <= 0 {
		return nil, errors.New("screen has zero size")
	}
	return captureBitmap(int(rect.Width()), int(rect.Height()), func(memDC uintptr) bool {
		dc, _, _ := procGetDC.Call(0)
		if dc == 0 {
			return false
		}
		defer procReleaseDC.Call(0, dc)
		r, _, _ := procBitBlt.Call(memDC, 0, 0, uintptr(rect.Width()), uintptr(rect.Height()),
			dc, uintptr(rect.Left), uintptr(rect.Top), SRCCOPY)
		return r != 0
	})
}

// CaptureWindow captures a top-level window, including parts hidden behind
// other windows when the target supports PrintWindow.
func CaptureWindow(hwnd uintptr) (*image.NRGBA, error) {
	if !IsWindow(hwnd) {
		return nil, fmt.Errorf("window %#x does not exist", hwnd)
	}
	rect, err := GetWindowRect(hwnd)
	if err != nil {
		return nil, err
	}
	w, h := int(rect.Width()), int(rect.Height())
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("window %#x has an empty rectangle", hwnd)
	}
	img, err := captureBitmap(w, h, func(memDC uintptr) bool {
		r, _, _ := procPrintWindow.Call(hwnd, memDC, PW_RENDERFULLCONTENT)
		return r != 0
	})
	if err != nil {
		return nil, err
	}
	// Some windows report success from PrintWindow but leave a blank bitmap
	// (common for GPU-accelerated apps). Try a direct BitBlt from the window
	// DC as a fallback when the capture is entirely black.
	if isAllBlack(img) {
		if alt, altErr := captureBitmap(w, h, func(memDC uintptr) bool {
			dc, _, _ := procGetWindowDC.Call(hwnd)
			if dc == 0 {
				return false
			}
			defer procReleaseDC.Call(hwnd, dc)
			r, _, _ := procBitBlt.Call(memDC, 0, 0, uintptr(w), uintptr(h), dc, 0, 0, SRCCOPY)
			return r != 0
		}); altErr == nil && !isAllBlack(alt) {
			return alt, nil
		}
	}
	return img, nil
}

func isAllBlack(img *image.NRGBA) bool {
	for i := 0; i+3 < len(img.Pix); i += 4 {
		if img.Pix[i] != 0 || img.Pix[i+1] != 0 || img.Pix[i+2] != 0 {
			return false
		}
	}
	return true
}

func captureBitmap(w, h int, draw func(memDC uintptr) bool) (*image.NRGBA, error) {
	if w <= 0 || h <= 0 {
		return nil, errors.New("capture area is empty")
	}
	memDC, _, _ := procCreateCompatibleDC.Call(0)
	if memDC == 0 {
		return nil, errors.New("CreateCompatibleDC failed")
	}
	defer procDeleteDC.Call(memDC)

	bi := bitmapInfoHeader{
		Size:        uint32(unsafe.Sizeof(bitmapInfoHeader{})),
		Width:       int32(w),
		Height:      -int32(h), // top-down
		Planes:      1,
		BitCount:    32,
		Compression: BI_RGB,
	}
	var bits unsafe.Pointer
	hbm, _, _ := procCreateDIBSection.Call(memDC, uintptr(unsafe.Pointer(&bi)), DIB_RGB_COLORS,
		uintptr(unsafe.Pointer(&bits)), 0, 0)
	if hbm == 0 || bits == nil {
		return nil, errors.New("CreateDIBSection failed")
	}
	defer procDeleteObject.Call(hbm)

	old, _, _ := procSelectObject.Call(memDC, hbm)
	if old != 0 {
		defer procSelectObject.Call(memDC, old)
	}
	if !draw(memDC) {
		return nil, errors.New("screen capture drawing failed")
	}

	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	raw := unsafe.Slice((*byte)(bits), w*h*4)
	for i := 0; i < w*h; i++ {
		s := i * 4
		d := i * 4
		img.Pix[d+0] = raw[s+2] // R
		img.Pix[d+1] = raw[s+1] // G
		img.Pix[d+2] = raw[s+0] // B
		img.Pix[d+3] = 255
	}
	return img, nil
}
