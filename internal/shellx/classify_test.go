package shellx

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultRulesParse(t *testing.T) {
	set := DefaultRules()
	if set == nil || len(set.Rules()) == 0 {
		t.Fatal("the built-in rules did not parse")
	}
	// Priorities are descending: the first rule is the highest.
	rules := set.Rules()
	for i := 1; i < len(rules); i++ {
		if rules[i-1].Priority < rules[i].Priority {
			t.Errorf("rules not ordered by priority: %s (%d) before %s (%d)",
				rules[i-1].ID, rules[i-1].Priority, rules[i].ID, rules[i].Priority)
		}
	}
	// Every category of the plan is covered by at least one seed rule.
	cats := map[string]bool{}
	for _, r := range rules {
		cats[r.Category] = true
	}
	for _, want := range []string{"ssis", "ssis.lease", "lease", "dbx.activity", "dbx.workflow",
		"copy.source", "copy.sink.dup", "copy.network", "copy.schema", "dependency", "auth", "timeout"} {
		if !cats[want] {
			t.Errorf("no seed rule for category %q", want)
		}
	}
}

func TestClassify(t *testing.T) {
	set := DefaultRules()
	cases := []struct {
		name string
		in   FailureInput
		want string
		rule string
	}{
		{"lease", FailureInput{ActivityType: "Copy", Message: "There is currently a lease on the blob and no lease ID was specified."}, "lease", "lease-message"},
		{"lease 412", FailureInput{ActivityType: "Copy", Message: "The remote server returned an error: (412) Precondition Failed."}, "lease", "lease-412"},
		{"ssis lease wins", FailureInput{ActivityType: "ExecuteSSISPackage", Message: "There is currently a lease on the blob."}, "ssis.lease", "lease-ssis"},
		{"pk code", FailureInput{ActivityType: "Copy", ErrorCode: "2627", Message: "Violation of PRIMARY KEY constraint 'PK_Orders'. Cannot insert duplicate key."}, "copy.sink.dup", "sql-pk-violation"},
		{"dbx activity", FailureInput{ActivityType: "DatabricksNotebook", Message: "boom"}, "dbx.activity", "dbx-activity"},
		{"auth", FailureInput{ActivityType: "Copy", Message: "AADSTS7000215: invalid client secret"}, "auth", "auth"},
		{"network", FailureInput{ActivityType: "Copy", Message: "A transport-level error has occurred when receiving results from the server."}, "copy.network", "copy-network"},
		{"schema", FailureInput{ActivityType: "Copy", Message: "TypeConversionFailure: the column does not exist"}, "copy.schema", "copy-schema"},
		{"http 429", FailureInput{ActivityType: "Copy", Message: "The HTTP request returned 429 Too Many Requests"}, "copy.source", "copy-source-http"},
		{"timeout", FailureInput{ActivityType: "Copy", Message: "Operation on target Copy_Orders timed out"}, "timeout", "timeout"},
		{"ssis", FailureInput{ActivityType: "ExecuteSSISPackage", Message: "package failed"}, "ssis", "ssis-activity"},
		{"dependency by name", FailureInput{Activity: "chk_Orders", ActivityType: "Lookup", Message: "no rows"}, "dependency", "dependency-name"},
		{"unknown", FailureInput{ActivityType: "Wait", Message: "something new"}, UnknownCategory, ""},
	}
	for _, c := range cases {
		got := Classify(set, c.in)
		if got.Category != c.want || got.Rule != c.rule {
			t.Errorf("%s: got %s/%s, want %s/%s", c.name, got.Category, got.Rule, c.want, c.rule)
		}
		if got.Sig == "" || len(got.Sig) != 8 {
			t.Errorf("%s: sig = %q", c.name, got.Sig)
		}
	}
}

