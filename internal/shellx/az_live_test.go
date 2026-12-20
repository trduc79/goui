package shellx

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"goui/internal/shellreq"
)

// Opt-in: GOUI_TEST_AZ_LIVE=1 runs read-only az calls against the signed-in
// account of this machine. Only sizes and column names are logged, never
// names or ids of Azure resources.
func TestAzLive(t *testing.T) {
	if os.Getenv("GOUI_TEST_AZ_LIVE") != "1" {
		t.Skip("set GOUI_TEST_AZ_LIVE=1 to run against the signed-in Azure CLI")
	}
	if _, err := locateAz(""); err != nil {
		t.Skip("the Azure CLI is not installed here")
	}
	fams, _ := ParseFamilies("az")
	s, err := New(Config{Families: fams, Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	run := func(req shellreq.AzReq) ([]byte, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 110*time.Second)
		defer cancel()
		return s.Az(ctx, azArg(t, req))
	}
	t.Run("account list", func(t *testing.T) {
		out, err := run(shellreq.AzReq{Args: []string{"account", "list"}, Query: "[].{name:name,state:state}"})
		if err != nil {
			t.Fatal(err)
		}
		rep := decodeReply(t, out)
		t.Logf("%d bytes, cols=%v n=%v", len(out), rep["cols"], rep["n"])
	})
	t.Run("group list", func(t *testing.T) {
		out, err := run(shellreq.AzReq{Args: []string{"group", "list"}, Query: "[].{name:name,location:location}"})
		if err != nil {
			t.Fatal(err)
		}
		rep := decodeReply(t, out)
		t.Logf("%d bytes, cols=%v n=%v more=%v", len(out), rep["cols"], rep["n"], rep["more"])
	})
	t.Run("datafactory list", func(t *testing.T) {
		out, err := run(shellreq.AzReq{Args: []string{"datafactory", "list"}})
		if err != nil {
			// Without the datafactory extension the error must be the mapped one.
			t.Logf("error (expected when the extension is missing): %v", err)
			if !strings.Contains(err.Error(), "datafactory") && !strings.Contains(err.Error(), "extension") {
				t.Errorf("unmapped error: %v", err)
			}
			return
		}
		rep := decodeReply(t, out)
		t.Logf("%d bytes, cols=%v n=%v", len(out), rep["cols"], rep["n"])
	})
	t.Run("recipe adf.factories", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 110*time.Second)
		defer cancel()
		out, err := s.Recipe(ctx, `{"name":"adf.factories"}`)
		if err != nil {
			t.Logf("error (expected when the extension is missing): %v", err)
			if !strings.Contains(err.Error(), "datafactory") {
				t.Errorf("unmapped error: %v", err)
			}
			return
		}
		rep := decodeReply(t, out)
		t.Logf("%d bytes, cols=%v n=%v", len(out), rep["cols"], rep["n"])
	})
	t.Run("rest fast path", func(t *testing.T) {
		rs, err := New(Config{Families: fams, Dir: t.TempDir()}) // REST on
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
		defer cancel()
		t0 := time.Now()
		b, err := rs.arm(ctx, armReq{Method: "GET", Path: "/subscriptions/{sub}/providers/Microsoft.DataFactory/factories"})
		if err != nil {
			t.Fatalf("factories over REST: %v", err)
		}
		rows, _, err := azRows(b)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("factories in the default subscription: %d, in %v (token and subscription included)", len(rows), time.Since(t0).Round(time.Millisecond))
		if len(rows) == 0 {
			return
		}
		f := rows[0]
		t.Logf("factory keys: %v; properties keys: %v", f.keys, keysOf(f.vals["properties"]))
		id := str(f.vals["id"])
		parts := strings.Split(id, "/")
		var rg string
		for i, p := range parts {
			if strings.EqualFold(p, "resourceGroups") && i+1 < len(parts) {
				rg = parts[i+1]
			}
		}
		if _, err := rs.Ctx(ctx, `{"op":"set","kv":{"rg":"`+rg+`","df":"`+str(f.vals["name"])+`"}}`); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"adf.pipelines", "adf.triggers", "adf.linked", "adf.datasets", "adf.ir"} {
			t1 := time.Now()
			out, err := rs.Recipe(ctx, `{"name":"`+name+`"}`)
			if err != nil {
				t.Errorf("%s: %v", name, err)
				continue
			}
			rep := decodeReply(t, out)
			t.Logf("%s: n=%v cols=%v in %v", name, rep["n"], rep["cols"], time.Since(t1).Round(time.Millisecond))
		}
		t1 := time.Now()
		raw, err := rs.arm(ctx, armReq{Method: "POST", Path: "/subscriptions/{sub}/resourceGroups/" + rg + "/providers/Microsoft.DataFactory/factories/" + str(f.vals["name"]) + "/queryPipelineRuns",
			Body: map[string]any{"lastUpdatedAfter": time.Now().Add(-72 * time.Hour).UTC().Format("2006-01-02T15:04:05Z"), "lastUpdatedBefore": time.Now().UTC().Format("2006-01-02T15:04:05Z")}})
		if err != nil {
			t.Fatalf("runs over REST: %v", err)
		}
		runs, _, _ := azRows(raw)
		stat := map[string]int{}
		for _, r := range runs {
			stat[str(r.vals["status"])]++
		}
		t.Logf("runs in 72h: %d %v in %v", len(runs), stat, time.Since(t1).Round(time.Millisecond))
		if len(runs) > 0 {
			t.Logf("run keys: %v", runs[0].keys)
		}
		out, err := rs.Recipe(ctx, `{"name":"adf.runs","args":["since=72h"]}`)
		if err != nil {
			t.Fatalf("adf.runs: %v", err)
		}
		rep := decodeReply(t, out)
		t.Logf("adf.runs: n=%v cols=%v bytes=%d", rep["n"], rep["cols"], len(out))
		out, err = rs.Recipe(ctx, `{"name":"adf.health","args":["since=72h"]}`)
		if err != nil {
			t.Fatalf("adf.health: %v", err)
		}
		t.Logf("adf.health: %d bytes", len(out))
	})
}

func keysOf(v any) []string {
	if o, ok := v.(*obj); ok {
		return o.keys
	}
	return nil
}
