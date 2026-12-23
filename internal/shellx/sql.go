package shellx

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"goui/internal/shellreq"
)

// The sql family: one read-only SELECT on a SQL Server the operator configured.
//
// The helper runs a fixed PowerShell template (System.Data.SqlClient, which ships
// with Windows PowerShell 5.1) so goui needs no Go driver. The query and its
// parameters travel to the template in the GOUI_P environment variable, never as
// script text, and the connection is read-only twice over: ApplicationIntent=
// ReadOnly, and a transaction that is always rolled back. The guard (sqlguard.go)
// runs before anything starts. The login's own permissions are the real boundary.
//
// Servers are aliases set in the helper's environment (the .env next to goui.exe):
//
//	GOUI_SQL_RPT_SERVER=sqlprod01.corp.local     # alias "rpt"; "host\instance" and "host,port" work
//	GOUI_SQL_RPT_DATABASE=Reporting              # default database (optional)
//	GOUI_SQL_RPT_AUTH=windows                    # windows (default) | aad | sql
//	GOUI_SQL_RPT_TRUST_CERT=no                   # yes to accept the server certificate unchecked
//	GOUI_SQL_RPT_USER / GOUI_SQL_RPT_PASSWORD    # only for AUTH=sql
//
// The host sends only the alias: the server name never crosses the link.

// SQLHost is one configured server.
type SQLHost struct {
	Server    string
	Database  string
	Auth      string // windows, aad, sql
	TrustCert bool
	User      string
	Password  string
}

var (
	sqlAliasRe  = regexp.MustCompile(`^[a-z][a-z0-9_]{0,23}$`)
	sqlServerRe = regexp.MustCompile(`^[A-Za-z0-9_.\-]+(\\[A-Za-z0-9_.\-]+)?(,[0-9]{1,5})?$`)
	sqlDBRe     = regexp.MustCompile(`^[A-Za-z0-9_ $#@.\-]{1,128}$`)
	sqlUserRe   = regexp.MustCompile(`^[A-Za-z0-9_.@\\\-$ ]{1,128}$`)
)

// LoadSQLHosts reads the GOUI_SQL_<ALIAS>_<FIELD> settings from an environment.
func LoadSQLHosts(environ []string) (map[string]SQLHost, error) {
	const prefix = "GOUI_SQL_"
	fields := []string{"_SERVER", "_DATABASE", "_AUTH", "_TRUST_CERT", "_USER", "_PASSWORD"}
	raw := map[string]map[string]string{}
	for _, kv := range environ {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || !strings.HasPrefix(strings.ToUpper(k), prefix) {
			continue
		}
		rest := strings.ToUpper(k)[len(prefix):]
		for _, f := range fields {
			if strings.HasSuffix(rest, f) && len(rest) > len(f) {
				alias := strings.ToLower(strings.TrimSuffix(rest, f))
				if raw[alias] == nil {
					raw[alias] = map[string]string{}
				}
				raw[alias][f[1:]] = strings.TrimSpace(v)
				break
			}
		}
	}
	out := map[string]SQLHost{}
	for alias, f := range raw {
		if !sqlAliasRe.MatchString(alias) {
			return nil, fmt.Errorf("GOUI_SQL_%s_*: the alias must be letters, digits and _ and start with a letter (at most 24)", strings.ToUpper(alias))
		}
		h := SQLHost{Server: f["SERVER"], Database: f["DATABASE"], Auth: strings.ToLower(f["AUTH"]), User: f["USER"], Password: f["PASSWORD"]}
		if h.Server == "" {
			return nil, fmt.Errorf("GOUI_SQL_%s_SERVER is not set", strings.ToUpper(alias))
		}
		if !sqlServerRe.MatchString(h.Server) {
			return nil, fmt.Errorf("GOUI_SQL_%s_SERVER: use host, host\\instance or host,port", strings.ToUpper(alias))
		}
		if h.Database != "" && !sqlDBRe.MatchString(h.Database) {
			return nil, fmt.Errorf("GOUI_SQL_%s_DATABASE is not a valid database name", strings.ToUpper(alias))
		}
		switch h.Auth {
		case "":
			h.Auth = "windows"
		case "windows", "aad", "sql":
		default:
			return nil, fmt.Errorf("GOUI_SQL_%s_AUTH must be windows, aad or sql", strings.ToUpper(alias))
		}
		if h.Auth == "sql" && (h.User == "" || h.Password == "" || !sqlUserRe.MatchString(h.User)) {
			return nil, fmt.Errorf("GOUI_SQL_%s_AUTH=sql needs GOUI_SQL_%s_USER and GOUI_SQL_%s_PASSWORD", strings.ToUpper(alias), strings.ToUpper(alias), strings.ToUpper(alias))
		}
		switch strings.ToLower(f["TRUST_CERT"]) {
		case "", "no", "false", "0":
		case "yes", "true", "1":
			h.TrustCert = true
		default:
			return nil, fmt.Errorf("GOUI_SQL_%s_TRUST_CERT must be yes or no", strings.ToUpper(alias))
		}
		out[alias] = h
	}
	return out, nil
}

