package main

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// clean deletes stale files from goui's and edgeai's data folders. It is
// deliberately conservative: only the listed kinds of files under the known
// roots are candidates, symlinks and junctions are never followed, and
// anything that holds state or evidence (profiles, configs, credentials,
// audit logs, sockets, locks) is kept no matter how old it is.

type cleanRoots struct {
	GouiHome  string // %USERPROFILE%\goui
	GouiLocal string // %LOCALAPPDATA%\goui
	EdgeHome  string // %USERPROFILE%\.edgeai
	EdgeLocal string // %LOCALAPPDATA%\edgeai
}

func defaultCleanRoots() cleanRoots {
	home, _ := os.UserHomeDir()
	local := os.Getenv("LOCALAPPDATA")
	return cleanRoots{
		GouiHome:  filepath.Join(home, "goui"),
		GouiLocal: filepath.Join(local, "goui"),
		EdgeHome:  filepath.Join(home, ".edgeai"),
		EdgeLocal: filepath.Join(local, "edgeai"),
	}
}

type cleanOptions struct {
	Apply     bool
	OlderThan time.Duration
	What      string // all, goui or edgeai
	JSON      bool
	Now       time.Time
	Roots     cleanRoots
	Out       io.Writer
}

type cleanItem struct {
	Category string `json:"category"`
	Path     string `json:"path"`
	Size     int64  `json:"size"`
	AgeHours int    `json:"age_hours"`
	Action   string `json:"action"` // removed, would remove, kept
	Reason   string `json:"reason,omitempty"`
}

type cleanReport struct {
	Apply   bool        `json:"apply"`
	Items   []cleanItem `json:"items"`
	Removed int         `json:"removed"`
	Skipped int         `json:"skipped"`
	Freed   int64       `json:"freed_bytes"`
}

// cleanRule says which files under one root are disposable.
type cleanRule struct {
	Category string
	Root     string
	// Match receives the path relative to Root (with "\" separators) and
	// decides whether the file is a disposable kind at all.
	Match func(rel string) bool
}

