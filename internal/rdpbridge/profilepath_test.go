package rdpbridge

import "testing"

func TestMaskProfiles(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{`C:\Users\jdoe\goui\shell\tmp\ps-1.ps1:6`, `~\goui\shell\tmp\ps-1.ps1:6`},
		{`c:/users/jdoe/x`, `~/x`},
		{`C:\Users\Jane Doe\x`, `~\x`},
		{`{"where":"clone C:\\Users\\jdoe\\.edgeai\\profiles"}`, `{"where":"clone ~\\.edgeai\\profiles"}`},
		{`{"home":"C:\\Users\\jdoe"}`, `{"home":"~"}`},
		{`cannot open C:\Users\jdoe for reading`, `cannot open ~ for reading`},
		{`'C:\Users\jdoe' and D:\data\x`, `'~' and D:\data\x`},
		{`C:\Users\jdoe…`, `~…`},
		{`C:\Users\Public\x C:\Users\Default`, `C:\Users\Public\x C:\Users\Default`},
		{`D:\data\Users list`, `D:\data\Users list`},
	} {
		if got := string(maskProfiles([]byte(c.in))); got != c.want {
			t.Errorf("maskProfiles(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestMaskResult(t *testing.T) {
	const p = `C:\Users\jdoe\x`
	for _, c := range []struct {
		name string
		op   uint8
		ok   bool
		want string
	}{
		{"shell error", ExecPS, false, `~\x`},
		{"job error", ExecJob, false, `~\x`},
		{"plugin output", ExecPlugin, true, `~\x`},
		{"shell output", ExecPS, true, p},
		{"disk reply", ExecDisk, true, p},
	} {
		r := maskResult(c.op, Result{OK: c.ok, Data: []byte(p)})
		if string(r.Data) != c.want {
			t.Errorf("%s: %q, want %q", c.name, r.Data, c.want)
		}
	}
}
