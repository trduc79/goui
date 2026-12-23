package radar

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestConfigSaveRejectsStaleEditor(t *testing.T) {
	api, err := NewAPI(t.TempDir(), "tok")
	if err != nil {
		t.Fatal(err)
	}
	defer api.Close()
	request := func(method, etag, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "/api/radar/config/commitments", strings.NewReader(body))
		r.Header.Set("X-Radar-Token", "tok")
		if etag != "" {
			r.Header.Set("If-Match", etag)
		}
		w := httptest.NewRecorder()
		api.Handler().ServeHTTP(w, r)
		return w
	}
	etag := request(http.MethodGet, "", "").Header().Get("ETag")
	if etag == "" {
		t.Fatal("configuration read has no version")
	}
	body := `{"reason":"reviewed","value":{"commitments":[{"id":"orders","ds":"sql:orders","every":"1d"}]}}`
	if w := request(http.MethodPost, etag, body); w.Code != http.StatusOK {
		t.Fatalf("first save: %d %s", w.Code, w.Body.String())
	}
	if w := request(http.MethodPost, etag, `{"reason":"stale","value":{"commitments":[]}}`); w.Code != http.StatusPreconditionFailed {
		t.Fatalf("stale save was accepted: %d %s", w.Code, w.Body.String())
	}
	if w := request(http.MethodGet, "", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"id":"orders"`) {
		t.Fatalf("stale save changed config: %d %s", w.Code, w.Body.String())
	}
}