func (s *Service) sqlAliases() []string {
	var out []string
	for a := range s.cfg.SQLHosts {
		out = append(out, a)
	}
	sort.Strings(out)
	return out
}

const sqlReadFns = `
function ConvertTo-GouiCell($v){
 if($v -eq $null -or $v -is [System.DBNull]){return $null}
 $inv=[Globalization.CultureInfo]::InvariantCulture
 if($v -is [datetime]){$s=$v.ToString('yyyy-MM-ddTHH:mm:ss',$inv);if($v.Millisecond -ne 0){$s+=$v.ToString('.fff',$inv)};return $s}
 if($v -is [datetimeoffset]){return $v.UtcDateTime.ToString('yyyy-MM-ddTHH:mm:ss',$inv)+'Z'}
 if($v -is [decimal]){return $v.ToString($inv)}
 if($v -is [byte[]]){$n=[Math]::Min(64,$v.Length);return 'base64:'+[Convert]::ToBase64String($v,0,$n)}
 if($v -is [guid] -or $v -is [timespan]){return $v.ToString()}
 if($v -is [double] -or $v -is [single]){if([double]::IsNaN($v) -or [double]::IsInfinity($v)){return $v.ToString($inv)};return $v}
 if($v -is [string] -or $v -is [bool] -or $v -is [int] -or $v -is [long] -or $v -is [int16] -or $v -is [byte]){return $v}
 return $v.ToString()
}
function Read-GouiRows([ref]$reader,[int]$max){
 $r=$reader.Value
 $n=$r.FieldCount
 $cols=[string[]]::new($n)
 for($i=0;$i -lt $n;$i++){$c=$r.GetName($i);if(-not $c){$c='col'+($i+1)};$cols[$i]=$c}
 $rows=New-Object System.Collections.ArrayList
 $more=$false
 while($r.Read()){
  if($rows.Count -ge $max){$more=$true;break}
  $row=[object[]]::new($n)
  for($i=0;$i -lt $n;$i++){$row[$i]=ConvertTo-GouiCell $r.GetValue($i)}
  [void]$rows.Add($row)
 }
 [ordered]@{cols=$cols;rows=$rows;more=$more}
}
`

const sqlMain = `
$sb=New-Object System.Data.SqlClient.SqlConnectionStringBuilder
$sb['Data Source']=[string]$P.server
if($P.db){$sb['Initial Catalog']=[string]$P.db}
$sb['ApplicationIntent']='ReadOnly'
$sb['Encrypt']=$true
$sb['TrustServerCertificate']=[bool]$P.trust
$sb['Application Name']='goui-readonly'
$sb['Connect Timeout']=15
if($P.auth -eq 'windows'){$sb['Integrated Security']=$true}
if($P.auth -eq 'sql'){$sb['User ID']=[string]$P.user;$sb['Password']=[string]$env:GOUI_SQL_PW}
$cn=New-Object System.Data.SqlClient.SqlConnection $sb.ConnectionString
if($P.auth -eq 'aad'){$cn.AccessToken=$env:GOUI_SQL_TOKEN}
$tx=$null
try{
 $cn.Open()
 $tx=$cn.BeginTransaction()
 $cmd=$cn.CreateCommand()
 $cmd.Transaction=$tx
 $cmd.CommandText=$P.query
 $cmd.CommandTimeout=[int]$P.timeout
 $i=0
 foreach($v in @($P.params)){$i++;[void]$cmd.Parameters.AddWithValue('@p'+$i,[string]$v)}
 $r=$cmd.ExecuteReader()
 try{$out=Read-GouiRows ([ref]$r) ([int]$P.max)}finally{$r.Dispose()}
}finally{
 if($tx -ne $null){try{$tx.Rollback()}catch{}}
 $cn.Dispose()
}
ConvertTo-Json -InputObject $out -Compress -Depth 4
`

