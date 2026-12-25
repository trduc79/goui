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
	"sync"
	"time"

	"goui/internal/shellreq"
)

// Config is how the helper's operator set the shell family up.
type Config struct {
	// Families switched on: "az", "ps", "cmd", "sql". (The adf recipes are part of az.)
	Families []string
	PSExe    string // PowerShell to run; default powershell.exe (5.1)
	UsePwsh  bool   // default to pwsh.exe (PowerShell 7) instead
	AzExe    string // az.cmd (or az) path; default: PATH

	// SQLHosts are the servers the sql family may reach, by alias. Nil: read
	// GOUI_SQL_<ALIAS>_* from the environment.
	SQLHosts      map[string]SQLHost
	SQLTimeout    time.Duration // default query timeout (60s)
	SQLMaxTimeout time.Duration // longest a call may ask for (100s)
	SQLReadRows   int           // rows read from the server (2000); a call can ask for up to 5000

	// Databricks: workspace aliases for the CLI with a login profile.
	DbxProfiles map[string]DbxProfile
	DbxExe      string
	DbxTimeout  time.Duration

	// Blob: the account/container[/prefix] the blob family may read.
	BlobAllow []BlobScope
	// The lease fix: off by default, with its own, narrower allowlist.
	FixLease      bool
	FixLeaseAllow []BlobScope

	// ScriptCache is how many PowerShell scripts the helper keeps in memory for the
	// host to run again by hash. Zero: none.
	ScriptCache int

	// ADFWrite switches on the adf write recipes (rerun, cancel). They need the REST
	// path and a confirmation step, see adfwrite.go.
	ADFWrite        bool
	RulesPath       string // optional reviewed Radar rules.json; replaces built-in classifier rules
	SSISOutputsPath string // optional reviewed SSIS component/package -> blob output map

	// NoRest turns the ADF fast path off (the recipes then always run az).
	NoRest bool

	// Jobs: a call longer than JobWait goes on in the background.
	JobWait     time.Duration // default 15s
	JobTimeout  time.Duration // longest a job may run (30m)
	Jobs        int           // jobs running at once (2)
	JobKeep     time.Duration // how long a finished job is kept (24h)
	JobMaxBytes int64         // total size of kept results (500 MB)

	MaxBytes int // default byte budget of a reply (6 KB)
	MaxRows  int // default row limit of a reply (200)
	// CaptureMax is how much output of one command is read before the rest is
	// thrown away (default 8 MB).
	CaptureMax int
	// PSTTL turns the ps family off this long after the helper started. Zero: never.
	PSTTL time.Duration
	// PSCLM runs free scripts in PowerShell's ConstrainedLanguage mode.
	PSCLM bool
	// CmdTTL turns the cmd family off this long after the helper started. Zero: never.
	CmdTTL time.Duration
	Audit  string // off, hash (default) or full
	Redact bool   // mask card numbers and e-mail addresses in ps output
	// DiskRaw lets the disk path export unredacted rows (-disk-raw). It is a
	// helper-side flag only: the host cannot ask for it.
	DiskRaw bool
	Dir     string // state folder (default ~/goui/shell)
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
		case "az", "ps", "cmd", "sql":
			out = append(out, f)
			seen[f] = true
		case "adf":
			return nil, errors.New("-shell adf: the adf recipes are part of the az family; use -shell az")
		default:
			return nil, fmt.Errorf("-shell: unknown family %q (az, ps, cmd, sql)", f)
		}
	}
	return out, nil
}

// Service runs the shell operations. Create one with New.
type Service struct {
	cfg      Config
	warnings []string // things that were ignored, to tell the operator once
	ctx      *ctxStore
	audit    *auditLog
	start    time.Time

	jobs      *jobStore
	runAz     azRunner
	runSQL    sqlRunner
	streamSQL sqlStreamRunner
	export    ExportFunc
	sqlNoFast bool             // tests
	now       func() time.Time // tests set it
	tokenState
	scripts scriptCache
	changed changedState
	writes  writeConfirm
	armBase string // tests point this at a local server
	pbiBase string // tests point this at a local Power BI server
	azLoc   azLocator
	dbxExec dbxExec // tests replace the Databricks CLI

	radarMu              sync.Mutex
	radarCtl             chan<- RadarControl // the running watch's control channel
	radarProbe           *RadarWatch
	rules                *RuleSet
	ssisOutputs          map[string][]string
	ssisComponentOutputs map[string]map[string][]string
}

