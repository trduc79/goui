package shellx

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"goui/internal/shellreq"
)

// bigList is an az answer of n rows.
func bigList(n int) string {
	var b strings.Builder
	b.WriteString("[")
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		status := "Succeeded"
		if i%5 == 0 {
			status = "Failed"
		}
		fmt.Fprintf(&b, `{"name":"pipe_%03d","status":"%s","n":%d,"start":"2026-03-10T08:%02d:00Z","msg":"%s"}`, i, status, i, i%60, strings.Repeat("x", 40))
	}
	b.WriteString("]")
	return b.String()
}

func jobSvc(t *testing.T, mod func(*Config)) *Service {
	t.Helper()
	s, _ := newTestService(t, "az", func(c *Config) {
		c.JobWait = 150 * time.Millisecond
		if mod != nil {
			mod(c)
		}
	})
	return s
}

func azCall(t *testing.T, opts shellreq.Opts, args ...string) string {
	t.Helper()
	return azArg(t, shellreq.AzReq{Args: args, Opts: opts})
}

func jobsOnDisk(s *Service) int {
	ents, _ := os.ReadDir(filepath.Join(s.cfg.Dir, "jobs"))
	return len(ents)
}

func TestJobInlineLeavesNothingBehind(t *testing.T) {
	s := jobSvc(t, nil)
	s.runAz = func(ctx context.Context, args []string) (procResult, error) {
		return procResult{Stdout: []byte(bigList(3))}, nil
	}
	h := s.Jobbed("az", s.Az)
	out, err := h(context.Background(), azCall(t, shellreq.Opts{}, "datafactory", "pipeline", "list", "-g", "r", "--factory-name", "f"))
	if err != nil {
		t.Fatal(err)
	}
	rep := decodeReply(t, out)
	if _, has := rep["job"]; has || rep["n"].(float64) != 3 {
		t.Errorf("reply = %s", out)
	}
	if n := jobsOnDisk(s); n != 0 {
		t.Errorf("%d job folders left", n)
	}
	// The handler saw a big budget and no projection, and audited the caller's hash.
	var seen string
	s.runAz = func(ctx context.Context, args []string) (procResult, error) {
		return procResult{Stdout: []byte(`[]`)}, nil
	}
	orig := azCall(t, shellreq.Opts{Cols: []string{"name"}, MaxRows: 3}, "datafactory", "list")
	inner, caller, ok := bigArg(orig)
	if !ok || caller.MaxRows != 3 || len(caller.Cols) != 1 || strings.Contains(inner, `"cols"`) || !strings.Contains(inner, `"max_rows":5000`) {
		t.Errorf("bigArg = %s %+v %v", inner, caller, ok)
	}
	_ = seen
	ctx := context.WithValue(context.Background(), argSHAKey{}, "abc")
	if argSHA(ctx, "x") != "abc" || argSHA(context.Background(), "x") != sha("x") {
		t.Error("argSHA")
	}
}

