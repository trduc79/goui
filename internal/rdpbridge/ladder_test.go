package rdpbridge

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestLadderRungs(t *testing.T) {
	F, A, S, P := InputFocusMessages, InputAttachFocus, InputSendTimeout, InputPost
	for _, c := range []struct {
		name       string
		requested  InputTechnique
		remembered InputTechnique
		have       bool
		want       []InputTechnique
	}{
		{"auto, nothing remembered", InputTechniqueAuto, 0, false, []InputTechnique{F, A, S}},
		{"auto, focus remembered", InputTechniqueAuto, F, true, []InputTechnique{F, A, S}},
		{"auto, attach remembered", InputTechniqueAuto, A, true, []InputTechnique{A, F, S}},
		{"auto, sendtimeout remembered", InputTechniqueAuto, S, true, []InputTechnique{S, F, A}},
		{"auto, a stray auto in memory", InputTechniqueAuto, InputTechniqueAuto, true, []InputTechnique{F, A, S}},
		{"explicit attach: one probe", A, F, true, []InputTechnique{A}},
		{"explicit post: one probe, even outside the ladder", P, 0, false, []InputTechnique{P}},
	} {
		if got := ladderRungs(c.requested, c.remembered, c.have); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: rungs %v, want %v", c.name, got, c.want)
		}
	}
	// post and char are never rungs of the ladder itself.
	for _, tech := range ladderRungs(InputTechniqueAuto, 0, false) {
		if tech == InputPost || tech == InputChar {
			t.Errorf("the ladder tries %v", tech)
		}
	}
}

func TestStartTechnique(t *testing.T) {
	if got := startTechnique(InputTechniqueAuto, 0, false); got != InputFocusMessages {
		t.Errorf("auto, nothing remembered: %v, want focus", got)
	}
	if got := startTechnique(InputTechniqueAuto, InputSendTimeout, true); got != InputSendTimeout {
		t.Errorf("auto, sendtimeout remembered: %v", got)
	}
	if got := startTechnique(InputAttachFocus, InputSendTimeout, true); got != InputAttachFocus {
		t.Errorf("explicit attach: %v", got)
	}
}

func TestTechniqueMemory(t *testing.T) {
	var m techniqueMemory
	if _, ok := m.recall("mstsc.exe 10.0.1"); ok {
		t.Fatal("an empty memory recalls something")
	}
	m.remember("mstsc.exe 10.0.1", InputAttachFocus)
	m.remember("", InputSendTimeout)                  // unknown client: not remembered
	m.remember("msrdc.exe 1.2.3", InputTechniqueAuto) // a request, not a measurement
	if got, ok := m.recall("mstsc.exe 10.0.1"); !ok || got != InputAttachFocus {
		t.Fatalf("recall = %v, %v", got, ok)
	}
	if _, ok := m.recall("mstsc.exe 10.0.2"); ok {
		t.Fatal("another client version shares the memory")
	}
	if _, ok := m.recall(""); ok {
		t.Fatal("the unknown client was remembered")
	}
	if _, ok := m.recall("msrdc.exe 1.2.3"); ok {
		t.Fatal("auto was remembered")
	}
	m.remember("mstsc.exe 10.0.1", InputFocusMessages)
	if got, _ := m.recall("mstsc.exe 10.0.1"); got != InputFocusMessages {
		t.Fatalf("a later winner did not replace the memory: %v", got)
	}
}

func TestGuessLayout(t *testing.T) {
	azerty := []string{"a>q", "m>,", "q>a", "w>z", "z>w", "2>é", "3>\"", "4>'", "5>(", "6>-", "7>è"}
	if got := guessLayout(azerty); got != "AZERTY" {
		t.Errorf("AZERTY differences: %q", got)
	}
	if got := guessLayout([]string{"y>z", "z>y", "2>2"}); got != "QWERTZ" {
		t.Errorf("QWERTZ differences: %q", got)
	}
	if got := guessLayout([]string{"2>é"}); got != "" {
		t.Errorf("unknown differences: %q", got)
	}
}

func TestLayoutError(t *testing.T) {
	err := error(&LayoutError{Differ: []string{"a>q", "z>w"}, Guess: "AZERTY"})
	if !errors.Is(err, ErrKeyboardLayout) {
		t.Fatal("LayoutError is not ErrKeyboardLayout")
	}
	for _, want := range []string{"AZERTY", "a>q z>w", "-input foreground"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%q does not mention %q", err, want)
		}
	}
}

// fakeProbes answers each rung's probe the way its outcome says.
type fakeProbes struct {
	outcome map[InputTechnique]string // deliver, caps, layout, incomplete, none, refuse, front
	inFront bool
	tried   []InputTechnique
}

var errRefused = errors.New("refused")

func (f *fakeProbes) attempt(ctx context.Context, tech InputTechnique, probe string) (string, bool, error) {
	f.tried = append(f.tried, tech)
	switch f.outcome[tech] {
	case "deliver":
		return probe, f.inFront, nil
	case "caps":
		return strings.ToUpper(probe), f.inFront, nil
	case "layout":
		return strings.NewReplacer("a", "q", "z", "w", "2", "é").Replace(probe), f.inFront, nil
	case "incomplete":
		return probe[:10], f.inFront, nil
	case "refuse":
		return "", f.inFront, errRefused
	case "front": // the technique brought the session forward (attach in mstsc)
		return "", false, errTookFront
	}
	return "", f.inFront, nil
}

