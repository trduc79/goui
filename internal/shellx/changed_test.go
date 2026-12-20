package shellx

import "testing"

func TestChangedDiff(t *testing.T) {
	var c changedState
	mk := func(rows ...[]any) *Table { return &Table{Cols: []string{"pipeline", "run", "status"}, Rows: rows} }
	sig := recipeSig("adf.runs", []string{"b=2", "a=1"}, "rg", "df")
	if sig != recipeSig("adf.runs", []string{"a=1", "b=2"}, "rg", "df") || sig == recipeSig("adf.runs", []string{"a=1", "b=2"}, "rg", "df2") {
		t.Error("the signature must ignore argument order and include the context")
	}
	t1 := mk([]any{"p", "r1", "InProgress"}, []any{"p", "r2", "Succeeded"})
	out, same := c.diff(sig, t1)
	if len(out.Rows) != 2 || same != 0 {
		t.Fatalf("first call: %d rows, %d same", len(out.Rows), same)
	}
	// r1 finished, r3 is new, r2 did not change.
	t2 := mk([]any{"p", "r1", "Failed"}, []any{"p", "r2", "Succeeded"}, []any{"p", "r3", "InProgress"})
	out, same = c.diff(sig, t2)
	if len(out.Rows) != 2 || same != 1 || out.Rows[0][1] != "r1" || out.Rows[1][1] != "r3" {
		t.Fatalf("second call: %v, %d same", out.Rows, same)
	}
	// Nothing changed.
	out, same = c.diff(sig, t2)
	if len(out.Rows) != 0 || same != 3 {
		t.Fatalf("third call: %v, %d same", out.Rows, same)
	}
	// Another signature starts afresh; the old ones are capped.
	if out, _ = c.diff("other", t2); len(out.Rows) != 3 {
		t.Error("a different call must see everything")
	}
	for i := 0; i < 2*changedMaxSigs; i++ {
		c.diff(string(rune('A'+i)), t2)
	}
	if len(c.m) > changedMaxSigs {
		t.Errorf("%d signatures kept", len(c.m))
	}
	if keyColumn([]string{"x", "y"}) != 0 || keyColumn([]string{"x", "id"}) != 1 {
		t.Error("keyColumn")
	}
}
