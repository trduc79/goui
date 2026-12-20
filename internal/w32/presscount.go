package w32

import "time"

// PressCounter reports when a key has been pressed n times with no more than
// within between consecutive presses. It is not safe for concurrent use.
type PressCounter struct {
	N      int
	Within time.Duration

	count int
	last  time.Time
}

// Press records a press at now and reports whether the n-th quick press was
// just reached. The count restarts after a hit.
func (p *PressCounter) Press(now time.Time) bool {
	if p.count > 0 && now.Sub(p.last) > p.Within {
		p.count = 0
	}
	p.count++
	p.last = now
	if p.count >= p.N {
		p.count = 0
		return true
	}
	return false
}