// sqlScript is the whole template.
func sqlScript() string {
	return psPrelude + sqlReadFns + sqlMain
}

// sqlInput is what the runner gets.
type sqlInput struct {
	Host   SQLHost
	DB     string
	Query  string
	Params []string
	TimeS  int
	Max    int
	Token  string
}

type sqlRunner func(ctx context.Context, in sqlInput) (procResult, error)

func (s *Service) defaultSQLRunner() sqlRunner {
	return func(ctx context.Context, in sqlInput) (procResult, error) {
		exe, err := findPS(s.cfg.PSExe, s.cfg.UsePwsh)
		if err != nil {
			return procResult{}, err
		}
		p := map[string]any{
			"server": in.Host.Server, "db": in.DB, "auth": in.Host.Auth, "trust": in.Host.TrustCert,
			"user": in.Host.User, "query": in.Query, "params": in.Params, "timeout": in.TimeS, "max": in.Max,
		}
		pj, err := marshalNoEscape(p)
		if err != nil {
			return procResult{}, err
		}
		if len(pj) > 30_000 {
			return procResult{}, errors.New("the query and its parameters are larger than 30000 bytes")
		}
		env := sqlEnvFor(in, pj)
		return s.runPS(ctx, exe, sqlScript(), env, nil)
	}
}

// sqlEnvFor is the child's environment for one query: the call's parameters and,
// for the login that needs it, the password or token (never on a command line).
func sqlEnvFor(in sqlInput, pj []byte) []string {
	env := []string{"GOUI_P=" + string(pj)}
	switch in.Host.Auth {
	case "sql":
		env = append(env, "GOUI_SQL_PW="+in.Host.Password)
	case "aad":
		env = append(env, "GOUI_SQL_TOKEN="+in.Token)
	}
	return env
}

func (s *Service) sqlEnv(in sqlInput) ([]string, error) {
	p := map[string]any{
		"server": in.Host.Server, "db": in.DB, "auth": in.Host.Auth, "trust": in.Host.TrustCert,
		"user": in.Host.User, "query": in.Query, "params": in.Params, "timeout": in.TimeS, "max": in.Max,
	}
	if s.sqlNoFast {
		p["nofast"] = true // tests: use the PowerShell loop instead of the compiled formatter
	}
	pj, err := marshalNoEscape(p)
	if err != nil {
		return nil, err
	}
	if len(pj) > 30_000 {
		return nil, errors.New("the query and its parameters are larger than 30000 bytes")
	}
	return sqlEnvFor(in, pj), nil
}

// sqlToken returns an Azure AD access token for Azure SQL, from az's own login.
// See azToken: it stays in the helper's memory and is never logged or sent.
func (s *Service) sqlToken(ctx context.Context) (string, error) {
	tok, err := s.azToken(ctx, "https://database.windows.net/")
	if err != nil {
		return "", errors.New("could not get an Azure SQL token from az (is az logged in on the remote?)")
	}
	return tok, nil
}

// SQL runs one read-only SELECT.
func (s *Service) SQL(ctx context.Context, arg string) ([]byte, error) {
	t0 := time.Now()
	ent := auditEntry{Op: "sql", Family: "sql", ArgsSHA: argSHA(ctx, arg)}
	var req shellreq.SQLReq
	var err error
	var out []byte
	if err = strictDecode(arg, &req); err != nil {
		err = fmt.Errorf("sql request: %w", err)
	} else {
		out, err = s.sqlReply(ctx, req, &ent, t0)
	}
	ent.MS = time.Since(t0).Milliseconds()
	if err != nil {
		ent.Err = shorten(err.Error(), 200)
	}
	s.audit.write(ent)
	return out, err
}

