package mcp

import (
	"fmt"
	"strings"
)

// These adapters keep the helper's checked recipes and remote-shell link as
// the sole source of live triage data.
func radarTriageTools() []tool {
	type spec struct {
		name, description, sub, recipe string
		required, optional             []string
	}
	specs := []spec{
		{"adf_copy", "Read the source, sink and mapping of an ADF copy run.", "adf", "copy", []string{"run"}, []string{"activity"}},
		{"dbx_run", "Read the failed tasks of one Databricks run.", "dbx", "run", []string{"run"}, []string{"ws"}},
		{"dbx_runs", "List recent Databricks runs.", "dbx", "runs", nil, []string{"since", "state", "ws"}},
		{"ssis_errors", "Read SSIS errors for an execution id.", "recipe", "ssis.errors", []string{"id"}, []string{"host", "db"}},
		{"blob_show", "Read one blob's metadata and lease state.", "blob", "show", []string{"path"}, nil},
		{"blob_leased", "List leased blobs under an approved prefix.", "blob", "leased", []string{"path"}, []string{"prefix"}},
		{"sql_dups", "Count duplicate SQL key groups without returning key values.", "sql", "dups", []string{"table", "keys"}, []string{"host", "db"}},
	}
	var tools []tool
	for _, spec := range specs {
		props := map[string]any{}
		for _, field := range append(append([]string(nil), spec.required...), spec.optional...) {
			props[field] = desc(pStr, field+" for the checked "+spec.sub+" recipe")
		}
		toolSpec := spec
		tools = append(tools, tool{
			Name: toolSpec.name, Description: toolSpec.description,
			InputSchema: schema(shellOptionProps(props), toolSpec.required...),
			run: func(a args) (any, error) {
				argv := []string{toolSpec.recipe}
				for _, field := range toolSpec.required {
					v := strings.TrimSpace(a.str(field))
					if v == "" {
						return nil, fmt.Errorf("%s: give %s", toolSpec.name, field)
					}
					argv = append(argv, v)
				}
				for _, field := range toolSpec.optional {
					if v := a.str(field); v != "" {
						if toolSpec.name == "adf_copy" || toolSpec.name == "blob_leased" {
							argv = append(argv, v)
						} else {
							argv = append(argv, field+"="+v)
						}
					}
				}
				return runRemoteShell(toolSpec.sub, shellOptionFlags(a), argv, shellSecs(a))
			},
		})
	}
	tools = append(tools, tool{
		Name:        "fix_break_lease",
		Description: "Preview a stuck blob lease fix. Only supply the state-bound confirmation token from that preview after the user explicitly approves the write; the helper enforces its fix allowlist and audits it.",
		InputSchema: schema(shellOptionProps(map[string]any{
			"path":    desc(pStr, "Approved account/container/blob path."),
			"confirm": desc(pStr, "Optional confirmation token from the preview, after explicit user approval."),
		}), "path"),
		run: func(a args) (any, error) {
			path := strings.TrimSpace(a.str("path"))
			if path == "" {
				return nil, fmt.Errorf("fix_break_lease: give path")
			}
			argv := []string{"lease", path}
			if token := a.str("confirm"); token != "" {
				argv = append(argv, "confirm="+token)
			}
			return runRemoteShell("fix", shellOptionFlags(a), argv, shellSecs(a))
		},
	})
	tools = append(tools, tool{
		Name:        "recover_theobald",
		Description: "Preview recovery of one failed Theobald SSIS component: require an exact reviewed component-to-file mapping, show the locked lease and root pipeline, then—only with explicit user approval and the state-bound confirmation token—break the lease and rerun the root pipeline from failure. It never reruns from the beginning.",
		InputSchema: schema(shellOptionProps(map[string]any{
			"run":      desc(pStr, "Failed top-level or child ADF pipeline run ID."),
			"activity": desc(pStr, "Optional exact ExecuteSSISPackage activity name when the root chain has multiple failed SSIS components."),
			"confirm":  desc(pStr, "Optional one-time confirmation token from the recovery preview, after explicit user approval."),
		}), "run"),
		run: func(a args) (any, error) {
			run := strings.TrimSpace(a.str("run"))
			if run == "" {
				return nil, fmt.Errorf("recover_theobald: give run")
			}
			argv := []string{"theobald-recover", run}
			if activity := strings.TrimSpace(a.str("activity")); activity != "" {
				argv = append(argv, activity)
			}
			if token := a.str("confirm"); token != "" {
				argv = append(argv, "confirm="+token)
			}
			return runRemoteShell("fix", shellOptionFlags(a), argv, shellSecs(a))
		},
	})
	return tools
}