func TestJobKeepsWhatDidNotFit(t *testing.T) {
	s := jobSvc(t, nil)
	s.runAz = func(ctx context.Context, args []string) (procResult, error) {
		return procResult{Stdout: []byte(bigList(100))}, nil
	}
	h := s.Jobbed("az", s.Az)
	out, err := h(context.Background(), azCall(t, shellreq.Opts{MaxRows: 10, Cols: []string{"name", "status", "n"}}, "datafactory", "pipeline", "list", "-g", "r", "--factory-name", "f"))
	if err != nil {
		t.Fatal(err)
	}
	rep := decodeReply(t, out)
	id := int(rep["job"].(float64))
	cols, rr := rows(t, out)
	if id == 0 || rep["more"] != true || rep["n"].(float64) != 100 || len(rr) != 10 || strings.Join(cols, ",") != "name,status,n" {
		t.Fatalf("reply = %s", out)
	}
	get := func(r shellreq.JobReq) ([]string, [][]any, map[string]any) {
		r.Op, r.ID = shellreq.JobGet, id
		b, _ := json.Marshal(r)
		o, err := s.Job(context.Background(), string(b))
		if err != nil {
			t.Fatalf("%+v: %v", r, err)
		}
		c, rr := rows(t, o)
		return c, rr, decodeReply(t, o)
	}
	// Page on: rows 10..14.
	_, rr, _ = get(shellreq.JobReq{From: 10, Opts: shellreq.Opts{MaxRows: 5, Cols: []string{"name"}}})
	if len(rr) != 5 || rr[0][0] != "pipe_010" {
		t.Errorf("page = %v", rr)
	}
	// Filter and sort without running anything again.
	calls := 0
	s.runAz = func(ctx context.Context, args []string) (procResult, error) { calls++; return procResult{}, nil }
	cols, rr, meta := get(shellreq.JobReq{Where: []string{"status=failed", "n>50"}, Sort: "-n", Opts: shellreq.Opts{MaxRows: 100, Cols: []string{"n", "status"}}})
	if calls != 0 || meta["n"].(float64) != 9 || fmt.Sprint(rr[0]) != "[95 Failed]" || fmt.Sprint(rr[8]) != "[55 Failed]" || strings.Join(cols, ",") != "n,status" {
		t.Errorf("filtered: calls=%d n=%v rows=%v", calls, meta["n"], rr)
	}
	_, rr, _ = get(shellreq.JobReq{Where: []string{"name~_09"}, Opts: shellreq.Opts{MaxRows: 100}})
	if len(rr) != 10 {
		t.Errorf("contains: %d rows", len(rr))
	}
	cols, rr, _ = get(shellreq.JobReq{Sum: "n", Where: []string{"status=Failed"}})
	if strings.Join(cols, ",") != "sum_n,n" || fmt.Sprint(rr[0]) != "[950 20]" { // 0+5+...+95
		t.Errorf("sum = %v %v", cols, rr)
	}
	for _, bad := range []shellreq.JobReq{
		{Where: []string{"nope=1"}}, {Where: []string{"status"}}, {Where: []string{"n>x"}}, {Sort: "nope"}, {Sum: "status"},
	} {
		bad.Op, bad.ID = shellreq.JobGet, id
		b, _ := json.Marshal(bad)
		if _, err := s.Job(context.Background(), string(b)); err == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
	// list, status, drop
	b, _ := s.Job(context.Background(), `{"op":"list"}`)
	if _, lr := rows(t, b); len(lr) != 1 || fmt.Sprint(lr[0][0]) != fmt.Sprint(id) || lr[0][1] != "ok" {
		t.Errorf("list = %v", lr)
	}
	b, _ = s.Job(context.Background(), fmt.Sprintf(`{"op":"status","id":%d}`, id))
	if !strings.Contains(string(b), `"state"`) || !strings.Contains(string(b), `"ok"`) {
		t.Errorf("status = %s", b)
	}
	if _, err := s.Job(context.Background(), fmt.Sprintf(`{"op":"drop","id":%d}`, id)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Job(context.Background(), fmt.Sprintf(`{"op":"get","id":%d}`, id)); err == nil || jobsOnDisk(s) != 0 {
		t.Errorf("after drop: %v, %d on disk", err, jobsOnDisk(s))
	}
}

func TestJobDetachesAndIsFetchedWithWait(t *testing.T) {
	s := jobSvc(t, nil)
	release := make(chan struct{})
	s.runAz = func(ctx context.Context, args []string) (procResult, error) {
		select {
		case <-release:
		case <-ctx.Done():
			return procResult{}, ctx.Err()
		}
		return procResult{Stdout: []byte(bigList(4))}, nil
	}
	h := s.Jobbed("az", s.Az)
	t0 := time.Now()
	out, err := h(context.Background(), azCall(t, shellreq.Opts{}, "datafactory", "pipeline", "list", "-g", "r", "--factory-name", "f"))
	if err != nil {
		t.Fatal(err)
	}
	rep := decodeReply(t, out)
	id := int(rep["job"].(float64))
	if rep["state"] != "run" || rep["cols"] != nil || time.Since(t0) > 2*time.Second {
		t.Fatalf("detached reply = %s after %v", out, time.Since(t0))
	}
	// A get with a short wait on a running job answers "run".
	b, err := s.Job(context.Background(), fmt.Sprintf(`{"op":"get","id":%d}`, id))
	if err != nil || decodeReply(t, b)["state"] != "run" {
		t.Errorf("get while running: %s %v", b, err)
	}
	go func() { time.Sleep(200 * time.Millisecond); close(release) }()
	b, err = s.Job(context.Background(), fmt.Sprintf(`{"op":"get","id":%d,"wait":20}`, id))
	if err != nil {
		t.Fatal(err)
	}
	if _, rr := rows(t, b); len(rr) != 4 || decodeReply(t, b)["job"].(float64) != float64(id) {
		t.Errorf("fetched = %s", b)
	}
	// id 0 means the latest job.
	if b, err = s.Job(context.Background(), `{"op":"status"}`); err != nil || !strings.Contains(string(b), "ok") {
		t.Errorf("latest status = %s %v", b, err)
	}
}

func TestJobCancelAndErrors(t *testing.T) {
	s := jobSvc(t, nil)
	var mu sync.Mutex
	mode := "block"
	s.runAz = func(ctx context.Context, args []string) (procResult, error) {
		mu.Lock()
		m := mode
		mu.Unlock()
		if m == "fail" {
			return procResult{Exit: 1, Stderr: "boom"}, nil
		}
		<-ctx.Done()
		return procResult{}, ctx.Err()
	}
	h := s.Jobbed("az", s.Az)
	req := azCall(t, shellreq.Opts{}, "datafactory", "list")
	out, err := h(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	id := int(decodeReply(t, out)["job"].(float64))
	b, err := s.Job(context.Background(), fmt.Sprintf(`{"op":"cancel","id":%d}`, id))
	if err != nil || !strings.Contains(string(b), "cancel") {
		t.Fatalf("cancel = %s %v", b, err)
	}
	if _, err := s.Job(context.Background(), fmt.Sprintf(`{"op":"get","id":%d}`, id)); err == nil || !strings.Contains(err.Error(), "cancel") {
		t.Errorf("get after cancel: %v", err)
	}
	// A failing call inside the wait returns its error and leaves no job.
	mu.Lock()
	mode = "fail"
	mu.Unlock()
	if _, err := h(context.Background(), req); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("inline error = %v", err)
	}
	before := jobsOnDisk(s)
	if before != 1 { // only the cancelled job
		t.Errorf("%d job folders", before)
	}
	// Unknown requests and bad job ids are reported by the right party.
	if _, err := h(context.Background(), `not json`); err == nil {
		t.Error("garbage accepted")
	}
	for _, r := range []string{`{"op":"get","id":999}`, `{"op":"nope"}`, `{"op":"get","x":1}`} {
		if _, err := s.Job(context.Background(), r); err == nil {
			t.Errorf("%s accepted", r)
		}
	}
}

func TestJobsRunTwoAtATime(t *testing.T) {
	s := jobSvc(t, func(c *Config) { c.Jobs = 2 })
	var mu sync.Mutex
	running, peak := 0, 0
	release := make(chan struct{})
	s.runAz = func(ctx context.Context, args []string) (procResult, error) {
		mu.Lock()
		running++
		peak = max(peak, running)
		mu.Unlock()
		<-release
		mu.Lock()
		running--
		mu.Unlock()
		return procResult{Stdout: []byte(`[{"a":1}]`)}, nil
	}
	h := s.Jobbed("az", s.Az)
	var ids []int
	for i := 0; i < 3; i++ {
		out, err := h(context.Background(), azCall(t, shellreq.Opts{}, "datafactory", "list"))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, int(decodeReply(t, out)["job"].(float64)))
	}
	time.Sleep(100 * time.Millisecond)
	if st := s.jobs.snapshot(s.jobs.get(ids[2])).State; st != "wait" {
		t.Errorf("third job is %s, want wait", st)
	}
	close(release)
	for _, id := range ids {
		if _, err := s.Job(context.Background(), fmt.Sprintf(`{"op":"get","id":%d,"wait":20}`, id)); err != nil {
			t.Errorf("job %d: %v", id, err)
		}
	}
	if peak != 2 {
		t.Errorf("peak = %d, want 2", peak)
	}
}

func TestJobsSurviveARestartAsLost(t *testing.T) {
	s := jobSvc(t, nil)
	s.runAz = func(ctx context.Context, args []string) (procResult, error) {
		<-ctx.Done()
		return procResult{}, ctx.Err()
	}
	h := s.Jobbed("az", s.Az)
	out, _ := h(context.Background(), azCall(t, shellreq.Opts{}, "datafactory", "list"))
	id := int(decodeReply(t, out)["job"].(float64))
	// A new service on the same folder: the running job is lost.
	st := newJobStore(filepath.Join(s.cfg.Dir, "jobs"), 2)
	j := st.get(id)
	if j == nil || j.State != "lost" || j.Err == "" {
		t.Fatalf("after restart: %+v", j)
	}
	// Finished jobs are kept for a while and then removed.
	time.Sleep(20 * time.Millisecond)
	st.gc(time.Millisecond, 0)
	if st.get(id) != nil || jobsOnDisk(s) != 0 {
		ents, _ := os.ReadDir(filepath.Join(s.cfg.Dir, "jobs"))
		for _, e := range ents {
			t.Logf("left: %s", e.Name())
		}
		t.Errorf("gc left %d folders (get=%v)", jobsOnDisk(s), st.get(id))
	}
	s.jobs.get(id).cancel()
	<-s.jobs.get(id).done
}

func TestJobTextResultsPage(t *testing.T) {
	s := jobSvc(t, nil)
	var lines []string
	for i := 0; i < 40; i++ {
		lines = append(lines, fmt.Sprintf("line %02d", i))
	}
	text := strings.Join(lines, "\n")
	h := s.Jobbed("ps", func(ctx context.Context, arg string) ([]byte, error) {
		b, _ := marshalNoEscape(textReply{Text: text, N: 40})
		return b, nil
	})
	out, err := h(context.Background(), `{"script":"x","max_bytes":40}`)
	if err != nil {
		t.Fatal(err)
	}
	rep := decodeReply(t, out)
	if rep["more"] != true || rep["job"] == nil || !strings.HasPrefix(rep["text"].(string), "line 00") {
		t.Fatalf("reply = %s", out)
	}
	id := int(rep["job"].(float64))
	b, err := s.Job(context.Background(), fmt.Sprintf(`{"op":"get","id":%d,"from":30,"max_bytes":4000}`, id))
	if err != nil {
		t.Fatal(err)
	}
	if r := decodeReply(t, b); !strings.HasPrefix(r["text"].(string), "line 30") || r["more"] == true {
		t.Errorf("page = %s", b)
	}
	if _, err := s.Job(context.Background(), fmt.Sprintf(`{"op":"get","id":%d,"sort":"x"}`, id)); err == nil {
		t.Error("sort on text accepted")
	}
}

func TestParseReplyOfJobs(t *testing.T) {
	v, err := ParseReply([]byte(`{"job":7,"state":"run","ms":15000}`))
	if err != nil || v.Job != 7 || v.State != "run" || !strings.Contains(v.Summary(), "job get 7") {
		t.Fatalf("%+v %v", v, err)
	}
	v, err = ParseReply([]byte(`{"job":3,"cols":["a"],"rows":[[1]],"n":50,"more":true}`))
	if err != nil || v.Job != 3 || !strings.Contains(v.Summary(), "job get 3 -from 1") {
		t.Fatalf("%+v %v %s", v, err, v.Summary())
	}
}
