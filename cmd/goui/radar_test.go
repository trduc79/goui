package main

import (
	"net/http/httptest"
	"strings"
	"testing"

	"goui/internal/radar"
)

// The hub's mux serves the page at the root and the API under /api/radar/
// without a pattern conflict.
func TestRadarMuxRoutes(t *testing.T) {
	api, err := radar.NewAPI(t.TempDir(), "tok")
	if err != nil {
		t.Fatal(err)
	}
	defer api.Close()
	mux := radarMux(api, "tok")
	cases := []struct {
		path  string
		token bool
		code  int
	}{
		{"/", false, 200},
		{"/radar.js", false, 200},
		{"/api/radar/health", true, 200},
		{"/api/radar/health", false, 403},
		{"/nope", false, 404},
	}
	for _, c := range cases {
		req := httptest.NewRequest("GET", c.path, nil)
		if c.token {
			req.Header.Set("X-Radar-Token", "tok")
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != c.code {
			t.Errorf("%s (token %v) = %d, want %d", c.path, c.token, rec.Code, c.code)
		}
	}
}

func TestRadarPage(t *testing.T) {
	h := radarPage("abc123")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != 200 {
		t.Fatalf("code = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{`content="abc123"`, "Today", "Flow map", "Timeline", "Reports", "Review", "Columns", "Brief", "Alerts", "Warnings", `id="mapAt"`, `id="mapAtB"`, `id="mapGroup"`, `id="issues"`, `id="play"`, `id="colDS"`, `id="briefText"`, `id="warningList"`, "/radar.js"} {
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
	// A hostile token cannot break out of the meta tag.
	rec = httptest.NewRecorder()
	radarPage(`"><script>alert(1)</script>`).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	hostile := rec.Body.String()
	if strings.Contains(hostile, `content=""><script>`) || !strings.Contains(hostile, "&lt;script&gt;") {
		t.Errorf("the token was not escaped: %s", hostile[:min(200, len(hostile))])
	}
}
