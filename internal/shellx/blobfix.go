package shellx

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
)

// The lease fix (docs/plan-radar.md 5.8, R2): the one write in Radar's scope. It
// is off unless the helper was started with -fix lease, the blob must be in
// GOUI_FIX_LEASE_ALLOW (a narrower list than the read allowlist), a preview is
// always shown first, and only the token of that preview acts. The helper's
// audit entry records the call.

// leaseToken is the confirmation token of a preview: it depends on the blob and
// on the lease state that was shown, so a changed blob invalidates it.
func leaseToken(path, state string) string { return sha(path + "|" + state)[:8] }

// fixLease is the fix.lease recipe.
func fixLease(ctx context.Context, c *recipeCall) (*Table, error) {
	if !c.s.cfg.FixLease {
		return nil, errors.New("fix.lease is off: start the helper with -fix lease")
	}
	account, container, blob, err := c.blobScope(c.p["path"])
	if err != nil {
		return nil, err
	}
	if blob == "" {
		return nil, errors.New("fix.lease needs a blob: account/container/path")
	}
	if _, ok := FindBlobScope(c.s.cfg.FixLeaseAllow, account, container, blob); !ok {
		return nil, fmt.Errorf("fix.lease: %s/%s/%s is not in GOUI_FIX_LEASE_ALLOW", shorten(account, 30), container, shorten(blob, 40))
	}
	t := &Table{Cols: []string{"key", "value"}, Rows: [][]any{}}
	add := func(k string, v any) {
		if v != nil && fmt.Sprint(v) != "" {
			t.Rows = append(t.Rows, []any{k, v})
		}
	}
	show := func(label string) (lease, state string, err error) {
		data, err := c.az(ctx, "storage", "blob", "show", "--account-name", account, "--container-name", container,
			"--name", blob, "--auth-mode", "login", "--query", blobShowQuery)
		if err != nil {
			return "", "", err
		}
		rows, _, err := azRows(data)
		if err != nil || len(rows) == 0 {
			return "", "", errors.New("fix.lease: the blob was not found")
		}
		add(label+"blob", str(rows[0].vals["name"]))
		add(label+"size", rows[0].vals["size"])
		add(label+"modified", str(rows[0].vals["modified"]))
		return str(rows[0].vals["lease"]), str(rows[0].vals["state"]), nil
	}

	lease, state, err := show("")
	if err != nil {
		return nil, err
	}
	add("lease", lease)
	add("state", state)
	if state != "leased" && state != "breaking" && lease != "locked" {
		add("note", "no lock to break")
		return t, nil
	}
	tok := leaseToken(c.p["path"], lease+"|"+state)
	if c.p["confirm"] == "" {
		add("preview", "az storage blob lease break --lease-break-period 0")
		add("confirm", tok)
		add("then", "call again with confirm="+tok)
		return t, nil
	}
	if subtle.ConstantTimeCompare([]byte(c.p["confirm"]), []byte(tok)) != 1 {
		return nil, errors.New("the blob changed since the preview: run fix.lease again to see it")
	}
	if _, err := c.az(ctx, "storage", "blob", "lease", "break", "--account-name", account, "--container-name", container,
		"--blob-name", blob, "--lease-break-period", "0", "--auth-mode", "login"); err != nil {
		return nil, err
	}
	afterLease, afterState, err := show("after_")
	if err != nil {
		return nil, err
	}
	add("after_lease", afterLease)
	add("after_state", afterState)
	c.ent.Verb = "fix.lease"
	return t, nil
}