func TestRunLadder(t *testing.T) {
	F, A, S := InputFocusMessages, InputAttachFocus, InputSendTimeout
	rungs := []InputTechnique{F, A, S}
	for _, c := range []struct {
		name      string
		outcome   map[InputTechnique]string
		inFront   bool
		wantTech  InputTechnique
		wantRes   echoResult
		measured  bool
		wantErr   error
		wantTried []InputTechnique
	}{
		{"first rung delivers", map[InputTechnique]string{F: "deliver"}, false, F, echoDelivered, true, nil, []InputTechnique{F}},
		{"second rung delivers", map[InputTechnique]string{A: "deliver"}, false, A, echoDelivered, true, nil, []InputTechnique{F, A}},
		{"lost keys move on", map[InputTechnique]string{F: "incomplete", A: "none", S: "deliver"}, false, S, echoDelivered, true, nil, []InputTechnique{F, A, S}},
		{"caps lock is fine", map[InputTechnique]string{F: "caps"}, false, F, echoCapsLock, true, nil, []InputTechnique{F}},
		{"a layout ends it at once", map[InputTechnique]string{F: "layout", A: "deliver"}, false, 0, 0, false, ErrKeyboardLayout, []InputTechnique{F}},
		{"nothing delivers", map[InputTechnique]string{}, false, 0, 0, false, ErrNoTechnique, []InputTechnique{F, A, S}},
		{"a refusal ends it", map[InputTechnique]string{F: "refuse", A: "deliver"}, false, 0, 0, false, errRefused, []InputTechnique{F}},
		{"in front: delivered, but not measured", map[InputTechnique]string{F: "deliver"}, true, F, echoDelivered, false, nil, []InputTechnique{F}},
		{"in front: one probe is enough", map[InputTechnique]string{A: "deliver"}, true, 0, 0, false, ErrNoTechnique, []InputTechnique{F}},
		{"a rung that takes the front is skipped", map[InputTechnique]string{F: "none", A: "front", S: "deliver"}, false, S, echoDelivered, true, nil, []InputTechnique{F, A, S}},
		{"taking the front is never delivering", map[InputTechnique]string{A: "front"}, false, 0, 0, false, ErrNoTechnique, []InputTechnique{F, A, S}},
	} {
		f := &fakeProbes{outcome: c.outcome, inFront: c.inFront}
		res, err := runLadder(context.Background(), rungs, newProbeLine, f.attempt)
		if c.wantErr != nil {
			if !errors.Is(err, c.wantErr) {
				t.Errorf("%s: err %v, want %v", c.name, err, c.wantErr)
			}
		} else if err != nil {
			t.Errorf("%s: %v", c.name, err)
		} else if res.Technique != c.wantTech || res.Result != c.wantRes || res.Measured != c.measured {
			t.Errorf("%s: %+v, want %v/%v measured=%v", c.name, res, c.wantTech, c.wantRes, c.measured)
		}
		if !reflect.DeepEqual(f.tried, c.wantTried) {
			t.Errorf("%s: tried %v, want %v", c.name, f.tried, c.wantTried)
		}
	}
}

// The failure names every rung tried and what its probe showed.
func TestRunLadderNamesWhatItTried(t *testing.T) {
	f := &fakeProbes{outcome: map[InputTechnique]string{InputAttachFocus: "incomplete"}}
	_, err := runLadder(context.Background(), []InputTechnique{InputFocusMessages, InputAttachFocus}, newProbeLine, f.attempt)
	for _, want := range []string{"focus: not delivered", "attach: keys lost"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v does not mention %q", err, want)
		}
	}
}

// A rung that brought the session forward is named as such in the failure.
func TestRunLadderNamesARungThatTookTheFront(t *testing.T) {
	f := &fakeProbes{outcome: map[InputTechnique]string{InputAttachFocus: "front"}}
	_, err := runLadder(context.Background(), []InputTechnique{InputAttachFocus}, newProbeLine, f.attempt)
	if !errors.Is(err, ErrNoTechnique) || !strings.Contains(err.Error(), "attach: brought the session to the front") {
		t.Fatalf("err %v", err)
	}
}

// Each rung gets its own probe line, so a late echo of an earlier one is never
// taken for the current one.
func TestRunLadderUsesANewProbePerRung(t *testing.T) {
	var probes []string
	attempt := func(ctx context.Context, tech InputTechnique, probe string) (string, bool, error) {
		probes = append(probes, probe)
		if len(probes) == 2 {
			return probes[0], false, nil // the first rung's line, arriving late
		}
		return "", false, nil
	}
	_, err := runLadder(context.Background(), []InputTechnique{InputFocusMessages, InputAttachFocus}, newProbeLine, attempt)
	if !errors.Is(err, ErrNoTechnique) {
		t.Fatalf("a late echo of another probe was taken as delivered: %v", err)
	}
	if len(probes) != 2 || probes[0] == probes[1] {
		t.Fatalf("probes %q: want two different lines", probes)
	}
}

func TestRunLadderStopsWithTheContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	f := &fakeProbes{}
	if _, err := runLadder(ctx, []InputTechnique{InputFocusMessages}, newProbeLine, f.attempt); !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v, want canceled", err)
	}
	if len(f.tried) != 0 {
		t.Fatalf("probed %v after the context ended", f.tried)
	}
}