func (s *Service) sqlReply(ctx context.Context, req shellreq.SQLReq, ent *auditEntry, t0 time.Time) ([]byte, error) {
	if req.To != "" {
		if req.To != shellreq.ToDisk {
			return nil, fmt.Errorf("sql: to must be %q, not %q", shellreq.ToDisk, shorten(req.To, 12))
		}
		return s.sqlToDisk(ctx, req, ent, t0)
	}
	t, more, err := s.sqlTable(ctx, req, ent)
	if err != nil {
		return nil, err
	}
	rep, err := buildTableReply(t, s.shape(req.Opts, s.cfg.Redact))
	if err != nil {
		return nil, err
	}
	rep.More = rep.More || more
	rep.MS = time.Since(t0).Milliseconds()
	ent.Rows = rep.N
	s.ctx.save()
	b, err := marshalNoEscape(rep)
	ent.Bytes = len(b)
	return b, err
}

// sqlTable runs the query and returns the unshaped table and whether the server
// had more rows than were read.
func (s *Service) sqlTable(ctx context.Context, req shellreq.SQLReq, ent *auditEntry) (*Table, bool, error) {
	in, host, alias, err := s.sqlPrepare(ctx, req, ent)
	if err != nil {
		return nil, false, err
	}
	timeout := time.Duration(in.TimeS) * time.Second
	cctx, cancel := context.WithTimeout(ctx, timeout+20*time.Second)
	defer cancel()
	res, err := s.runSQL(cctx, in)
	if err != nil {
		if ctx.Err() != nil || cctx.Err() != nil {
			return nil, false, fmt.Errorf("sql did not finish within %v", timeout)
		}
		return nil, false, fmt.Errorf("sql: %w", err)
	}
	if res.Exit != 0 {
		return nil, false, fmt.Errorf("sql failed: %s", scrubSQLError(psErrorText(res), alias, host))
	}
	if res.Truncated {
		return nil, false, fmt.Errorf("sql: the result is larger than %d MB; select fewer columns or rows", s.cfg.CaptureMax>>20)
	}
	t, more, err := tableFromSQLOutput(res.Stdout)
	if err != nil {
		return nil, false, fmt.Errorf("sql: %v", err)
	}
	return t, more, nil
}

// sqlPrepare checks a request and resolves everything a query needs: the guard,
// the server alias, the database, the timeout and the token. It is shared by the
// table form and the disk form.
func (s *Service) sqlPrepare(ctx context.Context, req shellreq.SQLReq, ent *auditEntry) (sqlInput, SQLHost, string, error) {
	var zero sqlInput
	if !s.cfg.Has("sql") {
		return zero, SQLHost{}, "", errors.New("the sql family is off: start the helper with -shell sql")
	}
	if len(req.Query) > shellreq.MaxSQL {
		return zero, SQLHost{}, "", fmt.Errorf("sql: the query is longer than %d bytes", shellreq.MaxSQL)
	}
	if len(req.Params) > shellreq.MaxParams {
		return zero, SQLHost{}, "", fmt.Errorf("sql: more than %d parameters", shellreq.MaxParams)
	}
	query, err := ValidateSelect(req.Query)
	if err != nil {
		return zero, SQLHost{}, "", err
	}
	alias := req.Host
	if alias == "" {
		alias, _ = s.ctx.Get("sql")
	}
	host, ok := s.cfg.SQLHosts[alias]
	if !ok {
		if alias == "" {
			return zero, SQLHost{}, "", fmt.Errorf("sql: no server given: use host=<alias> or set one with: goui remote ctx set sql=<alias> (configured: %s)", strings.Join(s.sqlAliases(), ", "))
		}
		return zero, SQLHost{}, "", fmt.Errorf("sql: %q is not a configured server (configured: %s)", shorten(alias, 30), strings.Join(s.sqlAliases(), ", "))
	}
	ent.Verb = alias
	db := req.DB
	if db == "" {
		db, _ = s.ctx.Get("db")
	}
	if db == "" {
		db = host.Database
	}
	if db != "" && !sqlDBRe.MatchString(db) {
		return zero, SQLHost{}, "", fmt.Errorf("sql: %q is not a valid database name", shorten(db, 40))
	}
	if s.cfg.Audit == "full" {
		ent.Args, ent.Script = append([]string{alias, db}, req.Params...), query
	}
	ent.ScriptSHA = sha(query)

	timeout := time.Duration(req.Timeout) * time.Second
	if timeout <= 0 {
		timeout = s.cfg.SQLTimeout
	}
	if timeout > s.cfg.SQLMaxTimeout {
		timeout = s.cfg.SQLMaxTimeout
	}
	maxRead := s.cfg.SQLReadRows
	if req.MaxRows > maxRead {
		maxRead = min(req.MaxRows, 5000)
	}
	in := sqlInput{Host: host, DB: db, Query: query, Params: req.Params, TimeS: int(timeout.Seconds()), Max: maxRead}
	if host.Auth == "aad" {
		if in.Token, err = s.sqlToken(ctx); err != nil {
			return zero, SQLHost{}, "", err
		}
	}
	return in, host, alias, nil
}