func TestClassifyExtracts(t *testing.T) {
	set := DefaultRules()
	got := Classify(set, FailureInput{
		ActivityType: "ExecuteSSISPackage",
		Message:      "SSISDB execution 4177 failed: There is currently a lease on the blob https://acct.blob.core.windows.net/raw/gl_20261221.csv?sig=SECRET and no lease ID.",
	})
	if got.Category != "ssis.lease" {
		t.Fatalf("cat = %s", got.Category)
	}
	if got.Extract["blob"] != "https://acct.blob.core.windows.net/raw/gl_20261221.csv" {
		t.Errorf("blob = %q (all %v)", got.Extract["blob"], got.Extract)
	}
	if strings.Contains(strings.Join(values(got.Extract), " "), "SECRET") {
		t.Errorf("a SAS token was kept: %v", got.Extract)
	}
	if got.Extract["execution_id"] != "4177" {
		t.Errorf("execution id = %q", got.Extract["execution_id"])
	}
	if len(got.Followups) == 0 {
		t.Errorf("no follow-ups")
	}

	dup := Classify(set, FailureInput{ActivityType: "Copy", ErrorCode: "2627",
		Message: "Violation of PRIMARY KEY constraint 'PK_Orders'. Cannot insert duplicate key in object 'dbo.Orders'."})
	if dup.Extract["constraint"] != "PK_Orders" {
		t.Errorf("constraint = %v", dup.Extract)
	}
}

func values(m map[string]string) []string {
	var out []string
	for _, v := range m {
		out = append(out, v)
	}
	return out
}

func TestNormalizeAndSignature(t *testing.T) {
	a := "Failed at 2026-12-21T05:14:08 for run 11111111-2222-3333-4444-555555555555: duplicate key 'PK_Orders' value 12345 at https://x.example/a?tok=1"
	b := "Failed at 2027-01-02T09:00:00 for run aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee: duplicate key 'PK_Customers' value 999 at https://x.example/a?tok=2"
	na := NormalizeMessage(a)
	if strings.Contains(na, "12345") || strings.Contains(na, "PK_Orders") || strings.Contains(na, "tok=") || strings.Contains(na, "2026") {
		t.Errorf("not normalized: %q", na)
	}
	if NormalizeMessage(a) != NormalizeMessage(b) {
		t.Errorf("same shape, different normalization:\n%q\n%q", NormalizeMessage(a), NormalizeMessage(b))
	}
	if Signature("P", "A", "cat", a) != Signature("P", "A", "cat", b) {
		t.Error("the signature did not group the same failure shape")
	}
	if Signature("P", "A", "cat", a) == Signature("P", "A", "other", b) {
		t.Error("the category does not change the signature")
	}
	if Signature("P", "A", "cat", a) == Signature("P", "B", "cat", a) {
		t.Error("the activity does not change the signature")
	}
}

func TestRulesFromFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rules.json")
	good := `{"version":1,"rules":[
	  {"id":"low","category":"a","priority":1,"when":{"message":["boom"]}},
	  {"id":"high","category":"b","priority":9,"when":{"activity_types":["Copy"],"message":["Boom"]}},
	  {"id":"ext","category":"c","priority":5,"when":{"message":["key (?P<key>[A-Za-z]+)"]},"extract":["key (?P<key>[A-Za-z]+)"],"followups":["sql.pk"]}
	]}`
	if err := os.WriteFile(path, []byte(good), 0o600); err != nil {
		t.Fatal(err)
	}
	set, err := LoadRules(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := Classify(set, FailureInput{ActivityType: "Copy", Message: "Boom"}); got.Category != "b" {
		t.Errorf("priority not honoured: %+v", got)
	}
	if got := Classify(set, FailureInput{ActivityType: "Wait", Message: "boom"}); got.Category != "a" {
		t.Errorf("fallback: %+v", got)
	}
	got := Classify(set, FailureInput{Message: "key Orders"})
	if got.Extract["key"] != "Orders" || strings.Join(got.Followups, ",") != "sql.pk" {
		t.Errorf("extract = %+v", got)
	}

	for name, body := range map[string]string{
		"empty":         `{"rules":[]}`,
		"no id":         `{"rules":[{"category":"a","when":{"message":["x"]}}]}`,
		"no category":   `{"rules":[{"id":"a","when":{"message":["x"]}}]}`,
		"no condition":  `{"rules":[{"id":"a","category":"a","when":{}}]}`,
		"bad regex":     `{"rules":[{"id":"a","category":"a","when":{"message":["("]}}]}`,
		"twice":         `{"rules":[{"id":"a","category":"a","when":{"message":["x"]}},{"id":"a","category":"b","when":{"message":["y"]}}]}`,
		"unknown field": `{"rules":[{"id":"a","category":"a","when":{"message":["x"]},"oops":1}]}`,
	} {
		if _, err := ParseRules([]byte(body)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
