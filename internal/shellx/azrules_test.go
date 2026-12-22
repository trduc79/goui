package shellx

import (
	"strings"
	"testing"
)

func words(s string) []string { return strings.Fields(s) }

func TestCheckAzAllowed(t *testing.T) {
	for _, line := range []string{
		"version",
		"account show",
		"account list",
		"group list",
		"group show -n rg-data",
		"resource list -g @rg",
		"datafactory list",
		"datafactory show -g @rg --factory-name @df",
		"datafactory pipeline list -g @rg --factory-name @df",
		"datafactory pipeline show -g @rg --factory-name @df --name ingest_daily",
		"datafactory pipeline-run show -g @rg --factory-name @df --run-id #a1b2c3d4",
		"datafactory pipeline-run query-by-factory -g @rg --factory-name @df --last-updated-after 2026-12-19T00:00:00Z --last-updated-before 2026-12-20T00:00:00Z",
		"datafactory pipeline-run query-by-factory --filters operand=Status operator=Equals values=Failed",
		"datafactory activity-run query-by-pipeline-run -g @rg --factory-name @df --run-id #a1b2c3d4",
		"datafactory trigger list -g @rg --factory-name @df",
		"datafactory trigger show -g @rg --factory-name @df --name t1",
		"datafactory trigger query-by-factory -g @rg --factory-name @df",
		"datafactory trigger-run query-by-factory -g @rg --factory-name @df",
		"datafactory dataset list -g @rg --factory-name @df",
		"datafactory linked-service list -g @rg --factory-name @df",
		"datafactory linked-service show -g @rg --factory-name @df --name ls1",
		"datafactory integration-runtime list -g @rg --factory-name @df",
		"datafactory integration-runtime get-status -g @rg --factory-name @df --name ir1",
		"datafactory data-flow list -g @rg --factory-name @df",
		"monitor activity-log list -g @rg",
		"sql server list",
		"sql db show -g @rg --server s1 --name d1",
		"storage account list",
		"group list --query [].name",
		"group list --query=[].name",
		"datafactory pipeline list -g=rg --factory-name=adf",
		"group list --top -1",
	} {
		if err := CheckAz(words(line)); err != nil {
			t.Errorf("%q refused: %v", line, err)
		}
	}
}

func TestCheckAzRefused(t *testing.T) {
	cases := []struct{ line, want string }{
		// secrets and tokens
		{"account get-access-token", "token"},
		{"account get-access-token --resource https://database.windows.net/", "token"},
		{"keyvault secret show --vault-name v -n s", "never allowed"},
		{"keyvault secret list --vault-name v", "never allowed"},
		{"storage account keys list -n acct", "keys"},
		{"storage account show-connection-string -n acct", "connection-string"},
		{"storage account generate-sas -n acct", "sas"},
		{"datafactory integration-runtime list-auth-key -g rg --factory-name f --name ir", "key"},
		{"datafactory integration-runtime regenerate-auth-key -g rg --factory-name f --name ir", "key"},
		{"sql server list --secret-name x", "secret"},
		{"group list --password abc", "password"},
		// arbitrary calls
		{"rest --method get --url https://management.azure.com/subscriptions?api-version=2020-01-01", "never allowed"},
		{"login --use-device-code", "never allowed"},
		{"logout", "never allowed"},
		{"extension add --name datafactory", "never allowed"},
		{"configure", "never allowed"},
		{"ad user list", "never allowed"},
		{"role assignment list", "never allowed"},
		// writes
		{"datafactory pipeline create-run -g rg --factory-name f --name p", "write"},
		{"datafactory pipeline create -g rg --factory-name f --name p --pipeline {}", "write"},
		{"datafactory pipeline delete -g rg --factory-name f --name p --yes", "write"},
		{"datafactory pipeline-run cancel -g rg --factory-name f --run-id x", "write"},
		{"datafactory trigger start -g rg --factory-name f --name t", "write"},
		{"datafactory trigger stop -g rg --factory-name f --name t", "write"},
		{"datafactory trigger update -g rg --factory-name f --name t", "write"},
		{"group delete -n rg", "write"},
		{"group create -n rg -l westeurope", "write"},
		{"resource delete --ids x", "write"},
		{"account set --subscription x", "write"},
		{"sql db update -g rg -s s -n d --max-size 1GB", "write"},
		// not on the list
		{"vm list", "allowlist"},
		{"datafactory pipeline", "allowlist"},
		{"datafactory pipeline get", "allowlist"},
		{"datafactory factory-run list", "allowlist"},
		{"storage blob delete", "not allowed"},
		{"storage blob upload", "allowlist"},
		{"sql db list-usages", "allowlist"},
		{"datafactory pipeline list extra words after the path", ""},
		// flags
		{"group list --debug", "not allowed"},
		{"group list --verbose", "not allowed"},
		{"group list -o tsv", "not allowed"},
		{"group list --output table", "not allowed"},
		{"group list --output=yaml", "not allowed"},
		{"group list --help", "not allowed"},
		{"group list --yes", "not allowed"},
		// shape
		{"", "no command"},
		{"-g rg datafactory list", "the command comes first"},
	}
	for _, c := range cases {
		err := CheckAz(words(c.line))
		if err == nil {
			t.Errorf("%q was allowed", c.line)
			continue
		}
		if c.want != "" && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: error %q does not mention %q", c.line, err, c.want)
		}
	}
}

