package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"goui/internal/rdpbridge"
	"goui/internal/w32"
)

// Defaults for `goui remote paste`.
const (
	defaultPasteHotkey = "Ctrl+Alt+Shift+V"
	defaultPasteLimit  = 1000
	defaultPasteDelay  = 5 * time.Millisecond
)

// preparePaste normalizes clipboard text for typing and enforces the limit.
// Line endings become "\n" and the count is in characters (runes) after that.
func preparePaste(text string, limit int) (string, int, error) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	n := utf8.RuneCountInString(text)
	if n == 0 {
		return "", 0, errors.New("clipboard text is empty")
	}
	if n > limit {
		return "", n, fmt.Errorf("clipboard has %d characters, over the %d limit; nothing typed", n, limit)
	}
	return text, n, nil
}

// pasteTarget returns the input window of the remote session that is in the
// foreground, or an error when the foreground window is not a remote session.
// Typing only into the foreground session keeps a misfired hotkey from typing
// clipboard text into some other window.
func pasteTarget() (uintptr, error) {
	fg := w32.GetForegroundWindow()
	if fg == 0 {
		return 0, errors.New("no foreground window")
	}
	root := w32.RootWindow(fg)
	if input := rdpbridge.FindInputWindow(root); input != 0 {
		return input, nil
	}
	return 0, fmt.Errorf("foreground window %q is not a remote desktop session; click into the session first", w32.WindowCaption(root))
}

// cmdRemotePaste listens for a hotkey and types the clipboard text into the
// foreground remote session, for sessions where clipboard sharing is off or
// unreliable. It runs until Ctrl+C.
func cmdRemotePaste(args []string) error {
	var hotkey string
	var limit int
	var delay time.Duration
	fs := newFlagSet("remote paste")
	fs.StringVar(&hotkey, "hotkey", defaultPasteHotkey, "hotkey that types the clipboard (e.g. Ctrl+Alt+Shift+V, Win+Shift+V)")
	fs.IntVar(&limit, "limit", defaultPasteLimit, "maximum characters to type; longer clipboard text is refused")
	fs.DurationVar(&delay, "delay", defaultPasteDelay, "pause after each typed character (raise it if the remote drops characters)")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if limit <= 0 {
		return errors.New("-limit must be positive")
	}
	if delay < 0 {
		return errors.New("-delay must not be negative")
	}
	chord, err := w32.ParseChord(hotkey)
	if err != nil {
		return fmt.Errorf("-hotkey: %w", err)
	}
	if len(chord.Modifiers) == 0 {
		return errors.New("-hotkey needs at least one modifier (Ctrl, Alt, Shift or Win)")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	var busy atomic.Bool
	onHotkey := func() {
		if !busy.CompareAndSwap(false, true) {
			return // a paste is already being typed
		}
		go func() {
			defer busy.Store(false)
			n, err := typeClipboard(ctx, limit, delay)
			if err != nil {
				w32.Beep(w32.BeepError)
				fmt.Fprintln(os.Stderr, "goui remote paste:", err)
				return
			}
			fmt.Fprintf(os.Stderr, "goui remote paste: typed %d characters\n", n)
		}()
	}

	fmt.Fprintf(os.Stderr, "goui remote paste: press %s in a remote session to type the clipboard (up to %d characters); Ctrl+C to stop\n", hotkey, limit)
	return w32.RunHotkey(ctx, chord, onHotkey)
}

// typeClipboard reads the clipboard, checks it and types it into the
// foreground remote session. It never logs the clipboard contents.
func typeClipboard(ctx context.Context, limit int, delay time.Duration) (int, error) {
	input, err := pasteTarget()
	if err != nil {
		return 0, err
	}
	raw, err := w32.ClipboardText()
	if err != nil {
		return 0, err
	}
	text, n, err := preparePaste(raw, limit)
	if err != nil {
		return n, err
	}
	// The hotkey's modifiers are still physically down; typing now would
	// combine them with the text (e.g. Win+letter on the remote).
	if err := w32.WaitModifiersReleased(ctx, 5*time.Second); err != nil {
		return 0, err
	}
	time.Sleep(30 * time.Millisecond)
	if err := w32.PostPasteText(input, text, delay, func() bool { return ctx.Err() != nil }); err != nil {
		return 0, err
	}
	return n, nil
}
