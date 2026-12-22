package shellx

import (
	"context"
	"fmt"
	"strings"

	"goui/internal/shellx/radar"
)

// The blob and sql probers live here, not in the radar subpackage, because they
// use this package's families (and its allowlists, redaction and audit). Each
// implements radar.Prober with metadata only.

// probeCall is the recipeCall a prober works through.
func (s *Service) probeCall(family, verb string) *recipeCall {
	return &recipeCall{s: s, ent: &auditEntry{Op: "probe", Family: family, Verb: verb}, p: map[string]string{}, now: s.clock()}
}

// BlobProber lists blob metadata for a probe through the blob allowlist.
type BlobProber struct{ S *Service }

// Probe implements radar.Prober.
func (p BlobProber) Probe(ctx context.Context, pr radar.Probe, target radar.Target, period string) ([]radar.Observation, error) {
	parts := strings.SplitN(target.Root, "/", 2)
	if len(parts) != 2 {
		return nil, fmt.Errorf("blob probe: target %q is not account/container", target.Alias)
	}
	account, container := parts[0], parts[1]
	if _, ok := FindBlobScope(p.S.cfg.BlobAllow, account, container, pr.Prefix); !ok {
		return nil, fmt.Errorf("blob probe: %s/%s/%s is not in the allowlist", account, container, pr.Prefix)
	}
	c := p.S.probeCall("az", pr.ID)
	rows, err := c.blobList(ctx, account, container, pr.Prefix)
	if err != nil {
		return nil, err
	}
	var out []radar.Observation
	for _, o := range rows {
		tm, ok := parseAzTime(str(o.vals["modified"]))
		if !ok {
			continue
		}
		size := int64(0)
		if n, ok := o.vals["size"].(interface{ Int64() (int64, error) }); ok {
			size, _ = n.Int64()
		}
		out = append(out, radar.Observation{Key: str(o.vals["name"]), T: tm, How: pr.Time, Prec: 's', Size: size, Complete: true})
	}
	return out, nil
}

// SQLProber reads MAX(<column>) and the row count for a col.max probe through
// the sql family, with a fixed template.
type SQLProber struct{ S *Service }

// Probe implements radar.Prober.
func (p SQLProber) Probe(ctx context.Context, pr radar.Probe, target radar.Target, period string) ([]radar.Observation, error) {
	col, ok := strings.CutPrefix(pr.Time, "col.max:")
	if !ok {
		return nil, fmt.Errorf("sql probe %s: time must be col.max:<column>", pr.ID)
	}
	ident, err := sqlIdent(pr.Table)
	if err != nil {
		return nil, err
	}
	colID, err := sqlColumn(col)
	if err != nil {
		return nil, err
	}
	c := p.S.probeCall("sql", pr.ID)
	c.p["host"] = target.Root
	tt, err := c.sql(ctx, fmt.Sprintf("SELECT MAX(%s) AS latest, COUNT(*) AS n FROM %s", colID, ident), nil)
	if err != nil {
		return nil, err
	}
	if len(tt.Rows) == 0 {
		return nil, nil
	}
	row := tt.Rows[0]
	tm, ok := parseAzTime(fmt.Sprint(row[0]))
	if !ok {
		return nil, nil
	}
	size := int64(0)
	if n, ok := row[1].(interface{ Int64() (int64, error) }); ok {
		size, _ = n.Int64()
	}
	return []radar.Observation{{Key: pr.Table, T: tm, How: pr.Time, Prec: 's', Size: size, Complete: true}}, nil
}