func cleanRules(r cleanRoots) []cleanRule {
	return []cleanRule{
		// goui logs next to the hub socket; the audit log is evidence and stays.
		{"goui-log", r.GouiHome, func(rel string) bool {
			return strings.HasPrefix(strings.ToLower(rel), "hub.log")
		}},
		// Saved UIA snapshots are plain *.json in the local app folder; disk
		// results and metrics are whole subfolders.
		{"goui-snapshot", r.GouiLocal, func(rel string) bool {
			return countSep(rel) == 0 && strings.HasSuffix(strings.ToLower(rel), ".json")
		}},
		{"goui-disk", r.GouiLocal, func(rel string) bool {
			return strings.HasPrefix(strings.ToLower(rel), `disk\recv\`)
		}},
		{"goui-metrics", r.GouiLocal, func(rel string) bool {
			return strings.HasPrefix(strings.ToLower(rel), `metrics\`)
		}},
		// edgeai orchestration log, cache and expired leases; profiles and the
		// orchestrator state files are kept.
		{"edgeai-log", r.EdgeHome, func(rel string) bool {
			return strings.EqualFold(rel, "orchestrator.log")
		}},
		{"edgeai-cache", r.EdgeHome, func(rel string) bool {
			return strings.HasPrefix(strings.ToLower(rel), `cache\`)
		}},
		{"edgeai-lease", r.EdgeHome, func(rel string) bool {
			return strings.HasPrefix(strings.ToLower(rel), `leases\`)
		}},
		{"edgeai-log", r.EdgeLocal, func(rel string) bool {
			low := strings.ToLower(rel)
			return countSep(rel) == 0 && (strings.HasPrefix(low, "session-") || low == "keepalive.log")
		}},
		{"edgeai-lease", r.EdgeLocal, func(rel string) bool {
			return strings.HasPrefix(strings.ToLower(rel), `leases\`)
		}},
	}
}

// protected names are never deleted even if a rule would match them.
func protected(rel string) bool {
	base := strings.ToLower(filepath.Base(rel))
	low := strings.ToLower(rel)
	switch {
	case base == ".env" || base == "hub.sock" || strings.HasSuffix(base, ".lock") || strings.HasSuffix(base, ".pid"):
		return true
	case base == "audit.jsonl" || strings.HasPrefix(base, "audit.jsonl."):
		return true
	case strings.HasPrefix(low, `profiles\`) || base == "profiles.json":
		return true
	case base == "orchestrator.json" || base == "portal.json" || base == "live.json" || base == "com.edgeai.host.json" || base == "stopped":
		return true
	}
	return false
}

func countSep(p string) int { return strings.Count(p, string(filepath.Separator)) }

// within reports whether p is inside root (and not root itself).
func within(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return false
	}
	return true
}

func runClean(opts cleanOptions) (cleanReport, error) {
	if opts.Now.IsZero() {
		opts.Now = time.Now()
	}
	if opts.OlderThan <= 0 {
		opts.OlderThan = 7 * 24 * time.Hour
	}
	if opts.Roots == (cleanRoots{}) {
		opts.Roots = defaultCleanRoots()
	}
	switch strings.ToLower(strings.TrimSpace(opts.What)) {
	case "", "all":
	case "goui", "edgeai":
	default:
		return cleanReport{}, fmt.Errorf("--what must be all, goui or edgeai, not %q", opts.What)
	}
	rep := cleanReport{Apply: opts.Apply, Items: []cleanItem{}}
	what := strings.ToLower(strings.TrimSpace(opts.What))
	for _, rule := range cleanRules(opts.Roots) {
		if what == "goui" && !strings.HasPrefix(rule.Category, "goui-") {
			continue
		}
		if what == "edgeai" && !strings.HasPrefix(rule.Category, "edgeai-") {
			continue
		}
		if rule.Root == "" {
			continue
		}
		if _, err := os.Stat(rule.Root); err != nil {
			continue // the app was never used on this machine
		}
		err := filepath.WalkDir(rule.Root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil // unreadable entries are skipped
			}
			if d.IsDir() {
				// Never descend into reparse points (junctions/symlinks).
				if d.Type()&fs.ModeSymlink != 0 {
					return filepath.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() || !within(rule.Root, p) {
				return nil
			}
			rel, rerr := filepath.Rel(rule.Root, p)
			if rerr != nil || protected(rel) || !rule.Match(rel) {
				return nil
			}
			info, ierr := d.Info()
			if ierr != nil {
				return nil
			}
			age := opts.Now.Sub(info.ModTime())
			item := cleanItem{Category: rule.Category, Path: p, Size: info.Size(), AgeHours: int(age.Hours())}
			if age < opts.OlderThan {
				item.Action = "kept"
				item.Reason = "recent"
				rep.Items = append(rep.Items, item)
				return nil
			}
			if !opts.Apply {
				item.Action = "would remove"
				rep.Items = append(rep.Items, item)
				return nil
			}
			if rerr := os.Remove(p); rerr != nil {
				item.Action = "kept"
				item.Reason = "in use or not removable: " + rerr.Error()
				rep.Skipped++
				rep.Items = append(rep.Items, item)
				return nil
			}
			item.Action = "removed"
			rep.Items = append(rep.Items, item)
			rep.Removed++
			rep.Freed += info.Size()
			return nil
		})
		if err != nil {
			return rep, err
		}
	}
	if opts.Out != nil {
		if opts.JSON {
			enc := json.NewEncoder(opts.Out)
			enc.SetIndent("", "  ")
			if err := enc.Encode(rep); err != nil {
				return rep, err
			}
		} else {
			writeCleanText(opts.Out, rep, opts.OlderThan)
		}
	}
	return rep, nil
}

func writeCleanText(w io.Writer, rep cleanReport, olderThan time.Duration) {
	for _, it := range rep.Items {
		line := fmt.Sprintf("%-16s %-12s %8d B  %4dh  %s", it.Category, it.Action, it.Size, it.AgeHours, it.Path)
		if it.Reason != "" {
			line += "  (" + it.Reason + ")"
		}
		fmt.Fprintln(w, line)
	}
	mode := "dry run"
	if rep.Apply {
		mode = "applied"
	}
	fmt.Fprintf(w, "\n%s: %d removed, %d skipped, %.1f MB freed (older than %s)\n",
		mode, rep.Removed, rep.Skipped, float64(rep.Freed)/(1<<20), olderThan)
	if !rep.Apply {
		fmt.Fprintln(w, "nothing was deleted; run again with --apply to delete the listed files")
	}
}

func cmdClean(args []string) error {
	fs := newFlagSet("clean")
	var opts cleanOptions
	fs.BoolVar(&opts.Apply, "apply", false, "actually delete; without it nothing is removed")
	fs.DurationVar(&opts.OlderThan, "older-than", 7*24*time.Hour, "only files not modified for this long")
	fs.StringVar(&opts.What, "what", "all", "all, goui or edgeai")
	fs.BoolVar(&opts.JSON, "json", false, "print the report as JSON")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	opts.Out = os.Stdout
	_, err := runClean(opts)
	return err
}
