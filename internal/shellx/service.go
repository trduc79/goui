// Package shellx lets the helper run PowerShell and the Azure CLI in the remote
// session for the host and send back small, structured results.
//
// Three things matter on a link that carries a few hundred bytes a second:
// requests are short (the helper keeps context, so "-g @rg" replaces the group
// name), replies are columnar and budgeted (see table.go), and nothing runs that
// the operator of the helper did not switch on (-shell az,ps) or that is not on
// the az allowlist (azrules.go). The design is in docs/plan-powershell-helper.md.
package shellx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"goui/internal/shellreq"
)

// Config is how the helper's operator set the shell family up.
type Config struct {
	// Families switched on: "az", "ps". ("adf" and "sql" arrive with the next phase.)
	Families []string
	PSExe    string // PowerShell to run; default powershell.exe (5.1)
	UsePwsh  bool   // default to pwsh.exe (PowerShell 7) instead
	AzExe    string // az.cmd (or az) path; default: PATH

	MaxBytes int // default byte budget of a reply (6 KB)
	MaxRows  int // default row limit of a reply (200)
	// CaptureMax is how much output of one command is read before the rest is
	// thrown away (default 8 MB).
	CaptureMax int
	// PSTTL turns the ps family off this long after the helper started. Zero: never.
	PSTTL time.Duration
	// PSCLM runs free scripts in PowerShell's ConstrainedLanguage mode.
	PSCLM  bool
	Audit  string // off, hash (default) or full
	Redact bool   // mask card numbers and e-mail addresses in ps output
	Dir    string // state folder (default ~/goui/shell)
}

// Has reports whether a family is on.
func (c Config) Has(family string) bool {
	for _, f := range c.Families {
		if f == family {
			return true
		}
	}
	return false
}

// ParseFamilies checks a comma-separated -shell value.
func ParseFamilies(v string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, f := range strings.Split(v, ",") {
		f = strings.ToLower(strings.TrimSpace(f))
		if f == "" || seen[f] {
			continue
		}
		switch f {
		case "az", "ps":
			out = append(out, f)
			seen[f] = true
		case "adf":
			return nil, errors.New("-shell adf: the adf recipes are part of the az family; use -shell az")
		case "sql":
			return nil, errors.New("-shell sql is not available yet (planned for the next step of phase 2)")
		default:
			return nil, fmt.Errorf("-shell: unknown family %q (az, ps)", f)
		}
	}
	return out, nil
}

// Service runs the shell operations. Create one with New.
type Service struct {
	cfg   Config
	ctx   *ctxStore
	audit *auditLog
	start time.Time

	runAz azRunner
	now   func() time.Time // tests set it
	azLoc azLocator
}

// New validates cfg, fills in defaults and opens the state folder.
func New(cfg Config) (*Service, error) {
	if len(cfg.Families) == 0 {
		return nil, errors.New("shellx: no family switched on")
	}
	if cfg.MaxBytes <= 0 {
		cfg.MaxBytes = 6 << 10
	}
	if cfg.MaxRows <= 0 {
		cfg.MaxRows = 200
	}
	if cfg.CaptureMax <= 0 {
		cfg.CaptureMax = 8 << 20
	}
	switch cfg.Audit {
	case "":
		cfg.Audit = "hash"
	case "off", "hash", "full":
	default:
		return nil, fmt.Errorf("-shell-audit must be off, hash or full, not %q", cfg.Audit)
	}
	if cfg.Dir == "" {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			home = os.TempDir()
		}
		cfg.Dir = filepath.Join(home, "goui", "shell")
	}
	if err := os.MkdirAll(cfg.Dir, 0o700); err != nil {
		return nil, fmt.Errorf("shell state folder: %w", err)
	}
	s := &Service{
		cfg:   cfg,
		ctx:   newCtxStore(filepath.Join(cfg.Dir, "ctx.json")),
		audit: &auditLog{path: filepath.Join(cfg.Dir, "audit.jsonl"), mode: cfg.Audit},
		start: time.Now(),
	}
	s.runAz = s.defaultAzRunner()
	return s, nil
}

