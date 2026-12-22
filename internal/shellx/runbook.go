package shellx

import (
	"fmt"
	"strings"
)

// Runbook drafts: from a failure's category and chain, a first markdown page
// that a person corrects and publishes. Nothing is posted anywhere: the draft
// is the input of a review, not a report.

// categoryHints is the seed text per category (plan section 4).
var categoryHints = map[string]struct{ What, Check, Fix string }{
	"lease": {"A blob still has a lease, so the writer cannot replace it.",
		"The blob's lease state and who holds it (`blob.show`, `blob.leased`).",
		"Break the lease after the preview, then rerun the pipeline."},
	"ssis.lease": {"The SSIS package's output blob is leased.",
		"`ssis.errors` for the first OnError, then the lease on the output path.",
		"Break the lease (preview first), then rerun the package."},
	"ssis": {"The SSIS package failed.",
		"The first OnError/OnTaskFailed message (`ssis.errors <execution id>`).",
		"Fix the source or the package, check leases, rerun."},
	"dbx.activity": {"A Databricks task in the ADF activity failed.",
		"`dbx.run <run id>`: failed task, state_message, error, trace tail.",
		"The notebook's owner fixes the code; a cluster or library problem is retried or escalated."},
	"dbx.workflow": {"A Databricks job run failed on its own schedule.",
		"`dbx.run <run id>` and the job's schedule.",
		"Same as a task failure; check the downstream map."},
	"copy.source": {"The copy could not read its source.",
		"`adf.copy <run> <activity>`: source type, resolved URL, rows read, HTTP code.",
		"5xx or 429: retry later. 401/403: credentials. 4xx: the request changed."},
	"copy.sink.dup": {"The copy hit a duplicate key on the sink.",
		"`adf.copy`, `sql.pk <table>` (the key), `sql.dups <table> keys=...`.",
		"Find the duplicate in the source batch, dedupe or fix the key, rerun."},
	"copy.network": {"The connection to the source or sink failed.",
		"The IR status (`adf.ir`) and the last success on the same linked service.",
		"Rerun; if it repeats, check the IR or the network."},
	"copy.schema": {"The source changed shape.",
		"`adf.copy`: the mapping summary (counts, not data).",
		"Update the mapping to the new columns."},
	"dependency": {"A dependency check stopped the pipeline.",
		"`adf.deps <pipeline> [run]`: what it waited for and that upstream's status.",
		"Usually a symptom: fix or wait for the upstream, not this pipeline."},
	"auth": {"A credential was refused.",
		"The linked service name and type only (never the secret).",
		"Rotate or renew the credential; escalate if it is unclear."},
	"timeout": {"An activity reached its timeout.",
		"Its duration against the p90 for that activity.",
		"Look at the volume or the performance; raise the timeout only if it is justified."},
	"unknown": {"The classifier has no rule for this failure.",
		"The full error text and the activity type.",
		"Add a rule (`rules_default.json`) once the cause is clear; propose it in Review."},
}

// RunbookDraft writes a markdown runbook draft for one failure. It is a DRAFT:
// a person reviews it before anything is published.
func RunbookDraft(cls Classification, steps []ChainStep) string {
	var b strings.Builder
	title := cls.Category
	if title == "" {
		title = UnknownCategory
	}
	fmt.Fprintf(&b, "# Runbook: %s\n\n", title)
	b.WriteString("> Draft from one failure. Review and correct it before publishing.\n\n")
	hint, ok := categoryHints[title]
	if !ok {
		hint = categoryHints[UnknownCategory]
	}
	fmt.Fprintf(&b, "## What it means\n\n%s\n\n## Where it happened\n\n", hint.What)
	if len(steps) == 0 {
		b.WriteString("- (no chain)\n")
	}
	var leaf ChainStep
	for _, st := range steps {
		line := "- " + st.Pipeline
		if st.Activity != "" {
			line += " / " + st.Activity
		}
		if st.Type != "" {
			line += " (" + st.Type + ")"
		}
		if st.Start != "" {
			line += " at " + st.Start
		}
		b.WriteString(line + "\n")
		if st.Cat != "" && leaf.Msg == "" {
			leaf = st
		}
	}
	b.WriteString("\n## The error\n\n")
	if leaf.Msg == "" {
		b.WriteString("(no message)\n")
	} else {
		fmt.Fprintf(&b, "```\n%s\n```\n", leaf.Msg)
	}
	if leaf.In != "" || leaf.Out != "" {
		fmt.Fprintf(&b, "\nFrom `%s` to `%s`.\n", leaf.In, leaf.Out)
	}
	fmt.Fprintf(&b, "\n## What to check\n\n%s\n\n## The usual fix\n\n%s\n\n", hint.Check, hint.Fix)
	fmt.Fprintf(&b, "## Rule\n\n%s (signature `%s`)\n", cls.Rule, cls.Sig)
	return b.String()
}
