package shellx

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// ADF write actions: rerun a pipeline run (from the failed activity or from the
// start) and cancel a run. They change a production factory, so:
//
//   - They are off unless the helper's operator starts it with -shell-adf-write.
//   - They go over REST only (the az allowlist still refuses create-run and cancel).
//   - They take two steps. The first call reads the run and changes nothing: it shows
//     the pipeline, the run's status and its parameters, and a one-time confirmation
//     token (valid 5 minutes, bound to this action, run, factory and options). The
//     second call repeats the request with confirm=<token>. A person reads the preview
//     in between; a tool that calls the helper must show it to the user and wait.
//   - The audit record of the second call says what was done and the new run id.

const confirmTTL = 5 * time.Minute

var confirmTokenRe = regexp.MustCompile(`^[0-9a-f]{8}$`)

func confirmParam() recipeParam { return recipeParam{Name: "confirm", Kind: "token"} }

type pendingWrite struct {
	key string
	exp time.Time
}

// writeConfirm holds the confirmation tokens in memory.
type writeConfirm struct {
	mu sync.Mutex
	m  map[string]pendingWrite
}

func (w *writeConfirm) issue(key string, now time.Time) (string, error) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	tok := hex.EncodeToString(b[:])
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.m == nil {
		w.m = map[string]pendingWrite{}
	}
	for t, p := range w.m {
		if now.After(p.exp) {
			delete(w.m, t)
		}
	}
	if len(w.m) >= 20 {
		return "", errors.New("too many unconfirmed write previews; confirm or wait 5 minutes")
	}
	w.m[tok] = pendingWrite{key, now.Add(confirmTTL)}
	return tok, nil
}

// take uses a token up. It is valid once, before it expires, for the same request.
func (w *writeConfirm) take(tok, key string, now time.Time) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	p, ok := w.m[tok]
	if !ok {
		return errors.New("the confirmation token is unknown or already used: run the preview again (without confirm=)")
	}
	delete(w.m, tok)
	if now.After(p.exp) {
		return errors.New("the confirmation token expired: run the preview again (without confirm=)")
	}
	if p.key != key {
		return errors.New("the confirmation token belongs to a different request: run the preview again for this one")
	}
	return nil
}

func (c *recipeCall) writeKey(action string, opts ...string) string {
	sub, _ := c.s.ctx.Get("sub")
	return strings.Join(append([]string{action, sub, c.rg, c.df, c.p["id"]}, opts...), "\x00")
}

func kvTable(rows ...[2]any) *Table {
	t := &Table{Cols: []string{"key", "value"}, Rows: [][]any{}}
	for _, r := range rows {
		if r[1] != nil && r[1] != "" {
			t.Rows = append(t.Rows, []any{r[0], r[1]})
		}
	}
	return t
}

// writeRun reads the run for the preview and the checks.
func (c *recipeCall) writeRun(ctx context.Context) (*obj, error) {
	return c.writeRunID(ctx, c.p["id"])
}

func (c *recipeCall) writeRunID(ctx context.Context, id string) (*obj, error) {
	data, err := c.s.arm(ctx, armReq{Method: "GET", Path: c.fpath() + "/pipelineruns/" + url.PathEscape(id)})
	if err != nil {
		return nil, fmt.Errorf("could not read the run over REST: %w", err)
	}
	rows, _, err := azRows(data)
	if err != nil || len(rows) == 0 {
		return nil, errors.New("no such pipeline run")
	}
	return rows[0], nil
}

