package shellx

import (
	"context"
	"strings"
	"testing"
	"time"

	"goui/internal/shellreq"
)

// `az version` reads no account and needs no network, so it can run for real
// wherever the Azure CLI is installed. It checks the whole route: the
// allowlist, the direct start of az's Python (no cmd.exe), the environment, the
// JSON output and the columnar reply.
func TestAzVersionForReal(t *testing.T) {
	tool, err := locateAz("")
	if err != nil {
		t.Skip("the Azure CLI is not installed here")
	}
	fams, _ := ParseFamilies("az")
	s, err := New(Config{Families: fams, Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	out, err := s.Az(ctx, azArg(t, shellreq.AzReq{Args: []string{"version"}}))
	if err != nil {
		t.Fatalf("az version (%+v): %v", tool, err)
	}
	rep := decodeReply(t, out)
	if !strings.Contains(string(out), "azure-cli") || strings.Join(toStrings(rep["cols"]), ",") != "key,value" {
		t.Errorf("reply = %s", out)
	}
	t.Logf("az version through %s (cmd.exe: %v): %d bytes", tool.exe, tool.viaCmd, len(out))

	// A JMESPath query with quotes and a pipe must survive: that is the reason az
	// is started directly.
	out, err = s.Az(ctx, azArg(t, shellreq.AzReq{Args: []string{"version"}, Query: `{core:"azure-cli-core"} | @`}))
	if tool.viaCmd {
		if err == nil {
			t.Error("a query with | and \" went through cmd.exe")
		}
		return
	}
	if err != nil || !strings.Contains(string(out), `"core"`) {
		t.Errorf("query reply = %s, %v", out, err)
	}
}