func (s *Service) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// Config returns the effective configuration.
func (s *Service) Config() Config { return s.cfg }

// Describe is a line per family for the helper's start-up log: what is on, and
// whether the programs it needs were found.
func (s *Service) Describe() []string {
	var out []string
	fams := append([]string(nil), s.cfg.Families...)
	sort.Strings(fams)
	for _, f := range fams {
		switch f {
		case "az":
			if t, err := locateAz(s.cfg.AzExe); err != nil {
				out = append(out, "shell az: ON, but "+err.Error())
			} else if t.viaCmd {
				out = append(out, "shell az: ON ("+t.exe+" through cmd.exe: queries with & | < > ^ \" are refused)")
			} else {
				out = append(out, "shell az: ON ("+t.exe+")")
			}
		case "ps":
			exe, err := findPS(s.cfg.PSExe, s.cfg.UsePwsh)
			ttl := "never switches off"
			if s.cfg.PSTTL > 0 {
				ttl = "switches off after " + s.cfg.PSTTL.String()
			}
			if err != nil {
				out = append(out, "shell ps: ON, but "+err.Error())
			} else {
				out = append(out, fmt.Sprintf("shell ps: ON, FREE SCRIPTS ARE ALLOWED (%s; %s; CLM %v)", exe, ttl, s.cfg.PSCLM))
			}
		}
	}
	out = append(out, fmt.Sprintf("shell: reply budget %d bytes / %d rows, audit %s in %s, redact %v",
		s.cfg.MaxBytes, s.cfg.MaxRows, s.cfg.Audit, s.cfg.Dir, s.cfg.Redact))
	return out
}

// shape builds the shaping settings of one call from its options and the helper's
// defaults.
func (s *Service) shape(o shellreq.Opts, redact bool) shapeCfg {
	c := shapeCfg{Raw: o.Raw, FullIDs: o.FullIDs, Cols: o.Cols, Cell: o.Cell,
		MaxBytes: o.MaxBytes, MaxRows: o.MaxRows, Redact: redact, ids: s.ctx}
	if c.MaxBytes <= 0 {
		c.MaxBytes = s.cfg.MaxBytes
	}
	if c.MaxRows <= 0 {
		c.MaxRows = s.cfg.MaxRows
	}
	return c
}

// strictDecode parses a request, refusing fields it does not know: a newer host
// talking to an older helper gets an error instead of a silently ignored option.
func strictDecode(arg string, v any) error {
	dec := json.NewDecoder(strings.NewReader(arg))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("unexpected data after the request")
	}
	return nil
}

// Ctx shows or changes the context values.
func (s *Service) Ctx(ctx context.Context, arg string) ([]byte, error) {
	t0 := time.Now()
	ent := auditEntry{Op: "ctx", Family: "ctx", ArgsSHA: sha(arg)}
	var req shellreq.CtxReq
	if err := strictDecode(arg, &req); err != nil {
		return nil, fmt.Errorf("ctx request: %w", err)
	}
	ent.Verb = req.Op
	var err error
	switch req.Op {
	case shellreq.CtxShow:
	case shellreq.CtxSet:
		if len(req.KV) == 0 {
			err = errors.New("ctx set: give key=value pairs, for example: rg=rg-data df=adf-prod")
		} else {
			err = s.ctx.Set(req.KV)
		}
	case shellreq.CtxUnset:
		if len(req.Keys) == 0 {
			err = errors.New("ctx unset: give the keys to remove")
		} else {
			s.ctx.Unset(req.Keys)
		}
	default:
		err = fmt.Errorf("ctx: unknown operation %q (show, set, unset)", req.Op)
	}
	ent.MS = time.Since(t0).Milliseconds()
	if err != nil {
		ent.Err = err.Error()
		s.audit.write(ent)
		return nil, err
	}
	s.audit.write(ent)
	rep, err := buildTableReply(s.ctx.Table(), shapeCfg{Raw: true})
	if err != nil {
		return nil, err
	}
	rep.MS = time.Since(t0).Milliseconds()
	return marshalNoEscape(rep)
}
