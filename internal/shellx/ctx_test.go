package shellx

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestCtxSetResolveUnset(t *testing.T) {
	c := newCtxStore("")
	if err := c.Set(map[string]string{"rg": "rg-data-prod", "df": "adf-prod", "myvar": "x y"}); err != nil {
		t.Fatal(err)
	}
	got, err := c.Resolve([]string{"datafactory", "list", "-g", "@rg", "--factory-name=@df", "--name", "@myvar", "plain"})
	if err != nil {
		t.Fatal(err)
	}
	want := "datafactory list -g rg-data-prod --factory-name=adf-prod --name x y plain"
	if strings.Join(got, " ") != want {
		t.Errorf("resolved = %q", strings.Join(got, " "))
	}
	c.Unset([]string{"df", "never-set"})
	if _, err := c.Resolve([]string{"@df"}); err == nil || !strings.Contains(err.Error(), "ctx set df=") {
		t.Errorf("unset value resolved or unhelpful error: %v", err)
	}
}

func TestCtxRejectsBadValues(t *testing.T) {
	c := newCtxStore("")
	for _, kv := range []map[string]string{
		{"rg": "a;b"}, {"rg": "a\nb"}, {"rg": "--debug"}, {"rg": ""}, {"rg": "@file"},
		{"rg": strings.Repeat("x", 129)}, {"Bad Key": "x"}, {"1key": "x"}, {"": "x"},
	} {
		if err := c.Set(kv); err == nil {
			t.Errorf("accepted %v", kv)
		}
	}
	if len(c.vals) != 0 {
		t.Errorf("rejected values were stored: %v", c.vals)
	}
}

func TestResolveRefusesAtFiles(t *testing.T) {
	c := newCtxStore("")
	for _, tok := range []string{"@params.json", "@C:\\secret.txt", "@", "@Upper", "--file=@x.json"} {
		if _, err := c.Resolve([]string{"-g", tok}); err == nil {
			t.Errorf("%q passed through", tok)
		}
	}
	// ... except as a JMESPath query, where "@" is the current node.
	got, err := c.Resolve([]string{"--query", "@.name", "--query=@[0]"})
	if err != nil || got[1] != "@.name" || got[2] != "--query=@[0]" {
		t.Errorf("query = %v, %v", got, err)
	}
}

func TestShortIDs(t *testing.T) {
	c := newCtxStore("")
	a := "a1b2c3d4-1111-2222-3333-444455556666"
	if s := c.Short(a); s != "#a1b2c3d4" {
		t.Fatalf("short = %s", s)
	}
	if s := c.Short(strings.ToUpper(a)); s != "#a1b2c3d4" {
		t.Errorf("same id again = %s", s)
	}
	// A different id with the same first 8 characters gets a longer prefix.
	b := "a1b2c3d4-9999-2222-3333-444455556666"
	sb := c.Short(b)
	if len(sb) <= len("#a1b2c3d4") || !strings.HasPrefix(sb, "#a1b2c3d4") {
		t.Fatalf("colliding id = %s", sb)
	}
	got, err := c.Resolve([]string{sb, "#a1b2c3d4"})
	if err != nil || got[0] != b || got[1] != a {
		t.Errorf("resolve = %v, %v", got, err)
	}
	// A longer prefix of the id also works; a prefix shared by both does not.
	if got, err := c.Resolve([]string{"#a1b2c3d41111"}); err != nil || got[0] != a {
		t.Errorf("long prefix = %v, %v", got, err)
	}
	if _, err := c.Resolve([]string{"#a1b2"}); err == nil || !strings.Contains(err.Error(), "more than one") {
		t.Errorf("ambiguous prefix = %v", err)
	}
	if _, err := c.Resolve([]string{"#deadbeef"}); err == nil || !strings.Contains(err.Error(), "not an id") {
		t.Errorf("unknown id = %v", err)
	}
}

func TestShortIDsAreBounded(t *testing.T) {
	c := newCtxStore("")
	first := ""
	for i := 0; i < maxShortIDs+50; i++ {
		id := strings.Replace("00000000-0000-0000-0000-000000000000", "00000000", strings.Repeat("0", 8-len(itoaHex(i)))+itoaHex(i), 1)
		s := c.Short(id)
		if i == 0 {
			first = s
		}
	}
	if len(c.ids) != maxShortIDs {
		t.Errorf("%d ids kept", len(c.ids))
	}
	if _, err := c.Resolve([]string{first}); err == nil {
		t.Error("the oldest id survived")
	}
}

func itoaHex(i int) string {
	const digits = "0123456789abcdef"
	if i == 0 {
		return "0"
	}
	var b []byte
	for ; i > 0; i /= 16 {
		b = append([]byte{digits[i%16]}, b...)
	}
	return string(b)
}

func TestCtxPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "ctx.json")
	c := newCtxStore(path)
	if err := c.Set(map[string]string{"rg": "rg1", "df": "adf1"}); err != nil {
		t.Fatal(err)
	}
	id := "a1b2c3d4-1111-2222-3333-444455556666"
	c.Short(id)
	c.save()

	again := newCtxStore(path)
	if v, _ := again.Get("rg"); v != "rg1" {
		t.Errorf("rg after reload = %q", v)
	}
	if got, err := again.Resolve([]string{"#a1b2c3d4"}); err != nil || got[0] != id {
		t.Errorf("short id after reload = %v, %v", got, err)
	}
	// A damaged file starts empty instead of failing.
	if err := writeFile(path, "{not json"); err != nil {
		t.Fatal(err)
	}
	if v, ok := newCtxStore(path).Get("rg"); ok {
		t.Errorf("damaged file gave %q", v)
	}
}

func TestCtxTableOrder(t *testing.T) {
	c := newCtxStore("")
	_ = c.Set(map[string]string{"zeta": "1", "df": "adf", "alpha": "2", "rg": "rg"})
	var keys []string
	for _, r := range c.Table().Rows {
		keys = append(keys, r[0].(string))
	}
	if strings.Join(keys, ",") != "rg,df,alpha,zeta,ids" {
		t.Errorf("order = %v", keys)
	}
}
