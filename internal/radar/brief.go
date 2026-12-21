package radar

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// Brief writes the morning brief from the incidents: one block per incident,
// worst impact first, with its root, the runs behind it, the commitments that
// name what it touched, its latest note and its Jira key. It is plain text for
// the conversation and the dashboard's Brief panel; it is never posted
// anywhere, and it carries names and times only, no data values.
func Brief(incs []Incident, commits []Commit, at time.Time) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Radar brief · %s\n\n", at.Format("2006-01-02 15:04"))
	if len(incs) == 0 {
		b.WriteString("No incidents.\n")
		return b.String()
	}
	sorted := append([]Incident(nil), incs...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Impact != sorted[j].Impact {
			return sorted[i].Impact > sorted[j].Impact
		}
		return sorted[i].First.After(sorted[j].First)
	})
	open := 0
	for _, inc := range sorted {
		if inc.State == IncOpen || inc.State == IncAcked {
			open++
		}
	}
	fmt.Fprintf(&b, "%d incidents, %d open or acknowledged, %d commitments.\n", len(sorted), open, len(commits))
	for _, inc := range sorted {
		fmt.Fprintf(&b, "\n## #%s %s · %s", inc.ID, inc.Category, inc.State)
		if inc.Impact > 0 {
			fmt.Fprintf(&b, " · impact %.1f", inc.Impact)
		}
		b.WriteString("\n")
		if inc.Root != "" {
			fmt.Fprintf(&b, "- Root: %s\n", inc.Root)
		}
		if len(inc.Members) > 0 {
			fmt.Fprintf(&b, "- Runs: %s\n", strings.Join(inc.Members, ", "))
		}
		var blocks []string
		for _, c := range commits {
			if dsMatches(c.DS, inc.Root) {
				blocks = append(blocks, fmt.Sprintf("%s (%s, by %s)", c.ID, c.Tier, c.By))
			}
		}
		if len(blocks) > 0 {
			fmt.Fprintf(&b, "- Blocks: %s\n", strings.Join(blocks, ", "))
		} else {
			b.WriteString("- Blocks: no commitment names this root\n")
		}
		if len(inc.Notes) > 0 {
			n := inc.Notes[len(inc.Notes)-1]
			fmt.Fprintf(&b, "- Latest: %s %s: %s %s\n", n.At.Format("15:04"), n.Who, n.Kind, n.Text)
		}
		if inc.Jira != "" {
			fmt.Fprintf(&b, "- Jira: %s\n", inc.Jira)
		}
	}
	return b.String()
}
