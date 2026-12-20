package shellx

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"goui/internal/rdpbridge"
	"goui/internal/shellreq"
)

// startLinked connects a host session to an executor serving svc through the real
// link stack (framing, chunking, ack/resend) over an in-memory carrier.
func startLinked(t *testing.T, svc *Service) (*rdpbridge.HostSession, context.Context) {
	t.Helper()
	a, b, stop := rdpbridge.NewLoopback(rdpbridge.FaultConfig{Seed: 3})
	t.Cleanup(stop)
	la := rdpbridge.NewLink(a, rdpbridge.LinkOptions{Retransmit: 5 * time.Millisecond})
	lb := rdpbridge.NewLink(b, rdpbridge.LinkOptions{Retransmit: 5 * time.Millisecond})
	t.Cleanup(func() { la.Close() })
	t.Cleanup(func() { lb.Close() })
	host := rdpbridge.NewMessagePipe(la, 64)
	helper := rdpbridge.NewMessagePipe(lb, 64)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)

	exec := rdpbridge.NewExecutor()
	if svc.cfg.Has("az") {
		exec.Register(rdpbridge.ExecAz, svc.Az)
	}
	if svc.cfg.Has("ps") {
		exec.Register(rdpbridge.ExecPS, svc.PS)
	}
	exec.Register(rdpbridge.ExecCtx, svc.Ctx)
	go func() {
		if _, err := rdpbridge.HelperHandshake(ctx, helper, rdpbridge.Hello{Host: "RDP", Caps: 1 | rdpbridge.HelloCapShell, Ver: 1}); err == nil {
			_ = rdpbridge.HelperServe(ctx, helper, exec)
		}
	}()
	hs, err := rdpbridge.HostConnect(ctx, host, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { hs.Close() })
	return hs, ctx
}

func TestShellOpsOverTheLink(t *testing.T) {
	svc, calls := newTestService(t, "az", nil)
	hs, ctx := startLinked(t, svc)

	if got := hs.HelperHello().Caps & rdpbridge.HelloCapShell; got == 0 {
		t.Error("the shell capability bit did not reach the host")
	}

	call := func(op uint8, req any) (rdpbridge.Result, string) {
		t.Helper()
		b, _ := json.Marshal(req)
		res, err := hs.Call(ctx, op, string(b))
		if err != nil {
			t.Fatal(err)
		}
		return res, string(b)
	}

	if res, _ := call(rdpbridge.ExecCtx, shellreq.CtxReq{Op: "set", KV: map[string]string{"rg": "rg-data", "df": "adf-prod"}}); !res.OK {
		t.Fatalf("ctx set: %s", res.Data)
	}
	res, _ := call(rdpbridge.ExecAz, shellreq.AzReq{Args: []string{"datafactory", "pipeline", "list", "-g", "@rg", "--factory-name", "@df"}})
	if !res.OK {
		t.Fatalf("az: %s", res.Data)
	}
	rep := decodeReply(t, res.Data)
	if rep["n"].(float64) != 2 {
		t.Errorf("reply = %s", res.Data)
	}
	if want := "datafactory pipeline list -g rg-data --factory-name adf-prod -o json --only-show-errors"; len(*calls) != 1 || strings.Join((*calls)[0], " ") != want {
		t.Errorf("az was started with %v, want %q", *calls, want)
	}

	// A refused command comes back as an error result, and az never starts.
	res, _ = call(rdpbridge.ExecAz, shellreq.AzReq{Args: []string{"account", "get-access-token"}})
	if res.OK || !strings.Contains(string(res.Data), "token") || len(*calls) != 1 {
		t.Errorf("get-access-token: ok=%v %s calls=%d", res.OK, res.Data, len(*calls))
	}
	// The ps family was not switched on: the executor does not know the opcode.
	res, _ = call(rdpbridge.ExecPS, shellreq.PSReq{Script: "1"})
	if res.OK || !strings.Contains(string(res.Data), "not allowed") {
		t.Errorf("ps with the family off: ok=%v %s", res.OK, res.Data)
	}
}

