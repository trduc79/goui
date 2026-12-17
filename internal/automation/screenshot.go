package automation

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"

	"goui/internal/w32"
)

// ScreenshotResult describes a captured PNG.
type ScreenshotResult struct {
	Width  int     `json:"width"`
	Height int     `json:"height"`
	Format string  `json:"format"`
	Source string  `json:"source"` // "screen" or "window"
	HWND   uintptr `json:"hwnd,omitempty"`
	Rect   Rect    `json:"rect"`
	Path   string  `json:"path,omitempty"`
	PNG    []byte  `json:"-"`
}

// Screenshot captures a window (when winHwnd != 0) or a screen rectangle (the
// whole virtual desktop when rect is nil) and returns PNG bytes.
func (e *Engine) Screenshot(winHwnd uintptr, rect *Rect, outPath string) (ScreenshotResult, error) {
	var img *image.NRGBA
	var err error
	res := ScreenshotResult{Format: "png"}
	if winHwnd != 0 {
		win, werr := e.WindowInfo(winHwnd)
		if werr != nil {
			return ScreenshotResult{}, werr
		}
		img, err = w32.CaptureWindow(winHwnd)
		if err != nil {
			return ScreenshotResult{}, err
		}
		res.Source = "window"
		res.HWND = winHwnd
		res.Rect = win.Rect
	} else {
		r := w32.VirtualScreenRect()
		if rect != nil {
			r = rect.ToW32()
		}
		img, err = w32.CaptureScreen(r)
		if err != nil {
			return ScreenshotResult{}, err
		}
		res.Source = "screen"
		res.Rect = rectFromW32(r)
	}
	res.Width = img.Bounds().Dx()
	res.Height = img.Bounds().Dy()

	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&buf, img); err != nil {
		return ScreenshotResult{}, fmt.Errorf("encoding PNG: %w", err)
	}
	res.PNG = buf.Bytes()

	if outPath != "" {
		if err := WriteFile(outPath, res.PNG); err != nil {
			return ScreenshotResult{}, err
		}
		res.Path = outPath
	}
	return res, nil
}

// WriteFile writes data to path, creating parent directories as needed.
func WriteFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("creating output directory: %w", err)
		}
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	return nil
}
