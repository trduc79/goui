package shellx

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
)

// The blob family reads blob metadata through az (data plane, --auth-mode
// login, needs Storage Blob Data Reader). It never reads blob contents.
//
//	GOUI_BLOB_ALLOW=acct/container[/prefix],acct2/container2
//
// The host sends only account/container/path, and every request must be inside
// this allowlist: the helper never takes an account, container or path from the
// link that the operator did not name.

// BlobScope is one allowed account/container, optionally only under a prefix.
type BlobScope struct {
	Account   string
	Container string
	Prefix    string
}

var (
	blobAccountRe   = regexp.MustCompile(`^[a-z0-9]{3,24}$`)
	blobContainerRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{1,61}[a-z0-9])?$`)
	blobPathRe      = regexp.MustCompile(`^[A-Za-z0-9._~/-]{0,512}$`)
)

// LoadBlobAllow reads GOUI_BLOB_ALLOW ("acct/container[/prefix],...").
func LoadBlobAllow(environ []string) ([]BlobScope, error) {
	return LoadBlobAllowNamed(environ, "GOUI_BLOB_ALLOW")
}

// LoadBlobAllowNamed reads one allowlist variable (the blob family and the
// lease fix have separate ones).
func LoadBlobAllowNamed(environ []string, key string) ([]BlobScope, error) {
	for _, kv := range environ {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || !strings.EqualFold(k, key) {
			continue
		}
		var out []BlobScope
		for _, item := range strings.Split(v, ",") {
			item = strings.TrimSpace(item)
			if item == "" {
				continue
			}
			parts := strings.SplitN(strings.Trim(item, "/"), "/", 3)
			if len(parts) < 2 {
				return nil, fmt.Errorf("%s: %q is not account/container[/prefix]", key, shorten(item, 40))
			}
			sc := BlobScope{Account: parts[0], Container: parts[1]}
			if len(parts) == 3 {
				sc.Prefix = strings.Trim(parts[2], "/")
			}
			if !blobAccountRe.MatchString(sc.Account) {
				return nil, fmt.Errorf("%s: %q is not a storage account name", key, shorten(sc.Account, 30))
			}
			if !blobContainerRe.MatchString(sc.Container) {
				return nil, fmt.Errorf("%s: %q is not a container name", key, shorten(sc.Container, 30))
			}
			if !blobPathRe.MatchString(sc.Prefix) {
				return nil, fmt.Errorf("%s: the prefix of %s/%s has a character that is not allowed", key, shorten(sc.Account, 30), sc.Container)
			}
			out = append(out, sc)
		}
		return out, nil
	}
	return nil, nil
}

// Allows says whether a blob path is inside the scope (a prefix is a folder
// boundary: "raw" allows "raw/x", not "rawdata").
func (b BlobScope) Allows(blob string) bool {
	if b.Prefix == "" {
		return true
	}
	pre := strings.TrimRight(b.Prefix, "/")
	return blob == pre || strings.HasPrefix(blob, pre+"/")
}

// Find returns the scope that allows account/container/blob.
func FindBlobScope(scopes []BlobScope, account, container, blob string) (BlobScope, bool) {
	for _, sc := range scopes {
		if sc.Account == account && sc.Container == container && sc.Allows(blob) {
			return sc, true
		}
	}
	return BlobScope{}, false
}

// blobScope checks the path against the allowlist and splits it.
func (c *recipeCall) blobScope(p string) (account, container, blob string, err error) {
	parts := strings.SplitN(strings.Trim(p, "/"), "/", 3)
	if len(parts) < 2 {
		return "", "", "", fmt.Errorf("blob: give account/container[/blob]")
	}
	account, container = parts[0], parts[1]
	if len(parts) == 3 {
		blob = parts[2]
	}
	if _, ok := FindBlobScope(c.s.cfg.BlobAllow, account, container, blob); !ok {
		return "", "", "", fmt.Errorf("blob: %s/%s is not in the allowlist", shorten(account, 30), container)
	}
	return account, container, blob, nil
}

// Fixed projections: the helper decides which properties cross the link.
const (
	blobShowQuery = "{name:name,size:properties.contentLength,modified:properties.lastModified,lease:properties.lease.status,state:properties.lease.state,duration:properties.lease.duration,type:properties.contentSettings.contentType}"
	blobListQuery = "[].{name:name,size:properties.contentLength,modified:properties.lastModified,lease:properties.lease.status,state:properties.lease.state}"
)

// blobShow is blob.show: size, times, lease state and content type of one blob.
func blobShow(ctx context.Context, c *recipeCall) (*Table, error) {
	p := strings.Trim(c.p["path"], "/")
	if strings.Count(p, "/") < 2 {
		return nil, errors.New("blob.show needs a blob: account/container/path")
	}
	account, container, blob, err := c.blobScope(p)
	if err != nil {
		return nil, err
	}
	data, err := c.az(ctx, "storage", "blob", "show", "--account-name", account, "--container-name", container,
		"--name", blob, "--auth-mode", "login", "--query", blobShowQuery)
	if err != nil {
		return nil, err
	}
	rows, _, err := azRows(data)
	if err != nil {
		return nil, err
	}
	return tableOf(rows, []colSpec{
		{"name", []string{"name"}, ""}, {"size", []string{"size"}, ""}, {"modified", []string{"modified"}, ""},
		{"lease", []string{"lease"}, ""}, {"state", []string{"state"}, ""}, {"duration", []string{"duration"}, ""}, {"type", []string{"type"}, ""},
	}), nil
}

// blobList is the shared list call: metadata under a prefix, narrowed remotely.
func (c *recipeCall) blobList(ctx context.Context, account, container, prefix string) ([]*obj, error) {
	data, err := c.az(ctx, "storage", "blob", "list", "--account-name", account, "--container-name", container,
		"--prefix", prefix, "--auth-mode", "login", "--num-results", "5000", "--query", blobListQuery)
	if err != nil {
		return nil, err
	}
	rows, _, err := azRows(data)
	return rows, err
}

// blobPrefix checks the optional prefix override and returns the listing prefix.
func (c *recipeCall) blobPrefix(account, container, fromPath string) (string, error) {
	p := c.p["prefix"]
	if p == "" {
		return fromPath, nil
	}
	if _, ok := FindBlobScope(c.s.cfg.BlobAllow, account, container, p); !ok {
		return "", fmt.Errorf("blob: %s/%s/%s is not in the allowlist", shorten(account, 30), container, shorten(p, 40))
	}
	return p, nil
}

// blobLeased is blob.leased: the blobs under a prefix whose lease is locked.
func blobLeased(ctx context.Context, c *recipeCall) (*Table, error) {
	account, container, fromPath, err := c.blobScope(c.p["path"])
	if err != nil {
		return nil, err
	}
	prefix, err := c.blobPrefix(account, container, fromPath)
	if err != nil {
		return nil, err
	}
	rows, err := c.blobList(ctx, account, container, prefix)
	if err != nil {
		return nil, err
	}
	t := &Table{Cols: []string{"name", "modified", "lease", "state"}, Rows: [][]any{}}
	for _, o := range rows {
		if str(o.vals["lease"]) != "locked" {
			continue
		}
		t.Rows = append(t.Rows, []any{str(o.vals["name"]), str(o.vals["modified"]), str(o.vals["lease"]), str(o.vals["state"])})
	}
	sortTable(t, "name")
	return t, nil
}

// blobLS is blob.ls: recent files under a prefix, with size, time and lease.
func blobLS(ctx context.Context, c *recipeCall) (*Table, error) {
	account, container, fromPath, err := c.blobScope(c.p["path"])
	if err != nil {
		return nil, err
	}
	prefix, err := c.blobPrefix(account, container, fromPath)
	if err != nil {
		return nil, err
	}
	from := c.now.Add(-c.sinceDur())
	rows, err := c.blobList(ctx, account, container, prefix)
	if err != nil {
		return nil, err
	}
	t := &Table{Cols: []string{"name", "size", "modified", "lease"}, Rows: [][]any{}}
	for _, o := range rows {
		mod := str(o.vals["modified"])
		if tm, ok := parseAzTime(mod); ok && tm.Before(from) {
			continue
		}
		t.Rows = append(t.Rows, []any{str(o.vals["name"]), o.vals["size"], mod, str(o.vals["lease"])})
	}
	sortTable(t, "-modified")
	return t, nil
}

// blobScopes is the allowlist sorted for display.
func (s *Service) blobScopes() []string {
	out := make([]string, 0, len(s.cfg.BlobAllow))
	for _, sc := range s.cfg.BlobAllow {
		p := sc.Account + "/" + sc.Container
		if sc.Prefix != "" {
			p += "/" + sc.Prefix
		}
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// blobAllowFromEnv loads the allowlist when the caller did not set one.
func blobAllowFromEnv(cfg *Config) error {
	if cfg.BlobAllow != nil {
		return nil
	}
	scopes, err := LoadBlobAllow(os.Environ())
	if err != nil {
		return err
	}
	cfg.BlobAllow = scopes
	return nil
}