// adfRuns builds what `az datafactory pipeline-run query-by-factory` really
// prints for n runs: every field of a run object, indented.
func syntheticADFRuns(n int) string {
	var runs []string
	for i := 0; i < n; i++ {
		status := "Succeeded"
		msg := "null"
		if i%7 == 0 {
			status = "Failed"
			msg = `"Operation on target Copy_Orders failed: ErrorCode=UserErrorSqlDWCopyCommandError,'Type=Microsoft.DataTransfer.Common.Shared.HybridDeliveryException,Message=Error happened when loading data into Azure Synapse Analytics.'"`
		}
		runs = append(runs, fmt.Sprintf(`    {
      "additionalProperties": {"runGroupId": "%[1]s", "isLatest": true},
      "annotations": [],
      "durationInMs": %[2]d,
      "invokedBy": {"id": "%[3]s", "invokedByType": "ScheduleTrigger", "name": "daily_0300", "pipelineName": null, "pipelineRunId": null},
      "isLatest": true,
      "lastUpdated": "2026-12-19T03:%02[4]d:44.1234567Z",
      "message": %[5]s,
      "parameters": {"loadDate": "2026-12-19"},
      "pipelineName": "pipeline_number_%03[4]d",
      "runDimension": null,
      "runEnd": "2026-12-19T03:%02[4]d:59.1234567Z",
      "runGroupId": "%[1]s",
      "runId": "%[1]s",
      "runStart": "2026-12-19T03:%02[4]d:12.7654321Z",
      "status": "%[6]s"
    }`, fmt.Sprintf("%08x-1111-2222-3333-4444555566%02d", 0xa1b2c3d4+i*977, i%100), 15000+i*371, fmt.Sprintf("%08x-aaaa-bbbb-cccc-ddddeeeeffff", 0x11111111+i), i%60, msg, status))
	}
	return "{\n  \"continuationToken\": null,\n  \"value\": [\n" + strings.Join(runs, ",\n") + "\n  ]\n}\n"
}

// The plan claims a 50-run answer shrinks from tens of KB to a couple of KB on the
// link. Measure it with the real code.
func TestWireSizeOfADFRuns(t *testing.T) {
	raw := syntheticADFRuns(50)
	svc, _ := newTestService(t, "az", nil)
	svc.runAz = func(ctx context.Context, args []string) (procResult, error) {
		return procResult{Stdout: []byte(raw)}, nil
	}
	hs, ctx := startLinked(t, svc)
	wire := func(req shellreq.AzReq) (int, int, map[string]any) {
		t.Helper()
		arg, _ := json.Marshal(req)
		res, err := hs.Call(ctx, rdpbridge.ExecAz, string(arg))
		if err != nil || !res.OK {
			t.Fatalf("az: %v %s", err, res.Data)
		}
		reqWire := len(rdpbridge.Pack(rdpbridge.Exec{ID: 1, Op: rdpbridge.ExecAz, Arg: string(arg)}.Encode()))
		resWire := len(rdpbridge.Pack(rdpbridge.Result{ID: 1, OK: true, Data: res.Data}.Encode()))
		return reqWire, resWire, decodeReply(t, res.Data)
	}

	base := []string{"datafactory", "pipeline-run", "query-by-factory", "-g", "@rg", "--factory-name", "@df"}
	_, _ = hs.Call(ctx, rdpbridge.ExecCtx, `{"op":"set","kv":{"rg":"rg-data","df":"adf-prod"}}`)

	// 1. The unprojected output: what az prints (50 runs, every field).
	reqB, resB, rep := wire(shellreq.AzReq{Args: base})
	t.Logf("az output as printed: %6d bytes (%d runs)", len(raw), 50)
	t.Logf("no projection:        request %3d B, reply %5d B on the link, %v rows sent of %v", reqB, resB, len(rep["rows"].([]any)), rep["n"])

	// 2. With the columns picked (what a recipe or --cols does).
	reqC, resC, rep := wire(shellreq.AzReq{Args: base, Opts: shellreq.Opts{Cols: []string{"pipelineName", "status", "runStart", "durationInMs", "runId", "message"}, MaxRows: 50, MaxBytes: 60 << 10}})
	t.Logf("columns picked:       request %3d B, reply %5d B on the link, %v rows sent of %v", reqC, resC, len(rep["rows"].([]any)), rep["n"])

	// 3. Only the failures' worth: a typical question ("what failed?") with the
	// default budget.
	reqD, resD, rep := wire(shellreq.AzReq{Args: base, Opts: shellreq.Opts{Cols: []string{"pipelineName", "status", "runStart", "runId"}}})
	t.Logf("default budget:       request %3d B, reply %5d B on the link, %v rows sent of %v, more=%v", reqD, resD, len(rep["rows"].([]any)), rep["n"], rep["more"])

	if resC*8 > len(raw) {
		t.Errorf("the reply (%d B) should be well under a quarter of az's output (%d B)", resC, len(raw))
	}
	if resD > 6<<10 {
		t.Errorf("a default-budget reply is %d bytes", resD)
	}
	if reqB > 16 {
		t.Errorf("the az request is %d bytes on the link", reqB)
	}
}
