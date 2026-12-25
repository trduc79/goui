package shellx

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

type theobaldRecovery struct {
	RootRun, RootPipeline string
	Leaf                  whyActivity
	Blob, Lease, State    string
	Modified              string
}

func (p theobaldRecovery) key() string {
	return strings.Join([]string{
		p.RootRun, p.RootPipeline, p.Leaf.PipelineRunID, p.Leaf.Pipeline,
		p.Leaf.Activity, p.Blob, p.Lease, p.State,
	}, "\x00")
}

func (c *recipeCall) rootFailedRun(ctx context.Context, id string) (string, *obj, error) {
	seen := map[string]bool{}
	for range maxWhyDepth + 1 {
		if id == "" || seen[id] {
			return "", nil, errors.New("the pipeline run ancestry is cyclic or incomplete")
		}
		seen[id] = true
		run, err := c.writeRunID(ctx, id)
		if err != nil {
			return "", nil, err
		}
		parent := firstString(run, "invokedBy.pipelineRunId", "invokedBy.pipelineRunID")
		if parent == "" {
			return id, run, nil
		}
		id = parent
	}
	return "", nil, errors.New("the pipeline run ancestry exceeds the supported depth")
}

func (c *recipeCall) theobaldBlobState(ctx context.Context, path string) (lease, state, modified string, err error) {
	account, container, blob, err := c.blobScope(path)
	if err != nil {
		return "", "", "", err
	}
	if _, ok := FindBlobScope(c.s.cfg.FixLeaseAllow, account, container, blob); !ok {
		return "", "", "", fmt.Errorf("recovery: %s is not in GOUI_FIX_LEASE_ALLOW", shorten(path, 80))
	}
	data, err := c.az(ctx, "storage", "blob", "show", "--account-name", account, "--container-name", container,
		"--name", blob, "--auth-mode", "login", "--query", blobShowQuery)
	if err != nil {
		return "", "", "", err
	}
	rows, _, err := azRows(data)
	if err != nil || len(rows) == 0 {
		return "", "", "", errors.New("recovery: the mapped blob was not found")
	}
	return str(rows[0].vals["lease"]), str(rows[0].vals["state"]), str(rows[0].vals["modified"]), nil
}

func (c *recipeCall) theobaldRecoveryPlan(ctx context.Context) (theobaldRecovery, error) {
	if !c.s.cfg.FixLease || !c.s.cfg.ADFWrite {
		return theobaldRecovery{}, errors.New("Theobald recovery needs both -fix lease and -shell-adf-write")
	}
	rootID, root, err := c.rootFailedRun(ctx, c.p["id"])
	if err != nil {
		return theobaldRecovery{}, err
	}
	rootPipeline := str(getPath(root, "pipelineName"))
	if rootPipeline == "" || str(getPath(root, "status")) != "Failed" {
		return theobaldRecovery{}, fmt.Errorf("root pipeline run %s is not Failed", shorten(rootID, 40))
	}
	f := newArmWhyFetcher(c, rootID, root)
	w := newWhyWalker(f, c.s.rules, c.s.ctx.Short)
	if err := w.Walk(ctx, rootID); err != nil {
		return theobaldRecovery{}, err
	}
	var leaves []whyActivity
	for _, leaf := range w.leaves {
		if leaf.Type != "ExecuteSSISPackage" || leaf.Status != "Failed" {
			continue
		}
		if c.p["activity"] == "" || leaf.Activity == c.p["activity"] {
			leaves = append(leaves, leaf)
		}
	}
	if len(leaves) != 1 {
		if len(leaves) == 0 {
			return theobaldRecovery{}, errors.New("the root failure chain has no matching failed ExecuteSSISPackage activity")
		}
		return theobaldRecovery{}, errors.New("the root failure has multiple failed SSIS components; give the exact activity name")
	}
	leaf := leaves[0]
	paths := c.s.ssisComponentOutputs[leaf.Pipeline][leaf.Activity]
	if len(paths) != 1 || strings.HasSuffix(paths[0], "/") {
		return theobaldRecovery{}, fmt.Errorf("component %q/%q does not have exactly one reviewed output filename", leaf.Pipeline, leaf.Activity)
	}
	lease, state, modified, err := c.theobaldBlobState(ctx, paths[0])
	if err != nil {
		return theobaldRecovery{}, err
	}
	if state != "leased" && state != "breaking" && lease != "locked" {
		return theobaldRecovery{}, errors.New("the mapped blob is not locked; no lease break or rerun was performed")
	}
	return theobaldRecovery{
		RootRun: rootID, RootPipeline: rootPipeline, Leaf: leaf,
		Blob: paths[0], Lease: lease, State: state, Modified: modified,
	}, nil
}

