package applink

import (
	"context"
	"errors"
	"strings"
	"testing"

	"goui/internal/inputmode"
)

func backends(p Plan) []Backend {
	var out []Backend
	for _, c := range p.Candidates {
		out = append(out, c.Backend)
	}
	return out
}

func equalBackends(a []Backend, b ...Backend) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestPlanPrefersBackground(t *testing.T) {
	r := Default()
	// Native Slack read is brief, web read is background.
	p, err := r.Plan(Request{App: "slack", Capability: CapRead, MaxMode: inputmode.Background})
	if err != nil {
		t.Fatal(err)
	}
	if got := backends(p); !equalBackends(got, Web) {
		t.Fatalf("candidates = %v; want [web]", got)
	}
	if p.Candidates[0].Mode != inputmode.Background {
		t.Errorf("mode = %s", p.Candidates[0].Mode)
	}
	if len(p.Skipped) == 0 || !strings.Contains(skipSummary(p.Skipped), "native needs brief") {
		t.Errorf("skipped = %+v", p.Skipped)
	}
}

func TestPlanPreferAndFallback(t *testing.T) {
	r := Default()
	p, err := r.Plan(Request{App: "slack", Capability: CapRead, Prefer: Native, AllowFallback: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := backends(p); !equalBackends(got, Native, Web) {
		t.Fatalf("candidates = %v; want [native web]", got)
	}
}

func TestPlanPreferWithoutFallback(t *testing.T) {
	r := Default()
	p, err := r.Plan(Request{App: "slack", Capability: CapRead, Prefer: Native})
	if err != nil {
		t.Fatal(err)
	}
	if got := backends(p); !equalBackends(got, Native) {
		t.Fatalf("candidates = %v; want [native]", got)
	}
}

func TestPlanPreferFilteredOut(t *testing.T) {
	r := Default()
	// Native read is brief, so a background-only request drops it. Without
	// fallback that must be an error, not a silent switch to web.
	_, err := r.Plan(Request{App: "slack", Capability: CapRead, Prefer: Native, MaxMode: inputmode.Background})
	if err == nil || !strings.Contains(err.Error(), "preferred backend native") {
		t.Fatalf("err = %v", err)
	}
	// With fallback it is fine and web is the only candidate.
	p, err := r.Plan(Request{App: "slack", Capability: CapRead, Prefer: Native, MaxMode: inputmode.Background, AllowFallback: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := backends(p); !equalBackends(got, Web) {
		t.Fatalf("candidates = %v; want [web]", got)
	}
}

func TestPlanTieBreakNativeFirst(t *testing.T) {
	r := Default()
	p, err := r.Plan(Request{App: "teams", Capability: CapSearch, MaxMode: inputmode.Background, AllowFallback: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := backends(p); !equalBackends(got, Native, Web) {
		t.Fatalf("candidates = %v; want [native web]", got)
	}
}

func TestPlanUnavailable(t *testing.T) {
	r := Default()
	_, err := r.Plan(Request{App: "slack", Capability: CapRead, MaxMode: inputmode.Background, Unavailable: []Backend{Web}})
	if err == nil || !strings.Contains(err.Error(), "web unavailable") {
		t.Fatalf("err = %v", err)
	}
	p, err := r.Plan(Request{App: "slack", Capability: CapRead, Unavailable: []Backend{Web}})
	if err != nil {
		t.Fatal(err)
	}
	if got := backends(p); !equalBackends(got, Native) {
		t.Fatalf("candidates = %v; want [native]", got)
	}
}

func TestPlanAliasAndMutating(t *testing.T) {
	r := Default()
	p, err := r.Plan(Request{App: "mail", Capability: CapRead})
	if err != nil {
		t.Fatal(err)
	}
	if p.App != "outlook" || !equalBackends(backends(p), Web) {
		t.Fatalf("plan = %+v", p)
	}
	p, err = r.Plan(Request{App: "slack", Capability: CapSend})
	if err != nil {
		t.Fatal(err)
	}
	if !p.Candidates[0].Mutating {
		t.Error("send should be mutating")
	}
}

func TestPlanErrors(t *testing.T) {
	r := Default()
	for _, req := range []Request{
		{App: "nope", Capability: CapRead},
		{App: "slack"},
		{App: "slack", Capability: "fly"},
		{App: "slack", Capability: CapRead, Prefer: "cloud"},
		{App: "slack", Capability: CapRead, MaxMode: "sometimes"},
		{App: "slack", Capability: CapRead, Unavailable: []Backend{"cloud"}},
	} {
		if _, err := r.Plan(req); err == nil {
			t.Errorf("Plan(%+v) did not fail", req)
		}
	}
}

func TestParseModeAndBackend(t *testing.T) {
	if m, err := ParseMode(" BACKGROUND "); err != nil || m != inputmode.Background {
		t.Errorf("ParseMode = %q, %v", m, err)
	}
	if m, err := ParseMode(""); err != nil || m != "" {
		t.Errorf("ParseMode empty = %q, %v", m, err)
	}
	if _, err := ParseMode("loud"); err == nil {
		t.Error("bad mode accepted")
	}
	if b, err := ParseBackend("WEB"); err != nil || b != Web {
		t.Errorf("ParseBackend = %q, %v", b, err)
	}
	if _, err := ParseBackend("cloud"); err == nil {
		t.Error("bad backend accepted")
	}
}

func TestRunFallsBackAfterReadError(t *testing.T) {
	r := Default()
	execs := map[Backend]Executor{
		Native: func(ctx context.Context, c Candidate) (any, error) { return nil, errors.New("native broke") },
		Web:    func(ctx context.Context, c Candidate) (any, error) { return "ok", nil },
	}
	res, err := r.Run(context.Background(), Request{App: "slack", Capability: CapRead, Prefer: Native, AllowFallback: true}, execs)
	if err != nil {
		t.Fatal(err)
	}
	if res.Backend != Web || res.Value != "ok" {
		t.Fatalf("result = %+v", res)
	}
	if len(res.Attempts) != 2 || res.Attempts[0].Error == "" {
		t.Fatalf("attempts = %+v", res.Attempts)
	}
}

func TestRunStopsAfterMutatingError(t *testing.T) {
	r := mutatingPair(t)
	calls := 0
	execs := map[Backend]Executor{
		Native: func(ctx context.Context, c Candidate) (any, error) { calls++; return nil, errors.New("half done") },
		Web:    func(ctx context.Context, c Candidate) (any, error) { calls++; return "sent", nil },
	}
	_, err := r.Run(context.Background(), Request{App: "x", Capability: CapSend, AllowFallback: true}, execs)
	if err == nil || !strings.Contains(err.Error(), "half done") {
		t.Fatalf("err = %v", err)
	}
	if calls != 1 {
		t.Fatalf("calls = %d; want 1 (no fallback after a mutating failure)", calls)
	}
}

func TestRunFallbackOnMutatingWhenAllowed(t *testing.T) {
	r := mutatingPair(t)
	execs := map[Backend]Executor{
		Native: func(ctx context.Context, c Candidate) (any, error) { return nil, errors.New("half done") },
		Web:    func(ctx context.Context, c Candidate) (any, error) { return "sent", nil },
	}
	res, err := r.Run(context.Background(), Request{App: "x", Capability: CapSend, AllowFallback: true, FallbackOnError: true}, execs)
	if err != nil {
		t.Fatal(err)
	}
	if res.Backend != Web {
		t.Fatalf("result = %+v", res)
	}
}

func TestRunSkipsMissingExecutor(t *testing.T) {
	r := Default()
	execs := map[Backend]Executor{
		Web: func(ctx context.Context, c Candidate) (any, error) { return "ok", nil },
	}
	// Both backends are candidates; native has no executor, so web runs.
	res, err := r.Run(context.Background(), Request{App: "slack", Capability: CapRead, Prefer: Native, AllowFallback: true}, execs)
	if err != nil {
		t.Fatal(err)
	}
	if res.Backend != Web || len(res.Attempts) != 2 || res.Attempts[0].Skipped != "no executor" {
		t.Fatalf("result = %+v", res)
	}
}

func TestPlanNoVariantSkipReason(t *testing.T) {
	r := Default()
	p, err := r.Plan(Request{App: "powerbi", Capability: CapRead})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(skipSummary(p.Skipped), "native no native variant") {
		t.Errorf("skipped = %+v", p.Skipped)
	}
	_, err = r.Plan(Request{App: "powerbi", Capability: CapRead, Prefer: Native})
	if err == nil || !strings.Contains(err.Error(), "preferred backend native") {
		t.Fatalf("err = %v", err)
	}
}

func TestActIsMutating(t *testing.T) {
	s, ok := Default().Support("slack", Native, CapAct)
	if !ok || !s.Mutating {
		t.Fatalf("act = %+v, %v; want mutating", s, ok)
	}
}

func TestRunAllFail(t *testing.T) {
	r := Default()
	execs := map[Backend]Executor{
		Native: func(ctx context.Context, c Candidate) (any, error) { return nil, errors.New("n") },
		Web:    func(ctx context.Context, c Candidate) (any, error) { return nil, errors.New("w") },
	}
	_, err := r.Run(context.Background(), Request{App: "slack", Capability: CapRead, AllowFallback: true}, execs)
	if err == nil || !strings.Contains(err.Error(), "native: n") || !strings.Contains(err.Error(), "web: w") {
		t.Fatalf("err = %v", err)
	}
}

func TestRunNoExecutor(t *testing.T) {
	r := Default()
	_, err := r.Run(context.Background(), Request{App: "slack", Capability: CapRead}, nil)
	if err == nil || !strings.Contains(err.Error(), "no executor") {
		t.Fatalf("err = %v", err)
	}
}

func TestRunStopsOnCancelledContext(t *testing.T) {
	r := Default()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	execs := map[Backend]Executor{
		Native: func(ctx context.Context, c Candidate) (any, error) { return "should not run", nil },
	}
	_, err := r.Run(ctx, Request{App: "slack", Capability: CapRead}, execs)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v; want context.Canceled", err)
	}
}

// mutatingPair is a registry where both backends can send (mutating).
func mutatingPair(t *testing.T) *Registry {
	t.Helper()
	r, err := New(
		[]App{{Name: "x", Native: "X desktop", Web: "X web"}},
		[]Support{
			mutating("x", Native, CapSend, inputmode.Background, ""),
			mutating("x", Web, CapSend, inputmode.Background, ""),
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	return r
}
