//go:build windows

package main

import (
	"bufio"
	"context"
	"io"
	"os"
)

// stdinIsPiped reports whether f is not a console, i.e. input is being piped
// or redirected rather than typed.
func stdinIsPiped(f *os.File) bool {
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice == 0
}

// stdinLines returns a channel of lines read from r, closed at EOF.
func stdinLines(r io.Reader) <-chan string {
	ch := make(chan string)
	go func() {
		defer close(ch)
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 64<<10), 4<<20)
		for sc.Scan() {
			ch <- sc.Text()
		}
	}()
	return ch
}

// forwardInput sends each line to send and a final EOF when lines closes. It
// stops early when ctx is done or a send fails.
func forwardInput(ctx context.Context, lines <-chan string, send func(line string, eof bool) error) {
	for {
		select {
		case line, ok := <-lines:
			if !ok {
				_ = send("", true)
				return
			}
			if err := send(line, false); err != nil {
				return
			}
		case <-ctx.Done():
			return
		}
	}
}
