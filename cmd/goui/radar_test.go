package main

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRadarPage(t *testing.T) {
	h := radarPage("abc123")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != 200 {
		t.Fatalf("code = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{`content="abc123"`, "Today", "Flow map", "Timeline", "Reports", "/radar.js"} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self'") || !strings.Contains(csp, "connect-src 'self'") {
		t.Errorf("csp = %q", csp)
	}
	if len(radarJS) == 0 || len(radarHTML) == 0 {
		t.Error("the assets are not embedded")
	}
}
