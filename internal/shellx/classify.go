package shellx

import (
	"crypto/sha1"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// The Radar classifier: a failed leaf activity is turned into a category, the
// rule that matched, a stable signature (for grouping repeats into incidents) and
// the resources named in the message (for the automatic follow-ups).
//
// Rules are data (docs/plan-radar.md section 4). The built-in set is compiled in
// from rules_default.json; an operator's rules.json replaces it wholesale. A rule
// says when it matches (activity types, error codes, regexes on the message, the
// activity or the pipeline name), which named groups to extract, which follow-up
// tools the helper should run at once, and which runbook explains the fix. The
// first matching rule wins, ordered by priority (highest first, then id).

//go:embed rules_default.json
var defaultRulesJSON []byte

// Rule is one classifier rule, as it is written in rules.json.
type Rule struct {
	ID        string   `json:"id"`
	Category  string   `json:"category"`
	Priority  int      `json:"priority,omitempty"`
	When      RuleWhen `json:"when"`
	Extract   []string `json:"extract,omitempty"` // regexes whose named groups are kept
	Followups []string `json:"followups,omitempty"`
	Runbook   string   `json:"runbook,omitempty"`
}

// RuleWhen is the condition of a rule. Every field that is set must match (AND
// between fields); inside one field any of the values may match (OR).
type RuleWhen struct {
	ActivityTypes []string `json:"activity_types,omitempty"` // exact, case-insensitive
	ErrorCodes    []string `json:"error_codes,omitempty"`    // exact
	Message       []string `json:"message,omitempty"`        // regexes on the (redacted) message
	Activity      []string `json:"activity,omitempty"`       // regexes on the activity name
	Pipeline      []string `json:"pipeline,omitempty"`       // regexes on the pipeline name
}

// rulesFile is the on-disk shape of rules.json.
type rulesFile struct {
	Version int    `json:"version,omitempty"`
	Note    string `json:"note,omitempty"`
	Rules   []Rule `json:"rules"`
}

// compiledRule is a Rule with its regexes compiled.
type compiledRule struct {
	Rule
	message  []*regexp.Regexp
	activity []*regexp.Regexp
	pipeline []*regexp.Regexp
	extract  []*regexp.Regexp
}

// RuleSet is an ordered, validated set of rules.
type RuleSet struct {
	rules []compiledRule
}

var (
	defaultRulesOnce sync.Once
	defaultRules     *RuleSet
	defaultRulesErr  error
)

// DefaultRules returns the built-in rule set. It is parsed once; an error can
// only come from a broken embedded file, which the tests catch.
func DefaultRules() *RuleSet {
	defaultRulesOnce.Do(func() {
		defaultRules, defaultRulesErr = ParseRules(defaultRulesJSON)
	})
	if defaultRulesErr != nil {
		return &RuleSet{}
	}
	return defaultRules
}

// LoadRules reads a rules.json file.
func LoadRules(path string) (*RuleSet, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	set, err := ParseRules(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return set, nil
}

// ParseRules validates and compiles a rules document.
func ParseRules(data []byte) (*RuleSet, error) {
	var f rulesFile
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("rules: %w", err)
	}
	if len(f.Rules) == 0 {
		return nil, fmt.Errorf("rules: the list is empty")
	}
	seen := map[string]bool{}
	set := &RuleSet{}
	for i, r := range f.Rules {
		where := fmt.Sprintf("rules[%d]", i)
		if r.ID == "" {
			return nil, fmt.Errorf("%s: id is required", where)
		}
		where = "rule " + r.ID
		if seen[r.ID] {
			return nil, fmt.Errorf("%s: given twice", where)
		}
		seen[r.ID] = true
		if r.Category == "" {
			return nil, fmt.Errorf("%s: category is required", where)
		}
		if r.When.ActivityTypes == nil && r.When.ErrorCodes == nil && r.When.Message == nil && r.When.Activity == nil && r.When.Pipeline == nil {
			return nil, fmt.Errorf("%s: when has no condition (it would match everything)", where)
		}
		cr := compiledRule{Rule: r}
		var err error
		if cr.message, err = compileAll(r.When.Message); err != nil {
			return nil, fmt.Errorf("%s: message: %w", where, err)
		}
		if cr.activity, err = compileAll(r.When.Activity); err != nil {
			return nil, fmt.Errorf("%s: activity: %w", where, err)
		}
		if cr.pipeline, err = compileAll(r.When.Pipeline); err != nil {
			return nil, fmt.Errorf("%s: pipeline: %w", where, err)
		}
		if cr.extract, err = compileAll(r.Extract); err != nil {
			return nil, fmt.Errorf("%s: extract: %w", where, err)
		}
		set.rules = append(set.rules, cr)
	}
	sort.SliceStable(set.rules, func(i, j int) bool {
		if set.rules[i].Priority != set.rules[j].Priority {
			return set.rules[i].Priority > set.rules[j].Priority
		}
		return set.rules[i].ID < set.rules[j].ID
	})
	return set, nil
}

func compileAll(exprs []string) ([]*regexp.Regexp, error) {
	var out []*regexp.Regexp
	for _, e := range exprs {
		re, err := regexp.Compile(e)
		if err != nil {
			return nil, err
		}
		out = append(out, re)
	}
	return out, nil
}

// Rules returns the rules in matching order, for display.
func (s *RuleSet) Rules() []Rule {
	if s == nil {
		return nil
	}
	out := make([]Rule, len(s.rules))
	for i, r := range s.rules {
		out[i] = r.Rule
	}
	return out
}

// FailureInput is one failed leaf activity, as the walk found it.
type FailureInput struct {
	Pipeline     string
	Activity     string
	ActivityType string
	ErrorCode    string
	Message      string
}

// Classification is what the classifier decided about one failure.
type Classification struct {
	Category  string            `json:"cat"`
	Rule      string            `json:"rule,omitempty"`
	Sig       string            `json:"sig"`
	Extract   map[string]string `json:"extract,omitempty"`
	Followups []string          `json:"follow,omitempty"`
	Runbook   string            `json:"runbook,omitempty"`
}

// UnknownCategory is the category when no rule matches.
const UnknownCategory = "unknown"

// Classify matches a failure against the rules. The message should already be
// redacted by the caller (the walk does it); extracted values are redacted again.
func Classify(set *RuleSet, in FailureInput) Classification {
	if set == nil {
		set = DefaultRules()
	}
	for _, r := range set.rules {
		if !r.matches(in) {
			continue
		}
		out := Classification{Category: r.Category, Rule: r.ID, Followups: r.Followups, Runbook: r.Runbook}
		out.Extract = r.extractFrom(in.Message)
		out.Sig = Signature(in.Pipeline, in.Activity, out.Category, in.Message)
		return out
	}
	return Classification{Category: UnknownCategory, Sig: Signature(in.Pipeline, in.Activity, UnknownCategory, in.Message)}
}

func (r *compiledRule) matches(in FailureInput) bool {
	if len(r.When.ActivityTypes) > 0 && !containsFold(r.When.ActivityTypes, in.ActivityType) {
		return false
	}
	if len(r.When.ErrorCodes) > 0 {
		code := strings.TrimSpace(in.ErrorCode)
		ok := false
		for _, c := range r.When.ErrorCodes {
			if strings.EqualFold(c, code) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	if !anyMatch(r.message, in.Message) {
		return false
	}
	if !anyMatch(r.activity, in.Activity) {
		return false
	}
	if !anyMatch(r.pipeline, in.Pipeline) {
		return false
	}
	return true
}

func containsFold(list []string, v string) bool {
	for _, s := range list {
		if strings.EqualFold(s, v) {
			return true
		}
	}
	return false
}

// anyMatch is true when the list is empty or when one of its regexes matches.
func anyMatch(res []*regexp.Regexp, s string) bool {
	if len(res) == 0 {
		return true
	}
	for _, re := range res {
		if re.MatchString(s) {
			return true
		}
	}
	return false
}

// maxExtract is the length a kept extracted value is cut to.
const maxExtract = 120

func (r *compiledRule) extractFrom(msg string) map[string]string {
	out := map[string]string{}
	for _, re := range r.extract {
		names := re.SubexpNames()
		for _, m := range re.FindAllStringSubmatch(msg, -1) {
			for i, name := range names {
				if i == 0 || name == "" || i >= len(m) || m[i] == "" {
					continue
				}
				if _, have := out[name]; !have {
					out[name] = cutRunes(Redact(m[i]), maxExtract)
				}
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

var (
	urlInText  = regexp.MustCompile(`(?i)\b(?:https?|ftp)://[^\s"'<>]+`)
	guidInText = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	// quoted values: 'x', "x" (the shortest run, so two quoted values stay apart)
	quotedInText = regexp.MustCompile(`'[^']*'|"[^"]*"`)
	digitsInText = regexp.MustCompile(`\d+`)
	spaceRun     = regexp.MustCompile(`\s+`)
)

// NormalizeMessage makes a message comparable between runs: lower case, URLs
// without their query string, GUIDs, quoted values and numbers replaced, white
// space collapsed.
func NormalizeMessage(s string) string {
	s = strings.ToLower(s)
	s = urlInText.ReplaceAllStringFunc(s, func(u string) string {
		if i := strings.IndexAny(u, "?#"); i >= 0 {
			u = u[:i]
		}
		return strings.TrimRight(u, ".,;)")
	})
	s = guidInText.ReplaceAllString(s, "*")
	s = quotedInText.ReplaceAllString(s, "'?'")
	s = digitsInText.ReplaceAllString(s, "#")
	s = spaceRun.ReplaceAllString(strings.TrimSpace(s), " ")
	return s
}

// Signature is the stable id of a failure kind: the first 8 hex digits of the
// SHA-1 of the leaf pipeline, the leaf activity, the category and the normalized
// message. Two runs of the same problem share it; a changed error does not.
func Signature(pipeline, activity, category, message string) string {
	h := sha1.Sum([]byte(pipeline + "|" + activity + "|" + category + "|" + NormalizeMessage(message)))
	return hex.EncodeToString(h[:])[:8]
}
