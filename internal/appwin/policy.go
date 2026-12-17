//go:build windows

package appwin

import "errors"

// Step is one way to perform an interaction, e.g. a UIA pattern, posted Win32
// input, or (last) foreground input.
type Step struct {
	Method string
	Run    func() error
}

// Prefer runs steps in order and stops at the first success, returning the
// method that worked. Order steps from least to most intrusive:
//
//  1. UIA patterns (Invoke, SelectionItem, Value, ExpandCollapse, ScrollItem)
//  2. posted Win32 input (WM_KEYDOWN/UP, WM_CHAR, posted mouse messages)
//  3. foreground SendInput, only when the caller explicitly opted in
//
// Prefer never activates a window by itself; foreground steps are the
// caller's responsibility and must be last. When every step fails the first
// error is returned.
func Prefer(steps ...Step) (string, error) {
	var firstErr error
	for _, s := range steps {
		if s.Run == nil {
			continue
		}
		if err := s.Run(); err == nil {
			return s.Method, nil
		} else if firstErr == nil {
			firstErr = err
		}
	}
	if firstErr == nil {
		return "", errors.New("no interaction method available")
	}
	return "", firstErr
}
