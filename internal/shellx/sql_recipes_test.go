package shellx

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestSQLTriageRecipes(t *testing.T) {
	cases := []struct {
		name  string
		args  []string
		wantQ []string
		wantP []string
	}{
		{"sql.pk", []string{"host=rpt", "dbo.Orders"},
			[]string{"sys.indexes", "OBJECT_ID(@p1)", "is_primary_key"}, []string{"dbo.Orders"}},
		{"sql.dups", []string{"host=rpt", "dbo.Orders", "keys=OrderId,CustomerId", "where=Amount > 0"},
			[]string{"GROUP BY [OrderId], [CustomerId]", "HAVING COUNT(*) > 1", "WHERE (Amount > 0)", "SELECT COUNT(*) AS dup_groups"}, nil},
		{"sql.refs", []string{"host=rpt", "DW.dbo.usp_Load"},
			[]string{"sys.dm_sql_referenced_entities(@p1, 'OBJECT')", "is_selected", "is_updated"}, []string{"dbo.usp_Load"}},
		{"sql.fresh", []string{"host=rpt", "dbo.Orders", "LoadTs"},
			[]string{"MAX([LoadTs])", "DATEADD(day, -1, GETDATE())", "FROM [dbo].[Orders]"}, nil},
	}
	for _, c := range cases {
		var got sqlInput
		s := sqlSvc(t, testHosts, `{"cols":["a"],"rows":[],"more":false}`, func(in sqlInput) { got = in })
		if _, err := s.Recipe(context.Background(), recipeArg(t, c.name, c.args...)); err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		for _, w := range c.wantQ {
			if !strings.Contains(got.Query, w) {
				t.Errorf("%s: query lacks %q:\n%s", c.name, w, got.Query)
			}
		}
		if strings.Join(got.Params, ",") != strings.Join(c.wantP, ",") {
			t.Errorf("%s: params = %v, want %v", c.name, got.Params, c.wantP)
		}
		if got.Host.Server != "sqlprod01.corp.local" {
			t.Errorf("%s: host = %+v", c.name, got.Host)
		}
	}
}

func TestSSISRecipes(t *testing.T) {
	var got sqlInput
	s := sqlSvc(t, testHosts, `{"cols":["a"],"rows":[],"more":false}`, func(in sqlInput) { got = in })
	if _, err := s.Recipe(context.Background(), recipeArg(t, "ssis.errors", "host=rpt", "12345")); err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"catalog.event_messages", "operation_id = @p1", "OnError", "OnTaskFailed"} {
		if !strings.Contains(got.Query, w) {
			t.Errorf("ssis.errors query lacks %q:\n%s", w, got.Query)
		}
	}
	if strings.Join(got.Params, ",") != "12345" {
		t.Errorf("ssis.errors params = %v", got.Params)
	}
	if _, err := s.Recipe(context.Background(), recipeArg(t, "ssis.status", "host=rpt", "12345")); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.Query, "catalog.executions") || !strings.Contains(got.Query, "execution_id = @p1") || strings.Join(got.Params, ",") != "12345" {
		t.Errorf("ssis.status query/params = %q %v", got.Query, got.Params)
	}

	s.now = func() time.Time { return time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC) }
	got = sqlInput{}
	if _, err := s.Recipe(context.Background(), recipeArg(t, "ssis.recent", "host=rpt", "MyPkg", "48h")); err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"catalog.executions", "e.start_time >= @p1", "@p2 = ''", "CASE e.status"} {
		if !strings.Contains(got.Query, w) {
			t.Errorf("ssis.recent query lacks %q:\n%s", w, got.Query)
		}
	}
	if strings.Join(got.Params, ",") != "2026-03-08T12:00:00,%MyPkg%" {
		t.Errorf("ssis.recent params = %v", got.Params)
	}

	if _, err := s.Recipe(context.Background(), recipeArg(t, "ssis.errors", "host=rpt", "12; DROP")); err == nil {
		t.Error("a non-numeric execution id was accepted")
	}
	if _, err := s.Recipe(context.Background(), recipeArg(t, "ssis.status", "host=rpt", "12; DROP")); err == nil {
		t.Error("a non-numeric status id was accepted")
	}
}

func TestSQLTriageRefusals(t *testing.T) {
	for _, c := range []struct {
		name string
		args []string
		want string
	}{
		{"sql.dups", []string{"host=rpt", "dbo.Orders", "keys=a;drop"}, "not a plain column"},
		{"sql.dups", []string{"host=rpt", "dbo.Orders", "keys=a,,b"}, "empty column"},
		{"sql.dups", []string{"host=rpt", "dbo.Orders", "keys=a", "where=x\ny"}, "one line"},
		{"sql.fresh", []string{"host=rpt", "dbo.Orders", "a.b"}, "not a plain column"},
		{"sql.pk", []string{"host=rpt", "a.b.c.d"}, "at most"},
		// The predicate is part of the SELECT and goes through the read-only guard.
		{"sql.dups", []string{"host=rpt", "dbo.Orders", "keys=a", "where=1=1; DELETE FROM t"}, "one statement"},
	} {
		var ran bool
		s := sqlSvc(t, testHosts, `{"cols":[],"rows":[],"more":false}`, func(in sqlInput) { ran = true })
		_, err := s.Recipe(context.Background(), recipeArg(t, c.name, c.args...))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s %v: err = %v, want %q", c.name, c.args, err, c.want)
		}
		if ran {
			t.Errorf("%s %v: the query ran", c.name, c.args)
		}
	}
}
