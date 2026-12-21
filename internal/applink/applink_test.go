package applink

import (
	"strings"
	"testing"

	"goui/internal/inputmode"
)

func TestDefaultRegistryIsValid(t *testing.T) {
	r := Default()
	if len(r.Apps()) == 0 || len(r.Entries()) == 0 {
		t.Fatal("default registry is empty")
	}
	for _, a := range r.Apps() {
		if got := r.Supports(a.Name); len(got) == 0 {
			t.Errorf("%s has no support entries", a.Name)
		}
	}
}

func TestDefaultLinkPairs(t *testing.T) {
	r := Default()
	for _, name := range []string{"slack", "teams"} {
		a, ok := r.App(name)
		if !ok {
			t.Fatalf("%s missing", name)
		}
		if a.Native == "" || a.Web == "" {
			t.Errorf("%s should be linked on both sides: %+v", name, a)
		}
	}
	if _, ok := r.Support("slack", Native, CapRead); !ok {
		t.Error("slack native read missing")
	}
	if _, ok := r.Support("slack", Web, CapRead); !ok {
		t.Error("slack web read missing")
	}
}

func TestAliasResolves(t *testing.T) {
	r := Default()
	for _, name := range []string{"mail", "MAIL", " Outlook "} {
		a, ok := r.App(name)
		if !ok || a.Name != "outlook" {
			t.Errorf("App(%q) = %+v, %v; want outlook", name, a, ok)
		}
	}
	if _, ok := r.App("nope"); ok {
		t.Error("unknown app resolved")
	}
}

func TestMatrixFilter(t *testing.T) {
	m := Default().Matrix()
	got, err := m.Filter("MAIL")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Apps) != 1 || got.Apps[0].Name != "outlook" {
		t.Fatalf("filter apps = %+v", got.Apps)
	}
	for _, s := range got.Supports {
		if s.App != "outlook" {
			t.Errorf("filter kept %s", s.App)
		}
	}
	if _, err := m.Filter("nope"); err == nil {
		t.Error("filter of an unknown app did not fail")
	}
}

func TestMatrixRendering(t *testing.T) {
	got, err := Default().Matrix().Filter("slack")
	if err != nil {
		t.Fatal(err)
	}
	text := got.Text()
	for _, want := range []string{"slack", "native", "web", "read", "background", "brief"} {
		if !strings.Contains(text, want) {
			t.Errorf("text output misses %q:\n%s", want, text)
		}
	}
	md := got.Markdown()
	if !strings.Contains(md, "| App | Backend |") || !strings.Contains(md, "| slack |") {
		t.Errorf("markdown output looks wrong:\n%s", md)
	}
}

func TestValidateRejects(t *testing.T) {
	goodApp := App{Name: "x", Native: "X desktop", Web: "X on the web"}
	goodSup := sup("x", Native, CapRead, inputmode.Background, "")
	tests := []struct {
		name     string
		apps     []App
		supports []Support
		want     string
	}{
		{"no variant", []App{{Name: "x"}}, []Support{goodSup}, "neither a native nor a web variant"},
		{"duplicate name", []App{goodApp, goodApp}, []Support{goodSup}, "used by both"},
		{"duplicate alias", []App{
			goodApp,
			{Name: "y", Aliases: []string{"x"}, Native: "Y"},
		}, []Support{goodSup, sup("y", Native, CapRead, inputmode.Background, "")}, "used by both"},
		{"unknown app", []App{goodApp}, []Support{sup("z", Native, CapRead, inputmode.Background, "")}, "unknown app"},
		{"bad backend", []App{goodApp}, []Support{{App: "x", Backend: "cloud", Capability: CapRead, Mode: inputmode.Background}}, "unknown backend"},
		{"bad mode", []App{goodApp}, []Support{{App: "x", Backend: Native, Capability: CapRead, Mode: "sometimes"}}, "unknown mode"},
		{"empty capability", []App{goodApp}, []Support{{App: "x", Backend: Native, Capability: " ", Mode: inputmode.Background}}, "capability is empty"},
		{"native not declared", []App{{Name: "x", Web: "X web"}}, []Support{goodSup}, "no native variant"},
		{"web not declared", []App{{Name: "x", Native: "X desktop"}}, []Support{sup("x", Web, CapRead, inputmode.Background, "")}, "no web variant"},
		{"duplicate support", []App{goodApp}, []Support{goodSup, goodSup}, "duplicate support"},
		{"no supports", []App{goodApp}, nil, "no capability entries"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := New(tt.apps, tt.supports)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v; want it to mention %q", err, tt.want)
			}
		})
	}
}

func TestValidateRejectsDuplicateThroughAlias(t *testing.T) {
	_, err := New(
		[]App{{Name: "x", Aliases: []string{"ex"}, Native: "X desktop"}},
		[]Support{
			sup("x", Native, CapRead, inputmode.Background, ""),
			sup("EX", Native, CapRead, inputmode.Brief, ""),
		},
	)
	if err == nil || !strings.Contains(err.Error(), "duplicate support") {
		t.Fatalf("err = %v", err)
	}
}

func TestMarkdownEscapesPipes(t *testing.T) {
	r, err := New(
		[]App{{Name: "x", Native: "X|desktop"}},
		[]Support{sup("x", Native, CapRead, inputmode.Background, "a|b")},
	)
	if err != nil {
		t.Fatal(err)
	}
	md := r.Matrix().Markdown()
	if strings.Contains(md, "a|b") || !strings.Contains(md, "a/b") {
		t.Errorf("markdown not escaped:\n%s", md)
	}
}

func TestNewAcceptsConsistentTable(t *testing.T) {
	r, err := New(
		[]App{{Name: "x", Aliases: []string{"ex"}, Native: "X desktop", Web: "X web"}},
		[]Support{
			sup("x", Native, CapRead, inputmode.Background, ""),
			sup("ex", Web, CapRead, inputmode.Brief, ""),
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := r.Support("x", Web, CapRead); !ok {
		t.Error("web read missing")
	}
}