func fixTheobaldRecover(ctx context.Context, c *recipeCall) (*Table, error) {
	plan, err := c.theobaldRecoveryPlan(ctx)
	if err != nil {
		return nil, err
	}
	key := c.writeKey("theobald-recover", plan.key())
	if c.p["confirm"] == "" {
		tok, err := c.s.writes.issue(key, c.now)
		if err != nil {
			return nil, err
		}
		return kvTable(
			[2]any{"preview", "NOTHING HAS BEEN CHANGED YET"},
			[2]any{"action", "break mapped SSIS lease, then rerun the root pipeline from failure"},
			[2]any{"root pipeline", plan.RootPipeline},
			[2]any{"root run", plan.RootRun},
			[2]any{"failed component", plan.Leaf.Pipeline + "/" + plan.Leaf.Activity},
			[2]any{"component run", plan.Leaf.PipelineRunID},
			[2]any{"blob", plan.Blob},
			[2]any{"lease", plan.Lease},
			[2]any{"state", plan.State},
			[2]any{"modified", plan.Modified},
			[2]any{"rerun from", "failure (succeeded root activities are not repeated)"},
			[2]any{"to confirm", fmt.Sprintf("goui remote fix theobald-recover %s confirm=%s   (valid 5 minutes, once)", c.p["id"], tok)},
		), nil
	}
	if err := c.s.writes.take(c.p["confirm"], key, c.now); err != nil {
		return nil, err
	}
	account, container, blob, err := c.blobScope(plan.Blob)
	if err != nil {
		return nil, err
	}
	if _, err := c.az(ctx, "storage", "blob", "lease", "break", "--account-name", account, "--container-name", container,
		"--blob-name", blob, "--lease-break-period", "0", "--auth-mode", "login"); err != nil {
		return nil, fmt.Errorf("lease break failed: %w", err)
	}
	lease, state, modified, err := c.theobaldBlobState(ctx, plan.Blob)
	if err == nil && (state == "leased" || state == "breaking" || (lease == "locked" && state != "broken")) {
		err = fmt.Errorf("the lease is still %s/%s after the break", lease, state)
	}
	if err != nil {
		return nil, fmt.Errorf("lease break completed but could not be verified; rerun was not started: %w", err)
	}

	root, err := c.writeRunID(ctx, plan.RootRun)
	if err != nil {
		return nil, fmt.Errorf("lease is broken, but the root run could not be re-read: %w", err)
	}
	q := "referencePipelineRunId=" + url.QueryEscape(plan.RootRun) + "&isRecovery=true&startFromFailure=true"
	var body any = map[string]any{}
	if p := getPath(root, "parameters"); p != nil {
		body = rawJSON(compactJSON(p))
	}
	out, err := c.s.arm(ctx, armReq{
		Method: http.MethodPost,
		Path:   c.fpath() + "/pipelines/" + url.PathEscape(plan.RootPipeline) + "/createRun",
		Query:  q,
		Body:   body,
	})
	if err != nil {
		return nil, fmt.Errorf("the lease is broken, but root rerun was refused: %w", err)
	}
	rows, _, _ := azRows(out)
	newRun := ""
	if len(rows) > 0 {
		newRun = str(getPath(rows[0], "runId"))
	}
	c.ent.Verb = "fix.theobald-recover"
	c.ent.Via = "rest"
	c.ent.Detail = fmt.Sprintf("break %s then rerun %s/%s from failure -> %s", plan.Blob, plan.RootPipeline, plan.RootRun, newRun)
	return kvTable(
		[2]any{"done", "lease broken and root rerun started"},
		[2]any{"blob", plan.Blob},
		[2]any{"after lease", lease},
		[2]any{"after state", state},
		[2]any{"after modified", modified},
		[2]any{"root pipeline", plan.RootPipeline},
		[2]any{"of run", plan.RootRun},
		[2]any{"from", "failure"},
		[2]any{"new run", newRun},
		[2]any{"watch", "goui remote adf run " + newRun},
	), nil
}