// scrubSQLError keeps the server name and login out of a message that goes back
// over the link: the alias stands in for the server.
func scrubSQLError(msg, alias string, h SQLHost) string {
	for _, secret := range []string{h.Server, h.User} {
		if secret == "" {
			continue
		}
		re := regexp.MustCompile(`(?i)` + regexp.QuoteMeta(secret))
		repl := alias
		if secret == h.User {
			repl = "<login>"
		}
		msg = re.ReplaceAllString(msg, repl)
	}
	if h.Password != "" {
		msg = strings.ReplaceAll(msg, h.Password, "<password>")
	}
	return shorten(msg, 400)
}

// tableFromSQLOutput reads the template's JSON: columns, rows and the "more" flag.
func tableFromSQLOutput(data []byte) (*Table, bool, error) {
	v, err := decodeOrdered(data)
	if err != nil {
		return nil, false, fmt.Errorf("the result is not JSON: %v", err)
	}
	o, ok := v.(*obj)
	if !ok {
		return nil, false, errors.New("unexpected result shape")
	}
	cols, _ := o.vals["cols"].([]any)
	rows, _ := o.vals["rows"].([]any)
	more, _ := o.vals["more"].(bool)
	t := &Table{Cols: make([]string, len(cols)), Rows: make([][]any, 0, len(rows))}
	seen := map[string]int{}
	for i, c := range cols {
		name := str(c)
		if n := seen[name]; n > 0 {
			seen[name]++
			name = fmt.Sprintf("%s_%d", name, n+1)
		} else {
			seen[name] = 1
		}
		t.Cols[i] = name
	}
	for _, r := range rows {
		arr, _ := r.([]any)
		row := make([]any, len(t.Cols))
		for i := range row {
			if i < len(arr) {
				row[i] = cellOf(arr[i])
			}
		}
		t.Rows = append(t.Rows, row)
	}
	return t, more, nil
}

// CheckSQLRequest is the host's check before it types a request: the guard and
// the size limits.
func CheckSQLRequest(req shellreq.SQLReq) error {
	if len(req.Query) > shellreq.MaxSQL {
		return fmt.Errorf("sql: the query is %d bytes; the limit is %d", len(req.Query), shellreq.MaxSQL)
	}
	if len(req.Params) > shellreq.MaxParams {
		return fmt.Errorf("sql: at most %d parameters", shellreq.MaxParams)
	}
	if req.Host != "" && !sqlAliasRe.MatchString(req.Host) {
		return fmt.Errorf("sql: %q is not a server alias (lower-case letters, digits, _)", shorten(req.Host, 30))
	}
	if req.DB != "" && !sqlDBRe.MatchString(req.DB) {
		return fmt.Errorf("sql: %q is not a valid database name", shorten(req.DB, 40))
	}
	if req.Timeout < 0 || req.Timeout > 600 {
		return errors.New("sql: the timeout is 1..600 seconds")
	}
	if req.To != "" && req.To != shellreq.ToDisk {
		return fmt.Errorf("sql: to must be %q", shellreq.ToDisk)
	}
	if req.FileRef != "" {
		// The query is on the remote: the helper resolves it and checks the
		// text it gets, which knows the guard.
		return nil
	}
	_, err := ValidateSelect(req.Query)
	return err
}
