package rdpbridge

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// The technique ladder (plan 13.5). Before a background knock, a helper whose
// idle code echoes (13.4) gets probe lines, one technique at a time, until one
// echoes. The first that does types the session's lines, and the hub remembers
// it for that remote desktop client, so the next connect starts with it. The
// same probe tells whether the remote keyboard layout types every key the link
// needs; the foreground types characters, not keys, so it does not care.

// probeEchoWait is how long one rung waits for the echo of its probe line. The
// whole echo arrived in about 400 ms in the live test.
const probeEchoWait = 1500 * time.Millisecond

// ladderOrder is the order of the rungs after the remembered technique. post
// is never tried, it fails while the session is behind; nor is char, which
// never reaches RDP.
var ladderOrder = []InputTechnique{InputFocusMessages, InputAttachFocus, InputSendTimeout}

// ladderRungs is the techniques a connect probes, in order. An explicit
// technique is probed alone, which still checks the layout. Auto probes the
// remembered technique first, if there is one, then ladderOrder.
func ladderRungs(requested, remembered InputTechnique, haveRemembered bool) []InputTechnique {
	if requested != InputTechniqueAuto {
		return []InputTechnique{requested}
	}
	var rungs []InputTechnique
	if haveRemembered && remembered != InputTechniqueAuto {
		rungs = append(rungs, remembered)
	}
	for _, t := range ladderOrder {
		if !haveRemembered || t != remembered {
			rungs = append(rungs, t)
		}
	}
	return rungs
}

// startTechnique is the technique a background connect posts with when it
// sends no probe (a helper that does not echo): the one asked for, or for auto
// the one remembered for this client, or focus.
func startTechnique(requested, remembered InputTechnique, haveRemembered bool) InputTechnique {
	switch {
	case requested != InputTechniqueAuto:
		return requested
	case haveRemembered && remembered != InputTechniqueAuto:
		return remembered
	}
	return InputFocusMessages
}

// clientLabel is client for log lines, which may be unknown.
func clientLabel(client string) string {
	if client == "" {
		return "the remote desktop client"
	}
	return client
}

// techniqueMemory remembers, per remote desktop client (its executable and
// file version), the technique whose probe echoed last. It lives as long as
// the process: the hub's memory, or a single -direct command's.
type techniqueMemory struct {
	mu sync.Mutex
	m  map[string]InputTechnique
}

// rememberedTechniques is the process's technique memory.
var rememberedTechniques = &techniqueMemory{}

func (m *techniqueMemory) recall(client string) (InputTechnique, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.m[client]
	return t, ok
}

func (m *techniqueMemory) remember(client string, t InputTechnique) {
	if client == "" || t == InputTechniqueAuto {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.m == nil {
		m.m = make(map[string]InputTechnique)
	}
	m.m[client] = t
}

// ErrKeyboardLayout is the class of LayoutError.
var ErrKeyboardLayout = errors.New("rdpbridge: the remote keyboard layout is not supported for background input")

// LayoutError reports a probe line that arrived with some keys typing other
// characters: the remote session's layout does not type what the link needs
// with posted keys. Background input refuses it; auto connects in the
// foreground, which types characters instead of keys.
type LayoutError struct {
	Differ []string // the keys that typed something else, as "want>got"
	Guess  string   // the layout the differences point to, or ""
}

func (e *LayoutError) Error() string {
	var b strings.Builder
	b.WriteString(ErrKeyboardLayout.Error())
	if e.Guess != "" {
		b.WriteString(" (it looks like " + e.Guess + ")")
	}
	if len(e.Differ) > 0 {
		b.WriteString(": keys typed other characters: " + strings.Join(e.Differ, " "))
	}
	b.WriteString("; use a US-compatible layout in the session, or -input foreground")
	return b.String()
}

func (e *LayoutError) Unwrap() error { return ErrKeyboardLayout }

// guessLayout names the layout a probe's differences point to: AZERTY swaps a
// with q and w with z, QWERTZ swaps y with z. It returns "" for any other.
func guessLayout(differ []string) string {
	has := func(d string) bool {
		for _, x := range differ {
			if x == d {
				return true
			}
		}
		return false
	}
	switch {
	case has("a>q") && has("z>w"):
		return "AZERTY"
	case has("y>z") && has("z>y"):
		return "QWERTZ"
	}
	return ""
}

// ErrNoTechnique is returned when no rung's probe line echoed.
var ErrNoTechnique = errors.New("rdpbridge: no background technique delivered a probe line")

// errTookFront is a probe attempt's answer when the session was behind before
// the probe line and in front after it: the technique brought it forward by
// itself (attach does in mstsc: its SetFocus activates the session's window,
// plan section 11). It is not a background technique. The attempt has given
// the user's window back; the ladder goes on to the next rung.
var errTookFront = errors.New("rdpbridge: the technique brought the session to the front")

// probeAttempt posts one probe line with tech and returns what the helper's
// idle code echoed. inFront reports that the session owned the foreground
// while it was posted: then the keys went out plain (postedTechniqueFor), so
// the echo says nothing about tech. It returns errTookFront when tech brought
// the session forward itself.
type probeAttempt func(ctx context.Context, tech InputTechnique, probe string) (echo string, inFront bool, err error)

// ladderResult is the outcome of the ladder.
type ladderResult struct {
	Technique InputTechnique // the rung whose probe echoed
	Result    echoResult     // echoDelivered or echoCapsLock
	// Measured is false when the probe went out with the session in front:
	// the technique was not what delivered it, so it is not remembered.
	Measured bool
}

// runLadder probes the rungs in order with attempt, a new probe line each, and
// returns the first rung that delivers. A layout error ends it at once: the
// layout does not change with the technique. So does a rung probed with the
// session in front, which every technique sends the same way. An error from
// attempt (a refusal, the code gone) ends it too, with that error, except
// errTookFront: that rung is skipped, as one that did not deliver.
func runLadder(ctx context.Context, rungs []InputTechnique, newProbe func() (string, error), attempt probeAttempt) (ladderResult, error) {
	var tried []string
	for _, tech := range rungs {
		if err := ctx.Err(); err != nil {
			return ladderResult{}, err
		}
		probe, err := newProbe()
		if err != nil {
			return ladderResult{}, err
		}
		echo, inFront, err := attempt(ctx, tech, probe)
		if errors.Is(err, errTookFront) {
			Logf("host: probe line with %s: it brought the session to the front; your window was given back, and %s is not used in the background", tech, tech)
			Stats.Inc("type.probe.tookfront", 1)
			tried = append(tried, tech.String()+": brought the session to the front")
			continue
		}
		if err != nil {
			return ladderResult{}, err
		}
		r, differ := classifyEcho(probe, echo)
		Logf("host: probe line with %s: %s", tech, r)
		switch r {
		case echoDelivered, echoCapsLock:
			return ladderResult{Technique: tech, Result: r, Measured: !inFront}, nil
		case echoLayout:
			return ladderResult{}, &LayoutError{Differ: differ, Guess: guessLayout(differ)}
		}
		tried = append(tried, tech.String()+": "+r.String())
		if inFront {
			return ladderResult{}, fmt.Errorf("%w with the session in front (%s)", ErrNoTechnique, strings.Join(tried, "; "))
		}
	}
	return ladderResult{}, fmt.Errorf("%w (%s)", ErrNoTechnique, strings.Join(tried, "; "))
}
