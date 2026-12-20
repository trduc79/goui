package shellx

import (
	"strings"
	"testing"
)

func TestRedactAdditions(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		// A SAS signature lives in the query string: keep host and path only.
		{"GET https://acct.blob.core.windows.net/raw/f.csv?sv=2020&sig=abc123 ok",
			"GET https://acct.blob.core.windows.net/raw/f.csv ok"},
		{"(url 'https://api.example/v2/orders?key=SECRET')",
			"(url 'https://api.example/v2/orders')"},
		// Secrets in headers and assignments.
		{"Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.payload", "Authorization: Bearer ***"},
		{"AccountKey=abc+/def==;EndpointSuffix=core.windows.net", "AccountKey=***;EndpointSuffix=core.windows.net"},
		{"Password=hunter2;Server=x", "Password=***;Server=x"},
		// A duplicate key message quotes a data value.
		{"The duplicate key value is (12345).", "The duplicate key value is (?)."},
		// Long digit runs are masked; short ones (dates, ids) are not.
		{"account 123456789012345678", "account ########"},
		{"id 12345 at 03:12:44 on 2026-12-19", "id 12345 at 03:12:44 on 2026-12-19"},
	} {
		if got := Redact(c.in); got != c.want {
			t.Errorf("Redact(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestRedactTraceCutsLines(t *testing.T) {
	long := strings.Repeat("x", 500)
	in := "line one short\n" + long + "\nsecret at https://h.example/p?sig=SECRET"
	out := RedactTrace(in)
	lines := strings.Split(out, "\n")
	if len(lines) != 3 {
		t.Fatalf("lines = %d", len(lines))
	}
	if len([]rune(lines[1])) != maxTraceLine+1 || !strings.HasSuffix(lines[1], "…") {
		t.Errorf("the long line was not cut: %d runes", len([]rune(lines[1])))
	}
	if strings.Contains(out, "sig=") {
		t.Errorf("query string kept: %q", out)
	}
	if !strings.HasPrefix(out, "line one short") {
		t.Errorf("short line changed: %q", lines[0])
	}
}
