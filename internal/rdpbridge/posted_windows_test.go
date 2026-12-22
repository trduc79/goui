//go:build windows

package rdpbridge

import (
	"context"
	"strings"
	"testing"
	"time"

	"goui/internal/w32"
)

func TestValidInputTargetParts(t *testing.T) {
	for _, exe := range []string{"mstsc.exe", "MSRDC.EXE", "MsRdc.exe"} {
		if !validInputExe(exe) {
			t.Errorf("validInputExe(%q) = false", exe)
		}
	}
	for _, exe := range []string{"", "notepad.exe", "msedge.exe", "windows365.exe"} {
		if validInputExe(exe) {
			t.Errorf("validInputExe(%q) = true", exe)
		}
	}
}

func TestPostRefusesAStaleHandle(t *testing.T) {
	// 42 is not a window: nothing may be posted to it, and a mismatched pair
	// must be refused too.
	if validInputTarget(42, 42) || validInputTarget(0, 0) {
		t.Fatal("an invalid handle passed validation")
	}
	if err := postTextKeys(0, 42, "abc", 0, InputFocusMessages); err == nil || !strings.Contains(err.Error(), "refusing") {
		t.Fatalf("postTextKeys err = %v", err)
	}
	if err := postClick(0, 42, 1, 2); err == nil || !strings.Contains(err.Error(), "refusing") {
		t.Fatalf("postClick err = %v", err)
	}
}

func TestKeyEncoding(t *testing.T) {
	for _, tt := range []struct {
		r  rune
		vk uint16
	}{
		{'a', 'A'}, {'z', 'Z'}, {'A', 'A'}, {'0', '0'}, {'7', '7'},
		{' ', w32.VK_SPACE}, {'\n', w32.VK_RETURN}, {'\r', 0}, {'-', 0},
	} {
		if got := keyFor(tt.r); got != tt.vk {
			t.Errorf("keyFor(%q) = %#x, want %#x", tt.r, got, tt.vk)
		}
	}
	down, up := keyMessages('A')
	if down&0xFFFF != 1 || down>>16 == 0 || up != down|0xC0000000 {
		t.Fatalf("A messages: down=%#x up=%#x", down, up)
	}
	if lp := clickLParam(10, 20); lp != 10|20<<16 {
		t.Fatalf("clickLParam = %#x", lp)
	}
}

func TestInputTechniqueNames(t *testing.T) {
	for _, name := range []string{"auto", "post", "focus", "attach", "sendtimeout", "char"} {
		tech, err := ParseInputTechnique(name)
		if err != nil || tech.String() != name {
			t.Errorf("%q -> %v, %v", name, tech, err)
		}
	}
	if tech, err := ParseInputTechnique(""); err != nil || tech != InputTechniqueAuto {
		t.Errorf("default = %v, %v", tech, err)
	}
	if _, err := ParseInputTechnique("nope"); err == nil {
		t.Error("unknown technique accepted")
	}
}

func TestPostedTechniqueFor(t *testing.T) {
	for _, c := range []struct {
		tech    InputTechnique
		inFront bool
		want    InputTechnique
	}{
		{InputFocusMessages, false, InputFocusMessages},
		{InputAttachFocus, false, InputAttachFocus},
		{InputPost, false, InputPost},
		// In front, the client has real focus: no fake focus around the keys.
		{InputFocusMessages, true, InputPost},
		{InputAttachFocus, true, InputPost},
		{InputPost, true, InputPost},
		{InputSendTimeout, true, InputSendTimeout},
		{InputChar, true, InputChar},
		// Auto is a request: never posted as such, and plain in front.
		{InputTechniqueAuto, false, InputFocusMessages},
		{InputTechniqueAuto, true, InputPost},
	} {
		if got := postedTechniqueFor(c.tech, c.inFront); got != c.want {
			t.Errorf("postedTechniqueFor(%v, inFront=%v) = %v, want %v", c.tech, c.inFront, got, c.want)
		}
	}
}

// Background focus no longer posts a click: with a black code it returns at
// once. (The old focus posted a click first, which fails for session 0.)
func TestPostedFocusDoesNotClick(t *testing.T) {
	w, _, _ := newTestWatcher(t, ptr(darkBlack))
	p := &postedDelivery{w: w}
	if err := p.focus(context.Background(), time.Now()); err != nil {
		t.Fatalf("focus on a black code: %v", err)
	}
}

// A background line waits through a yellow code (a task is running) instead
// of being refused at once.
func TestPostedFocusWaitsThroughYellow(t *testing.T) {
	w, scr, p := newTestWatcher(t, ptr(darkYellow))
	d := &postedDelivery{w: w}
	black := sessionWith(t, p, ptr(darkBlack))
	go func() {
		time.Sleep(150 * time.Millisecond)
		scr.show(black)
	}()
	start := time.Now()
	if err := d.focus(context.Background(), start); err != nil {
		t.Fatalf("focus through yellow: %v", err)
	}
	if waited := time.Since(start); waited < 150*time.Millisecond {
		t.Fatalf("returned after %v, while the code was still yellow", waited)
	}
}

// A background connection posts with the technique it asked for, or focus
// for auto until the connect picks one; a foreground one posts only its
// goodbye, behind the session, with the one that works there, even when auto
// fell back from a technique that just failed.
func TestSessionTechnique(t *testing.T) {
	for _, asked := range []InputTechnique{InputFocusMessages, InputPost, InputAttachFocus, InputSendTimeout} {
		if got := sessionTechnique(true, asked); got != asked {
			t.Errorf("background, asked %v: %v", asked, got)
		}
		if got := sessionTechnique(false, asked); got != InputFocusMessages {
			t.Errorf("foreground, asked %v: %v, want focus", asked, got)
		}
	}
	if got := sessionTechnique(true, InputTechniqueAuto); got != InputFocusMessages {
		t.Errorf("background, auto: %v, want focus until the ladder picks", got)
	}
	if got := sessionTechnique(false, InputTechniqueAuto); got != InputFocusMessages {
		t.Errorf("foreground, auto: %v, want focus", got)
	}
}
