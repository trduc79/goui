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
}