func adfRerun(ctx context.Context, c *recipeCall) (*Table, error) {
	run, err := c.writeRun(ctx)
	if err != nil {
		return nil, err
	}
	name, status := str(getPath(run, "pipelineName")), str(getPath(run, "status"))
	if name == "" {
		return nil, errors.New("the run has no pipeline name")
	}
	from := c.p["from"]
	switch status {
	case "InProgress", "Queued", "Cancelling":
		return nil, fmt.Errorf("the run is %s: cancel it first (adf.cancel) or wait", status)
	}
	if from == "failure" && status != "Failed" {
		return nil, fmt.Errorf("the run is %s, not Failed: rerun from failure needs a failed run (use from=start to run it again)", status)
	}
	key := c.writeKey("rerun", from)
	if tok := c.p["confirm"]; tok != "" {
		if err := c.s.writes.take(tok, key, c.now); err != nil {
			return nil, err
		}
		q := "referencePipelineRunId=" + url.QueryEscape(c.p["id"]) + "&isRecovery=true"
		if from == "failure" {
			q += "&startFromFailure=true"
		}
		var body any = map[string]any{}
		if p := getPath(run, "parameters"); p != nil {
			body = rawJSON(compactJSON(p))
		}
		out, err := c.s.arm(ctx, armReq{Method: http.MethodPost, Path: c.fpath() + "/pipelines/" + url.PathEscape(name) + "/createRun", Query: q, Body: body})
		if err != nil {
			return nil, fmt.Errorf("the rerun was refused or failed: %w", err)
		}
		rows, _, _ := azRows(out)
		newRun := ""
		if len(rows) > 0 {
			newRun = str(getPath(rows[0], "runId"))
		}
		c.ent.Via = "rest"
		c.ent.Detail = fmt.Sprintf("rerun %s %s from %s -> %s", name, c.p["id"], from, newRun)
		return kvTable([2]any{"done", "rerun started"}, [2]any{"pipeline", name}, [2]any{"from", from}, [2]any{"of run", c.p["id"]}, [2]any{"new run", newRun},
			[2]any{"watch", "goui remote adf run " + newRun}), nil
	}
	tok, err := c.s.writes.issue(key, c.now)
	if err != nil {
		return nil, err
	}
	what := "the whole pipeline again, from the first activity"
	if from == "failure" {
		what = "from the failed activity (succeeded activities are not run again)"
	}
	t := kvTable([2]any{"preview", "NOTHING HAS BEEN CHANGED YET"}, [2]any{"action", "rerun"}, [2]any{"pipeline", name}, [2]any{"run", c.p["id"]},
		[2]any{"status", status}, [2]any{"start", getPath(run, "runStart")}, [2]any{"end", getPath(run, "runEnd")}, [2]any{"msg", getPath(run, "message")},
		[2]any{"from", from}, [2]any{"effect", "runs " + what + " with the same parameters"})
	if p := getPath(run, "parameters"); p != nil {
		t.Rows = append(t.Rows, []any{"params", cellOf(p)})
	}
	t.Rows = append(t.Rows, []any{"to confirm", fmt.Sprintf("goui remote adf rerun %s from=%s confirm=%s   (valid 5 minutes, once)", c.p["id"], from, tok)})
	return t, nil
}

func adfCancel(ctx context.Context, c *recipeCall) (*Table, error) {
	run, err := c.writeRun(ctx)
	if err != nil {
		return nil, err
	}
	name, status := str(getPath(run, "pipelineName")), str(getPath(run, "status"))
	if status != "InProgress" && status != "Queued" {
		return nil, fmt.Errorf("the run is %s: only a running or queued run can be cancelled", status)
	}
	rec := c.p["recursive"]
	key := c.writeKey("cancel", rec)
	if tok := c.p["confirm"]; tok != "" {
		if err := c.s.writes.take(tok, key, c.now); err != nil {
			return nil, err
		}
		_, err := c.s.arm(ctx, armReq{Method: http.MethodPost, Path: c.fpath() + "/pipelineruns/" + url.PathEscape(c.p["id"]) + "/cancel", Query: "isRecursive=" + rec, Body: map[string]any{}})
		if err != nil {
			return nil, fmt.Errorf("the cancel was refused or failed: %w", err)
		}
		c.ent.Via = "rest"
		c.ent.Detail = fmt.Sprintf("cancel %s %s recursive=%s", name, c.p["id"], rec)
		return kvTable([2]any{"done", "cancel requested"}, [2]any{"pipeline", name}, [2]any{"run", c.p["id"]}, [2]any{"recursive", rec},
			[2]any{"check", "goui remote adf run " + c.p["id"]}), nil
	}
	tok, err := c.s.writes.issue(key, c.now)
	if err != nil {
		return nil, err
	}
	return kvTable([2]any{"preview", "NOTHING HAS BEEN CHANGED YET"}, [2]any{"action", "cancel"}, [2]any{"pipeline", name}, [2]any{"run", c.p["id"]},
		[2]any{"status", status}, [2]any{"start", getPath(run, "runStart")}, [2]any{"recursive", rec + " (also cancels the pipelines this run started)"},
		[2]any{"to confirm", fmt.Sprintf("goui remote adf cancel %s recursive=%s confirm=%s   (valid 5 minutes, once)", c.p["id"], rec, tok)}), nil
}

// rawJSON is already-encoded JSON that is sent as it is.
type rawJSON string

func (r rawJSON) MarshalJSON() ([]byte, error) { return []byte(r), nil }
