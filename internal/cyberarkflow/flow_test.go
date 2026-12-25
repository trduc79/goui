package cyberarkflow

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"
)

func TestEdgeAIArgsPreviewDoesNotDownload(t *testing.T) {
	opts := Options{Account: "svc_example", VM: "VM-EXAMPLE01", Endpoint: "http://127.0.0.1:62809", Tab: "ABC"}
	args := edgeaiArgs(opts, true)
	for _, want := range []string{"--endpoint", "http://127.0.0.1:62809", "--tab", "ABC", "cyberark", "connect", "svc_example"} {
		if !slices.Contains(args, want) {
			t.Errorf("preview args %v missing %q", args, want)
		}
	}
	if slices.Contains(args, "--yes") || slices.Contains(args, "run") {
		t.Fatalf("preview args request work: %v", args)
	}
}

func TestLiveEdgeAIResultPath(t *testing.T) {
	exe := os.Getenv("GOUI_TEST_EDGEAI_EXE")
	if exe == "" {
		t.Skip("GOUI_TEST_EDGEAI_EXE is not set")
	}
	result, raw, err := runEdgeAI(context.Background(), Options{
		Account:  "svc_example",
		VM:       "VM-EXAMPLE01",
		Endpoint: "http://127.0.0.1:62809",
		Tab:      "2CAB1F81",
		Exe:      exe,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if result.Download.Download.Path == "" {
		matches := regexp.MustCompile(`"path"\s*:\s*"[^"]*"`).FindAll(raw, -1)
		t.Fatalf("path missing in %d-byte EdgeAI JSON; pathFields=%d sample=%q next=%q", len(raw), len(matches), matches[:min(3, len(matches))], result.Next)
	}
	t.Logf("parsed fresh RDP path from %d-byte EdgeAI JSON", len(raw))
}

func TestEdgeAIArgsConfirmUsesFreshRDPAllowlist(t *testing.T) {
	args := edgeaiArgs(Options{Account: "prod", VM: "vm-example02"}, false)
	for _, want := range []string{"--extension", ".rdp", "--pattern", `^vm-example02, PSM Address\.`, "cyberark", "run", "prod", "--yes"} {
		if !slices.Contains(args, want) {
			t.Errorf("confirmed args %v missing %q", args, want)
		}
	}
}

func TestParseEdgeRunDerivesPathFromVerifiedName(t *testing.T) {
	raw := json.RawMessage(`{"download":{"download":{"name":"session.rdp","saved":true}},"next":"ok"}`)
	result, _, err := parseEdgeRun(raw)
	if err != nil {
		t.Fatal(err)
	}
	if result.Download.Download.Path != filepath.Join("~", "Downloads", "session.rdp") {
		t.Fatalf("download path = %q", result.Download.Download.Path)
	}
}

func TestNormalizedRequiresPublicSafeAliasAndVM(t *testing.T) {
	for _, opts := range []Options{
		{Account: "", VM: "vm"},
		{Account: "prod", VM: ""},
		{Account: "Production", VM: "vm"},
		{Account: "real.username", VM: "vm"},
	} {
		if _, err := normalized(opts); err == nil {
			t.Errorf("normalized(%+v) succeeded", opts)
		}
	}
	if got, err := normalized(Options{Account: "svc_example", VM: " VM-EXAMPLE01 "}); err != nil || got.VM != "VM-EXAMPLE01" {
		t.Fatalf("normalized = %+v, %v", got, err)
	}
}

func TestParseEdgeRunDownloadPath(t *testing.T) {
	raw := json.RawMessage(`{"connect":{"vm":"VM-EXAMPLE01"},"download":{"download":{"name":"session.rdp","saved":true,"path":"~\\Downloads\\session.rdp"}},"next":"ok"}`)
	result, _, err := parseEdgeRun(raw)
	if err != nil {
		t.Fatal(err)
	}
	if result.Download.Download.Path != `~\Downloads\session.rdp` || !result.Download.Download.Saved {
		t.Fatalf("download = %+v", result.Download.Download)
	}
}

func TestWorkingDirUsesRepoAboveTools(t *testing.T) {
	root := filepath.Join(t.TempDir(), "edgeai")
	exe := filepath.Join(root, ".tools", "edgeai.exe")
	if got := workingDir(exe); got != root {
		t.Fatalf("workingDir = %q, want %q", got, root)
	}
}
