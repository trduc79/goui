package shellx

import (
	"encoding/json"
	"sort"
	"strings"
	"sync"
)

// changedState remembers the rows of the last reply of each recipe call, so a
// call with -changed can send only what is new or different (plan 5.6). It lives in
// the helper's memory; the first call, and the first after a helper restart, sends
// everything.
type changedState struct {
	mu    sync.Mutex
	m     map[string]map[string]string // call signature -> row key -> row text
	order []string
}

const changedMaxSigs = 32

// recipeSig identifies "the same call": recipe, parameters and the context it used.
func recipeSig(name string, args []string, rg, df string) string {
	a := append([]string(nil), args...)
	sort.Strings(a)
	return name + "\x00" + strings.Join(a, "\x00") + "\x01" + rg + "\x01" + df
}

// keyColumn picks the column that names a row: the first of the usual identifiers,
// else the first column.
func keyColumn(cols []string) int {
	for _, want := range []string{"run", "id", "name", "activity", "pipeline", "trigger", "key"} {
		for i, c := range cols {
			if c == want {
				return i
			}
		}
	}
	return 0
}

// diff returns the table without the rows that did not change since the last call
// with this signature, and how many were left out. It stores the full table for the
// next call.
func (c *changedState) diff(sig string, t *Table) (*Table, int) {
	k := keyColumn(t.Cols)
	cur := make(map[string]string, len(t.Rows))
	keys := make([]string, len(t.Rows))
	for i, row := range t.Rows {
		var key string
		if k < len(row) {
			kb, _ := json.Marshal(row[k])
			key = string(kb)
		}
		rb, _ := json.Marshal(row)
		keys[i] = key
		cur[key] = string(rb)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]map[string]string{}
	}
	prev, had := c.m[sig]
	if !had {
		c.order = append(c.order, sig)
		for len(c.order) > changedMaxSigs {
			delete(c.m, c.order[0])
			c.order = c.order[1:]
		}
	}
	c.m[sig] = cur
	if !had {
		return t, 0
	}
	out := &Table{Cols: t.Cols, Rows: make([][]any, 0, len(t.Rows))}
	same := 0
	for i, row := range t.Rows {
		if prev[keys[i]] == cur[keys[i]] {
			same++
			continue
		}
		out.Rows = append(out.Rows, row)
	}
	return out, same
}