func TestCheckAzValues(t *testing.T) {
	long := strings.Repeat("x", 1025)
	for name, tokens := range map[string][]string{
		"newline in value":  {"group", "show", "-n", "a\nb"},
		"control char":      {"group", "show", "-n", "a\x00b"},
		"long value":        {"group", "show", "-n", long},
		"long query":        {"group", "list", "--query", strings.Repeat("a", 513)},
		"long query equals": {"group", "list", "--query=" + strings.Repeat("a", 513)},
		"too many tokens":   append([]string{"group", "list"}, make([]string, 70)...),
	} {
		if err := CheckAz(tokens); err == nil {
			t.Errorf("%s: allowed", name)
		}
	}
	// A JMESPath query may use quotes and pipes: it is an argument list, not a shell line.
	q := `value[?status=='Failed'] | [0:5].{p:pipelineName,msg:message}`
	if err := CheckAz([]string{"datafactory", "pipeline-run", "show", "--query", q}); err != nil {
		t.Errorf("a JMESPath query with quotes and a pipe was refused: %v", err)
	}
}

func TestCheckAzResolved(t *testing.T) {
	ok := func(orig, res []string) {
		t.Helper()
		if err := checkAzResolved(orig, res); err != nil {
			t.Errorf("%v -> %v refused: %v", orig, res, err)
		}
	}
	bad := func(orig, res []string) {
		t.Helper()
		if err := checkAzResolved(orig, res); err == nil {
			t.Errorf("%v -> %v allowed", orig, res)
		}
	}
	ok([]string{"-g", "@rg"}, []string{"-g", "rg-data"})
	ok([]string{"--query", "@.name"}, []string{"--query", "@.name"}) // JMESPath current node
	bad([]string{"-g", "@rg"}, []string{"-g", "--debug"})            // a value that is a flag
	bad([]string{"-g", "x"}, []string{"-g", "@file.json"})           // az would read a file
	bad([]string{"-g", "@rg"}, []string{"-g", "a\nb"})
}

func TestAzAllowListIsReadOnly(t *testing.T) {
	for _, line := range AzAllowList() {
		verb := line[strings.LastIndexByte(line, ' ')+1:]
		if azWriteVerbs[verb] {
			t.Errorf("%q: a write verb is on the allowlist", line)
		}
		if err := CheckAz(words(strings.TrimPrefix(line, "az "))); err != nil {
			t.Errorf("%q is listed but refused: %v", line, err)
		}
	}
	if len(AzAllowList()) < 25 {
		t.Errorf("allowlist has only %d commands", len(AzAllowList()))
	}
}
