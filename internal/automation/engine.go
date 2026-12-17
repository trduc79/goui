package automation

import "goui/internal/w32"

// Engine owns the foreground action queue and the always-in-foreground pin
// manager. All foreground-requiring actions go through Engine.FG so only one
// such action runs at a time.
type Engine struct {
	FG   *ForegroundQueue
	Pins *Pins
}

// NewEngine initializes DPI awareness and the input managers.
func NewEngine() *Engine {
	w32.InitDPI()
	pins := NewPins()
	fg := NewForegroundQueue(pins)
	return &Engine{FG: fg, Pins: pins}
}
