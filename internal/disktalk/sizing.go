package disktalk

import "time"

// Sizing parameters (plan 7.6).
type Sizing struct {
	Target time.Duration // wanted time per chunk
	Min    int
	Max    int
}

// DefaultSizing is 30 s per chunk, 256 KB to 16 MB.
func DefaultSizing() Sizing { return Sizing{Target: 30 * time.Second, Min: 256 << 10, Max: 16 << 20} }

// ChunkSize is the compressed size to aim for, from the drive's current rate
// and fixed cost. The first chunk of a transfer is always the minimum so the host
// sees progress early and the first measurement comes quickly.
func (s Sizing) ChunkSize(rate float64, fixed time.Duration, slow, first bool) int {
	if first {
		return s.Min
	}
	target := s.Target
	if fixed > 10*time.Second {
		if t := 3 * fixed; t > target {
			target = t
		}
		if target > 120*time.Second {
			target = 120 * time.Second
		}
	}
	if slow {
		target /= 2
	}
	size := int(rate * target.Seconds())
	if size < s.Min {
		size = s.Min
	}
	if size > s.Max {
		size = s.Max
	}
	if size >= 128<<10 {
		size &^= 64<<10 - 1 // round down to 64 KB
	}
	if size < s.Min {
		size = s.Min
	}
	return size
}
