//go:build windows

package shellx

import (
	"context"
	"strings"
	"testing"
	"time"
)

// The reader half of the template is run for real in Windows PowerShell against a
// DataTable reader, which has every value type the conversion has to handle. No
// SQL Server is needed.
func TestSQLTemplateConvertsValues(t *testing.T) {
	s, _ := newTestService(t, "ps", nil)
	exe, err := findPS("", false)
	if err != nil {
		t.Skip(err)
	}
	script := psPrelude + sqlReadFns + `
$t=New-Object System.Data.DataTable
foreach($c in @(@('i',[int]),@('big',[long]),@('d',[decimal]),@('f',[double]),@('nan',[double]),@('s',[string]),@('b',[bool]),
  @('dt',[datetime]),@('dto',[datetimeoffset]),@('g',[guid]),@('bin',[byte[]]),@('n',[string]))){[void]$t.Columns.Add($c[0],$c[1])}
for($k=0;$k -lt 3;$k++){
 $r=$t.NewRow()
 $r['i']=$k;$r['big']=[long]9007199254740993;$r['d']=[decimal]::Parse('12.3400',[cultureinfo]::InvariantCulture);$r['f']=1.5;$r['nan']=[double]::NaN
 $r['s']='caf'+[char]0xe9+" ""q"" x";$r['b']=($k -eq 1)
 $r['dt']=[datetime]::new(2026,3,10,8,30,15,[DateTimeKind]::Utc).AddMilliseconds($k*250)
 $r['dto']=[datetimeoffset]::new(2026,3,10,10,0,0,[timespan]::FromHours(2))
 $r['g']=[guid]'11111111-2222-3333-4444-555555555555'
 $r['bin']=[byte[]](1..100)
 $r['n']=[System.DBNull]::Value
 $t.Rows.Add($r)
}
$reader=$t.CreateDataReader()
$out=Read-GouiRows ([ref]$reader) 2
ConvertTo-Json -InputObject $out -Compress -Depth 4
`
	res, err := s.runPS(context.Background(), exe, script, nil, nil)
	if err != nil || res.Exit != 0 {
		t.Fatalf("run: %v %+v", err, res)
	}
	tab, more, err := tableFromSQLOutput(res.Stdout)
	if err != nil {
		t.Fatalf("%v: %s", err, res.Stdout)
	}
	if !more || len(tab.Rows) != 2 || len(tab.Cols) != 12 {
		t.Fatalf("more=%v rows=%d cols=%d: %s", more, len(tab.Rows), len(tab.Cols), res.Stdout)
	}
	row := map[string]any{}
	for i, c := range tab.Cols {
		row[c] = tab.Rows[1][i]
	}
	want := map[string]string{
		"i": "1", "big": "9007199254740993", "d": "12.3400", "f": "1.5", "nan": "NaN", "s": "café \"q\" x", "b": "true",
		"dt": "2026-03-10T08:30:15.250", "dto": "2026-03-10T08:00:00Z", "g": "11111111-2222-3333-4444-555555555555",
	}
	for k, v := range want {
		if got := ""; true {
			switch x := row[k].(type) {
			case string:
				got = x
			default:
				got = strings.Trim(cellString(x), `"`)
			}
			if got != v {
				t.Errorf("%s = %q, want %q", k, got, v)
			}
		}
	}
	if b, _ := row["bin"].(string); !strings.HasPrefix(b, "base64:") || len(b) > 7+88 {
		t.Errorf("bin = %q", b)
	}
	if row["n"] != nil {
		t.Errorf("n = %v", row["n"])
	}
	// The first row has a whole-second time: no fraction.
	if tab.Rows[0][7] != "2026-03-10T08:30:15" {
		t.Errorf("dt row 0 = %v", tab.Rows[0][7])
	}
}

func cellString(v any) string {
	b, _ := marshalNoEscape(v)
	return string(b)
}

// The whole template runs for real up to the connection: a server that is not
// there gives a clear error, in a few seconds, with the child's output cleaned.
func TestSQLTemplateConnectionFailure(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	hosts := map[string]SQLHost{"nowhere": {Server: "127.0.0.1,1", Auth: "windows", TrustCert: true}}
	fams, _ := ParseFamilies("sql")
	s, err := New(Config{Families: fams, Dir: t.TempDir(), SQLHosts: hosts, SQLTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := findPS("", false); err != nil {
		t.Skip(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	t0 := time.Now()
	_, err = s.SQL(ctx, `{"host":"nowhere","query":"SELECT 1"}`)
	if err == nil || !strings.Contains(err.Error(), "sql failed") {
		t.Fatalf("err = %v", err)
	}
	if m := strings.ToLower(err.Error()); !strings.Contains(m, "network") && !strings.Contains(m, "connect") && !strings.Contains(m, "server") {
		t.Errorf("the failure is not a connection failure (is the template broken?): %v", err)
	}
	if strings.Contains(err.Error(), "127.0.0.1") {
		t.Errorf("the server name is in the error: %v", err)
	}
	t.Logf("failed after %v: %v", time.Since(t0).Round(time.Millisecond), err)
}
