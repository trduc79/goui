package shellx

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestFixLease(t *testing.T) {
	s, calls := newTestService(t, "az", func(c *Config) {
		c.BlobAllow = []BlobScope{{Account: "acct", Container: "raw"}}
		c.FixLease = true
		c.FixLeaseAllow = []BlobScope{{Account: "acct", Container: "raw", Prefix: "orders"}}
	})
	state := "leased"
	s.runAz = func(ctx context.Context, args []string) (procResult, error) {
		*calls = append(*calls, args)
		switch strings.Join(azPath(args), " ") {
		case "storage blob show":
			return procResult{Stdout: []byte(fmt.Sprintf(`{"name":"orders/f.csv","size":1,"modified":"2026-12-21T05:00:00Z","lease":"locked","state":%q}`, state))}, nil
		case "storage blob lease break":
			state = "broken"
			return procResult{Stdout: []byte(`{}`)}, nil
		}
		return procResult{Exit: 1, Stderr: "unexpected"}, nil
	}
	ctx := context.Background()
	kv := func(out []byte) map[string]string {
		t.Helper()
		_, rr := rows(t, out)
		m := map[string]string{}
		for _, r := range rr {
			m[fmt.Sprint(r[0])] = fmt.Sprint(r[1])
		}
		return m
	}

	// The preview shows the state and a token; nothing is broken yet.
	out, err := s.Recipe(ctx, recipeArg(t, "fix.lease", "acct/raw/orders/f.csv"))
	if err != nil {
		t.Fatal(err)
	}
	preview := kv(out)
	tok := preview["confirm"]
	if tok == "" || preview["state"] != "leased" || !strings.Contains(preview["preview"], "lease break") {
		t.Fatalf("preview = %v", preview)
	}
	if len(*calls) != 1 {
		t.Errorf("the preview already ran %d calls", len(*calls))
	}

	// A wrong token changes nothing.
	if _, err := s.Recipe(ctx, recipeArg(t, "fix.lease", "acct/raw/orders/f.csv", "confirm=00000000")); err == nil {
		t.Error("a wrong token was accepted")
	}
	if len(*calls) != 2 {
		t.Errorf("calls after a wrong token = %d", len(*calls))
	}

	// The right token breaks the lease and shows the after state.
	out, err = s.Recipe(ctx, recipeArg(t, "fix.lease", "acct/raw/orders/f.csv", "confirm="+tok))
	if err != nil {
		t.Fatal(err)
	}
	after := kv(out)
	if after["after_state"] != "broken" {
		t.Errorf("after = %v", after)
	}
	if len(*calls) != 5 || strings.Join(azPath((*calls)[3]), " ") != "storage blob lease break" {
		t.Errorf("calls = %v", *calls)
	}

	// Switched off, and outside the fix allowlist.
	s2, _ := newTestService(t, "az", nil)
	if _, err := s2.Recipe(ctx, recipeArg(t, "fix.lease", "acct/raw/orders/f.csv")); err == nil || !strings.Contains(err.Error(), "off") {
		t.Errorf("switched off = %v", err)
	}
	if _, err := s.Recipe(ctx, recipeArg(t, "fix.lease", "acct/raw/other/f.csv")); err == nil || !strings.Contains(err.Error(), "GOUI_FIX_LEASE_ALLOW") {
		t.Errorf("outside the fix allowlist = %v", err)
	}
}
