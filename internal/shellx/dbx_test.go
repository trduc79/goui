package shellx

import (
	"context"
	"strings"
	"testing"
)

func TestLoadDbxProfiles(t *testing.T) {
	got, err := LoadDbxProfiles([]string{
		"GOUI_DBX_PROD_PROFILE=prod", "GOUI_DBX_PROD_HOST=adb-1.7.azuredatabricks.net",
		"GOUI_DBX_RISK_PROFILE=risk", "GOUI_OTHER=1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["prod"].Profile != "prod" || got["prod"].Host != "adb-1.7.azuredatabricks.net" || got["risk"].Host != "" {
		t.Errorf("profiles = %+v", got)
	}
	if a, ok := ProfileForHost(got, "ADB-1.7.AZUREDATABRICKS.NET"); !ok || a != "prod" {
		t.Errorf("host = %q %v", a, ok)
	}
	for _, bad := range [][]string{
		{"GOUI_DBX_1X_PROFILE=p"},
		{"GOUI_DBX_X_HOST=h"}, // no profile
		{"GOUI_DBX_X_PROFILE=p", "GOUI_DBX_X_HOST=bad host"},
	} {
		if _, err := LoadDbxProfiles(bad); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
}

func TestCheckDbx(t *testing.T) {
	for _, ok := range [][]string{
		{"jobs", "get-run", "123"}, {"jobs", "list-runs", "--limit", "10"},
		{"clusters", "get", "c-1"}, {"workspace", "export", "/p", "--format", "SOURCE"},
		{"current-user", "me"}, {"api", "get", "/api/2.0/x"}, {"version"},
	} {
		if err := CheckDbx(ok); err != nil {
			t.Errorf("%v: %v", ok, err)
		}
	}
	for _, bad := range [][]string{
		nil, {"secrets", "list"}, {"auth", "login"}, {"jobs", "run-now", "--job-id", "1"},
		{"jobs", "delete", "1"}, {"api", "post", "/x"}, {"jobs", "get-run", "--profile", "evil"},
		{"jobs", "get-run", "-p", "evil"}, {"jobs", "get-run", "--token", "x"},
		{"jobs"}, {"nonsense", "list"}, {"jobs", "get-run", "a\nb"},
	} {
		if err := CheckDbx(bad); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
}

func TestDbxRunnerInjectsProfileAndScrubsEnv(t *testing.T) {
	var gotArgs, gotEnv []string
	var gotExe string
	r := &DbxRunner{
		Exe: "databricks", Alias: "prod", Profile: DbxProfile{Profile: "prod-p"},
		Exec: func(ctx context.Context, exe string, args, env []string) (procResult, error) {
			gotExe, gotArgs, gotEnv = exe, args, env
			return procResult{Stdout: []byte(`{"run_id":1}`)}, nil
		},
	}
	base := []string{"PATH=C:\\bin", "DATABRICKS_TOKEN=secret", "DATABRICKS_HOST=h", "ARM_CLIENT_SECRET=x", "DATABRICKS_CONFIG_PROFILE=other", "KEEP=1"}
	res, err := r.Run(context.Background(), base, []string{"jobs", "get-run", "123"})
	if err != nil {
		t.Fatal(err)
	}
	if gotExe != "databricks" || strings.Join(gotArgs, " ") != "jobs get-run 123 --profile prod-p -o json" {
		t.Errorf("argv = %s %v", gotExe, gotArgs)
	}
	env := strings.Join(gotEnv, "\n")
	for _, bad := range []string{"DATABRICKS_TOKEN", "DATABRICKS_HOST", "ARM_CLIENT_SECRET", "DATABRICKS_CONFIG_PROFILE"} {
		if strings.Contains(env, bad) {
			t.Errorf("%s leaked: %s", bad, env)
		}
	}
	for _, want := range []string{"PATH=C:\\bin", "KEEP=1", "NO_COLOR=1", "DATABRICKS_CLI_DO_NOT_TRACK=1"} {
		if !strings.Contains(env, want) {
			t.Errorf("missing %q in %s", want, env)
		}
	}
	if string(res.Stdout) != `{"run_id":1}` {
		t.Errorf("stdout = %s", res.Stdout)
	}
}

func TestDbxRunnerMapsLoginExpiry(t *testing.T) {
	r := &DbxRunner{Alias: "prod", Profile: DbxProfile{Profile: "prod"},
		Exec: func(ctx context.Context, exe string, args, env []string) (procResult, error) {
			return procResult{Exit: 1, Stderr: "Error: invalid_grant: refresh token expired; run databricks auth login --profile prod"}, nil
		}}
	_, err := r.Run(context.Background(), nil, []string{"jobs", "list"})
	if err == nil || !strings.Contains(err.Error(), "needs a login on the remote") || strings.Contains(err.Error(), "invalid_grant") {
		t.Errorf("err = %v", err)
	}
	// A normal failure keeps the message, redacted.
	r.Exec = func(ctx context.Context, exe string, args, env []string) (procResult, error) {
		return procResult{Exit: 1, Stderr: "boom at https://h/x?sig=SECRET"}, nil
	}
	_, err = r.Run(context.Background(), nil, []string{"jobs", "list"})
	if err == nil || strings.Contains(err.Error(), "SECRET") || !strings.Contains(err.Error(), "boom") {
		t.Errorf("err = %v", err)
	}
	// A refused command never reaches the CLI.
	called := false
	r.Exec = func(ctx context.Context, exe string, args, env []string) (procResult, error) {
		called = true
		return procResult{}, nil
	}
	if _, err := r.Run(context.Background(), nil, []string{"jobs", "run-now"}); err == nil || called {
		t.Errorf("err = %v called = %v", err, called)
	}
}
