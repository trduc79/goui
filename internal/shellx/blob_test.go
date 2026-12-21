package shellx

import (
	"context"
	"strings"
	"testing"
	"time"
)

func blobSvc(t *testing.T, answers map[string]string) (*Service, *[][]string) {
	t.Helper()
	s, calls := newTestService(t, "az", func(c *Config) {
		c.BlobAllow = []BlobScope{{Account: "acct", Container: "raw", Prefix: "orders"}}
	})
	s.now = func() time.Time { return time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC) }
	s.runAz = func(ctx context.Context, args []string) (procResult, error) {
		*calls = append(*calls, args)
		key := strings.Join(azPath(args), " ")
		if out, ok := answers[key]; ok {
			return procResult{Stdout: []byte(out)}, nil
		}
		return procResult{Exit: 1, Stderr: "no answer for " + key}, nil
	}
	return s, calls
}

func TestBlobAllow(t *testing.T) {
	sc, err := LoadBlobAllow([]string{"GOUI_BLOB_ALLOW=acct/raw/orders, acct2/curated"})
	if err != nil || len(sc) != 2 {
		t.Fatalf("scopes = %v, %v", sc, err)
	}
	if !sc[0].Allows("orders/2026/f.csv") || sc[0].Allows("rawdata/x") || !sc[0].Allows("orders") {
		t.Errorf("prefix boundary is wrong: %+v", sc[0])
	}
	if !sc[1].Allows("anything/at/all") {
		t.Errorf("an empty prefix allows everything: %+v", sc[1])
	}
	for _, bad := range [][]string{
		{"GOUI_BLOB_ALLOW=acct"},
		{"GOUI_BLOB_ALLOW=ACCT/raw"},
		{"GOUI_BLOB_ALLOW=acct/Bad_Container"},
		{"GOUI_BLOB_ALLOW=acct/raw/../x$"},
	} {
		if _, err := LoadBlobAllow(bad); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
}

func TestBlobShow(t *testing.T) {
	s, calls := blobSvc(t, map[string]string{
		"storage blob show": `{"name":"orders/2026/f.csv","size":1234,"modified":"2026-12-21T05:00:00Z","lease":"locked","state":"leased","duration":"infinite","type":"text/csv"}`,
	})
	out, err := s.Recipe(context.Background(), recipeArg(t, "blob.show", "acct/raw/orders/2026/f.csv"))
	if err != nil {
		t.Fatal(err)
	}
	cols, rr := rows(t, out)
	if strings.Join(cols, ",") != "name,size,modified,lease,state,duration,type" || len(rr) != 1 || rr[0][0] != "orders/2026/f.csv" {
		t.Errorf("%v %v", cols, rr)
	}
	argv := strings.Join((*calls)[0], " ")
	for _, want := range []string{"storage blob show", "--account-name acct", "--container-name raw", "--name orders/2026/f.csv", "--auth-mode login"} {
		if !strings.Contains(argv, want) {
			t.Errorf("argv lacks %q: %s", want, argv)
		}
	}
	// Outside the allowlist: refused before az runs.
	if _, err := s.Recipe(context.Background(), recipeArg(t, "blob.show", "acct/raw/secrets/x")); err == nil || !strings.Contains(err.Error(), "allowlist") {
		t.Errorf("outside = %v", err)
	}
	if _, err := s.Recipe(context.Background(), recipeArg(t, "blob.show", "acct/raw")); err == nil || !strings.Contains(err.Error(), "needs a blob") {
		t.Errorf("no blob name = %v", err)
	}
	if len(*calls) != 1 {
		t.Errorf("az ran %d times", len(*calls))
	}
}

func TestBlobLeasedAndLS(t *testing.T) {
	list := `[{"name":"orders/a","size":10,"modified":"2026-12-21T05:00:00Z","lease":"locked","state":"leased"},
	          {"name":"orders/b","size":20,"modified":"2026-12-20T05:00:00Z","lease":"unlocked","state":"available"},
	          {"name":"orders/c","size":30,"modified":"2026-12-10T05:00:00Z","lease":"locked","state":"leased"}]`
	s, _ := blobSvc(t, map[string]string{"storage blob list": list})
	out, err := s.Recipe(context.Background(), recipeArg(t, "blob.leased", "acct/raw/orders"))
	if err != nil {
		t.Fatal(err)
	}
	_, rr := rows(t, out)
	if len(rr) != 2 || rr[0][0] != "orders/a" || rr[1][0] != "orders/c" {
		t.Errorf("leased = %v", rr)
	}
	out, err = s.Recipe(context.Background(), recipeArg(t, "blob.ls", "acct/raw/orders", "since=48h"))
	if err != nil {
		t.Fatal(err)
	}
	_, rr = rows(t, out)
	if len(rr) != 2 || rr[0][0] != "orders/a" || rr[1][0] != "orders/b" {
		t.Errorf("ls (newest first) = %v", rr)
	}
	// A prefix outside the allowlist is refused.
	if _, err := s.Recipe(context.Background(), recipeArg(t, "blob.ls", "acct/raw/orders", "prefix=elsewhere")); err == nil || !strings.Contains(err.Error(), "allowlist") {
		t.Errorf("outside prefix = %v", err)
	}
}