// New validates cfg, fills in defaults and opens the state folder.
func New(cfg Config) (*Service, error) {
	if len(cfg.Families) == 0 {
		return nil, errors.New("shellx: no family switched on")
	}
	var warn []string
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
	if cfg.JobWait <= 0 {
		cfg.JobWait = 15 * time.Second
	}
	if cfg.JobTimeout <= 0 {
		cfg.JobTimeout = 30 * time.Minute
	}
	if cfg.Jobs <= 0 {
		cfg.Jobs = 2
	}
	if cfg.JobKeep <= 0 {
		cfg.JobKeep = 24 * time.Hour
	}
	if cfg.JobMaxBytes <= 0 {
		cfg.JobMaxBytes = 500 << 20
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
	rules := DefaultRules()
	if cfg.RulesPath != "" {
		var err error
		rules, err = LoadRules(cfg.RulesPath)
		if err != nil {
			return nil, fmt.Errorf("radar rules: %w", err)
		}
	}
	if cfg.Has("sql") {
		if cfg.SQLHosts == nil {
			hosts, err := LoadSQLHosts(os.Environ())
			if err != nil {
				return nil, err
			}
			cfg.SQLHosts = hosts
		}
		if len(cfg.SQLHosts) == 0 {
			// A missing .env setting must not keep the helper from starting: the
			// family is switched off and the operator is told.
			warn = append(warn, "-shell sql ignored: no server is configured; set GOUI_SQL_<ALIAS>_SERVER (and _DATABASE, _AUTH) in the .env next to goui.exe")
			cfg.Families = withoutFamily(cfg.Families, "sql")
			cfg.SQLHosts = nil
		} else {
			if cfg.SQLTimeout <= 0 {
				cfg.SQLTimeout = 60 * time.Second
			}
			if cfg.SQLMaxTimeout <= 0 {
				cfg.SQLMaxTimeout = 100 * time.Second
			}
			if cfg.SQLReadRows <= 0 {
				cfg.SQLReadRows = 2000
			}
		}
	}
	if cfg.DbxProfiles == nil {
		profiles, err := LoadDbxProfiles(os.Environ())
		if err != nil {
			return nil, err
		}
		cfg.DbxProfiles = profiles
	}
	if cfg.DbxTimeout <= 0 {
		cfg.DbxTimeout = 60 * time.Second
	}
	if err := blobAllowFromEnv(&cfg); err != nil {
		return nil, err
	}
	var ssisOutputs map[string][]string
	var ssisComponentOutputs map[string]map[string][]string
	if cfg.SSISOutputsPath != "" {
		var err error
		ssisOutputs, ssisComponentOutputs, err = loadSSISOutputs(cfg.SSISOutputsPath, cfg.BlobAllow)
		if err != nil {
			return nil, fmt.Errorf("SSIS outputs: %w", err)
		}
	}
	if cfg.FixLeaseAllow == nil {
		scopes, err := LoadBlobAllowNamed(os.Environ(), "GOUI_FIX_LEASE_ALLOW")
		if err != nil {
			return nil, err
		}
		cfg.FixLeaseAllow = scopes
	}
	s := &Service{
		cfg:                  cfg,
		warnings:             warn,
		ctx:                  newCtxStore(filepath.Join(cfg.Dir, "ctx.json")),
		audit:                &auditLog{path: filepath.Join(cfg.Dir, "audit.jsonl"), mode: cfg.Audit},
		start:                time.Now(),
		rules:                rules,
		ssisOutputs:          ssisOutputs,
		ssisComponentOutputs: ssisComponentOutputs,
	}
	s.jobs = newJobStore(filepath.Join(cfg.Dir, "jobs"), cfg.Jobs)
	s.jobs.gc(cfg.JobKeep, cfg.JobMaxBytes)
	s.runAz = s.defaultAzRunner()
	s.runSQL = s.defaultSQLRunner()
	s.streamSQL = s.defaultSQLStreamRunner()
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

// Warnings are what was ignored while the service was made (for example a
// requested family with nothing configured). They are for the operator, once.
func (s *Service) Warnings() []string { return s.warnings }

// withoutFamily drops one family from the list.
func withoutFamily(fams []string, drop string) []string {
	out := fams[:0]
	for _, f := range fams {
		if f != drop {
			out = append(out, f)
		}
	}
	return out
}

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
		case "sql":
			if exe, err := findPS(s.cfg.PSExe, s.cfg.UsePwsh); err != nil {
				out = append(out, "shell sql: ON, but "+err.Error())
			} else {
				out = append(out, fmt.Sprintf("shell sql: ON, read-only SELECT through %s on: %s", exe, strings.Join(s.sqlAliases(), ", ")))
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
		case "cmd":
			exe, err := findCmd()
			ttl := "never switches off"
			if s.cfg.CmdTTL > 0 {
				ttl = "switches off after " + s.cfg.CmdTTL.String()
			}
			if err != nil {
				out = append(out, "shell cmd: ON, but "+err.Error())
			} else {
				out = append(out, fmt.Sprintf("shell cmd: ON, FREE COMMANDS ARE ALLOWED (%s; %s)", exe, ttl))
			}
		}
	}
	out = append(out, fmt.Sprintf("shell jobs: a call goes to the background after %v (at most %d at once, stopped after %v, kept %v)",
		s.cfg.JobWait, s.cfg.Jobs, s.cfg.JobTimeout, s.cfg.JobKeep))
	out = append(out, fmt.Sprintf("shell: reply budget %d bytes / %d rows, audit %s in %s, redact %v, disk raw %v",
		s.cfg.MaxBytes, s.cfg.MaxRows, s.cfg.Audit, s.cfg.Dir, s.cfg.Redact, s.cfg.DiskRaw))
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
