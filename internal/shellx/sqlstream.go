package shellx

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"goui/internal/shellreq"
)

// The disk form of a SELECT (Opts.To = "disk"): the rows are not collected into a
// reply. The PowerShell side prints them as it reads them, one JSON array per line,
// and the helper hands each line to the disk path's cutter, so a result of millions
// of rows never sits in memory and is not cut at the usual row limit. The limits
// that stay: the guard (a single read-only SELECT), the read-only connection with a
// transaction that is rolled back, the call's timeout, and the disk path's own
// size limits (-disk-job-max, free space).

// ExportRequest is one streamed result for the disk path.
type ExportRequest struct {
	Job    int    // the job number the call runs as (0 when it is not a job)
	Family string // "sql"
	Verb   string // the server alias, never query text
	Format string // csv or jsonl
	Cols   []string
	Redact bool
	// Feed calls row for every row. It returns an error when the source ended in
	// failure, so a partial result is never taken for a complete one.
	Feed func(row func([]any) error, line func(string) error) error
}

// ExportReply is what the disk path says about the transfer it started.
type ExportReply struct {
	Rows   int64
	Chunks int
	Bytes  int64 // compressed size
	Format string
	Disk   string // the drive's state
}

// ExportFunc cuts the request into chunks and queues them for sending. It returns
// when the data is cut; sending goes on in the background.
type ExportFunc func(ExportRequest) (ExportReply, error)

// SetExporter turns on the disk form of queries. The helper does it when it was
// started with -disk.
func (s *Service) SetExporter(f ExportFunc) { s.export = f }

type jobIDKey struct{}

// sqlStreamRunner starts the query and gives consume its output as a stream.
type sqlStreamRunner func(ctx context.Context, in sqlInput, consume func(io.Reader) error) (procResult, error)

// The fast formatter is compiled once per call with Add-Type (about 0.4 s): 100x
// the speed of formatting in PowerShell. Where Add-Type is not allowed (constrained
// language mode, a locked-down host) the script falls back to the PowerShell loop,
// which is slower (about 14k rows/s) but writes exactly the same lines.
const sqlStreamCS = `using System; using System.Data; using System.Globalization; using System.Text;
public static class GouiRows {
 static readonly CultureInfo Inv = CultureInfo.InvariantCulture;
 public static string Line(IDataRecord r, object[] vals, StringBuilder sb) {
  r.GetValues(vals); sb.Length = 0; sb.Append('[');
  for (int i = 0; i < vals.Length; i++) {
   if (i > 0) sb.Append(',');
   object v = vals[i];
   if (v == null || v is DBNull) { sb.Append("null"); continue; }
   if (v is string) { Str(sb, (string)v); continue; }
   if (v is int || v is long || v is short || v is byte || v is decimal) { sb.Append(((IFormattable)v).ToString(null, Inv)); continue; }
   if (v is double) { double d = (double)v; if (double.IsNaN(d) || double.IsInfinity(d)) Str(sb, d.ToString(Inv)); else sb.Append(d.ToString("R", Inv)); continue; }
   if (v is float) { float f = (float)v; if (float.IsNaN(f) || float.IsInfinity(f)) Str(sb, f.ToString(Inv)); else sb.Append(f.ToString("R", Inv)); continue; }
   if (v is bool) { sb.Append((bool)v ? "true" : "false"); continue; }
   if (v is DateTime) { DateTime t = (DateTime)v; string s = t.ToString("yyyy-MM-ddTHH:mm:ss", Inv); if (t.Millisecond != 0) s += t.ToString(".fff", Inv); Str(sb, s); continue; }
   if (v is DateTimeOffset) { Str(sb, ((DateTimeOffset)v).UtcDateTime.ToString("yyyy-MM-ddTHH:mm:ss", Inv) + "Z"); continue; }
   if (v is byte[]) { byte[] b = (byte[])v; Str(sb, "base64:" + Convert.ToBase64String(b, 0, Math.Min(64, b.Length))); continue; }
   Str(sb, v.ToString());
  }
  sb.Append(']'); return sb.ToString();
 }
 public static string Name(string s) { StringBuilder sb = new StringBuilder(); Str(sb, s); return sb.ToString(); }
 static void Str(StringBuilder sb, string s) {
  sb.Append('"');
  foreach (char c in s) {
   if (c == '"' || c == '\\') { sb.Append('\\'); sb.Append(c); }
   else if (c < 0x20) { sb.Append("\\u"); sb.Append(((int)c).ToString("x4")); }
   else sb.Append(c);
  }
  sb.Append('"');
 }
}`

const sqlStreamFns = `
$inv=[Globalization.CultureInfo]::InvariantCulture
$ctl=New-Object System.Text.RegularExpressions.Regex '[\x00-\x1f]'
$ev=[System.Text.RegularExpressions.MatchEvaluator]{param($m) '\u'+([int][char]$m.Value).ToString('x4')}
function ConvertTo-GouiStr([string]$s){
 $s=$s.Replace('\','\\').Replace('"','\"')
 if($ctl.IsMatch($s)){$s=$ctl.Replace($s,$ev)}
 '"'+$s+'"'
}
$fast=$false
if(-not $P.nofast){try{
 Add-Type -TypeDefinition @'
` + sqlStreamCS + `
'@ -ReferencedAssemblies System.Data
 $fast=$true
}catch{}}
`

const sqlStreamMain = `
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
$w=New-Object System.IO.StreamWriter([Console]::OpenStandardOutput(),(New-Object System.Text.UTF8Encoding $false),65536)
$w.NewLine="` + "`n" + `"
$tx=$null
$count=0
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
 try{
  $n=$r.FieldCount
  $names=[string[]]::new($n)
  for($i=0;$i -lt $n;$i++){$c=$r.GetName($i);if(-not $c){$c='col'+($i+1)};$names[$i]=ConvertTo-GouiStr $c}
  $w.WriteLine('['+([string]::Join(',',$names))+']')
  $vals=[object[]]::new($n)
  if($fast){
   $line=New-Object System.Text.StringBuilder
   while($r.Read()){
    $w.WriteLine([GouiRows]::Line($r,$vals,$line))
    $count++
    if(($count % 5000) -eq 0){$w.Flush()}
   }
  }else{
   $kinds=[int[]]::new($n)
   for($i=0;$i -lt $n;$i++){
    $t=$r.GetFieldType($i)
    $kinds[$i]=if($t -eq [string]){1}elseif($t -eq [int] -or $t -eq [long] -or $t -eq [int16] -or $t -eq [byte] -or $t -eq [decimal]){2}elseif($t -eq [double] -or $t -eq [single]){3}elseif($t -eq [bool]){4}else{6}
   }
   $parts=[string[]]::new($n)
   while($r.Read()){
    [void]$r.GetValues($vals)
    for($i=0;$i -lt $n;$i++){
     $v=$vals[$i]
     if($v -is [System.DBNull]){$parts[$i]='null';continue}
     switch($kinds[$i]){
      1{$parts[$i]=ConvertTo-GouiStr $v}
      2{$parts[$i]=$v.ToString($inv)}
      3{if([double]::IsNaN($v) -or [double]::IsInfinity($v)){$parts[$i]=ConvertTo-GouiStr $v.ToString($inv)}else{$parts[$i]=$v.ToString('R',$inv)}}
      4{$parts[$i]=if($v){'true'}else{'false'}}
      default{$parts[$i]=ConvertTo-GouiStr ([string](ConvertTo-GouiCell $v))}
     }
    }
    $w.WriteLine('['+[string]::Join(',',$parts)+']')
    $count++
    if(($count % 2000) -eq 0){$w.Flush()}
   }
  }
 }finally{$r.Dispose()}
 $w.WriteLine('#end '+$count)
}finally{
 $w.Flush()
 if($tx -ne $null){try{$tx.Rollback()}catch{}}
 $cn.Dispose()
}
`

func sqlStreamScript() string { return psPrelude + sqlReadFns + sqlStreamFns + sqlStreamMain }

func (s *Service) defaultSQLStreamRunner() sqlStreamRunner {
	return func(ctx context.Context, in sqlInput, consume func(io.Reader) error) (procResult, error) {
		exe, err := findPS(s.cfg.PSExe, s.cfg.UsePwsh)
		if err != nil {
			return procResult{}, err
		}
		env, err := s.sqlEnv(in)
		if err != nil {
			return procResult{}, err
		}
		dir := s.tmpDir()
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return procResult{}, err
		}
		f, err := os.CreateTemp(dir, "ps-*.ps1")
		if err != nil {
			return procResult{}, err
		}
		path := f.Name()
		defer os.Remove(path)
		_, werr := f.WriteString("\ufeff" + sqlStreamScript())
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		if werr != nil {
			return procResult{}, werr
		}
		return runProcStream(ctx, procSpec{
			Exe: exe, Env: env, Scrub: scrubEnv, Dir: dir, MaxStderr: 8 << 10,
			Args: []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-OutputFormat", "Text", "-File", path},
		}, consume)
	}
}

// errStreamEnded is returned by the feed when the stream stopped without its end line.
var errStreamEnded = errors.New("the query output ended before its end marker")

// sqlToDisk runs the SELECT as a stream into the disk path and returns a small
// one-row table about the transfer.
func (s *Service) sqlToDisk(ctx context.Context, req shellreq.SQLReq, ent *auditEntry, t0 time.Time) ([]byte, error) {
	if s.export == nil {
		return nil, errors.New("sql: the disk path is off on this helper (start it with -disk; see docs/disk.md)")
	}
	format, err := diskFormat(req.Opts)
	if err != nil {
		return nil, fmt.Errorf("sql: %w", err)
	}
	if len(req.Cols) > 0 {
		return nil, errors.New("sql: -cols does not apply to a result sent to the disk; choose the columns in the SELECT")
	}
	in, host, alias, err := s.sqlPrepare(ctx, req, ent)
	if err != nil {
		return nil, err
	}
	// A streamed query may run as long as a job may (-shell-job-timeout); the
	// server-side command timeout is what bounds a silent query.
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var (
		rep     ExportReply
		expErr  error
		started bool
		stderr  string
	)
	res, perr := s.streamSQL(cctx, in, func(r io.Reader) error {
		br := bufio.NewReaderSize(r, 256<<10)
		header, err := readLine(br)
		if err != nil || !strings.HasPrefix(header, "[") {
			return nil // the process failed before printing; its error is on stderr
		}
		var cols []string
		if err := json.Unmarshal([]byte(header), &cols); err != nil {
			return fmt.Errorf("unexpected output from the query: %v", err)
		}
		started = true
		rep, expErr = s.export(ExportRequest{
			Job: jobIDOf(ctx), Family: "sql", Verb: alias, Format: format, Cols: cols, Redact: s.diskRedact(s.cfg.Redact),
			Feed: func(row func([]any) error, _ func(string) error) error {
				for {
					line, err := readLine(br)
					if err != nil {
						if err == io.EOF {
							return errStreamEnded
						}
						return err
					}
					if strings.HasPrefix(line, "#end ") {
						return nil
					}
					if line == "" {
						continue
					}
					cells, err := decodeRow(line, len(cols))
					if err != nil {
						return err
					}
					if s.diskRedact(s.cfg.Redact) {
						for i, v := range cells {
							cells[i] = redactCell(v)
						}
					}
					if err := row(cells); err != nil {
						return err
					}
				}
			},
		})
		// Drain what is left (the end line when the export stopped early) so the
		// child can finish instead of blocking on a full pipe.
		_, _ = io.Copy(io.Discard, br)
		return expErr
	})
	stderr = scrubSQLError(psErrorText(res), alias, host)
	if perr != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("sql did not finish: %v", ctx.Err())
		}
		if expErr != nil {
			return nil, fmt.Errorf("sql export: %w", scrubErr(expErr, alias, host))
		}
		return nil, fmt.Errorf("sql: %w", scrubErr(perr, alias, host))
	}
	if !started || res.Exit != 0 {
		if stderr == "" {
			stderr = "the query produced no output"
		}
		return nil, fmt.Errorf("sql failed: %s", stderr)
	}
	return s.diskReply(rep, req.Opts, ent, t0)
}

func scrubErr(err error, alias string, h SQLHost) error {
	return errors.New(scrubSQLError(err.Error(), alias, h))
}

func jobIDOf(ctx context.Context) int {
	id, _ := ctx.Value(jobIDKey{}).(int)
	return id
}

// readLine reads one line of any length without its line end.
func readLine(br *bufio.Reader) (string, error) {
	var buf []byte
	for {
		part, isPrefix, err := br.ReadLine()
		if err != nil {
			if len(buf) > 0 && err == io.EOF {
				return string(buf), nil
			}
			return "", err
		}
		buf = append(buf, part...)
		if !isPrefix {
			return string(buf), nil
		}
		if len(buf) > 32<<20 {
			return "", errors.New("a row is larger than 32 MB")
		}
	}
}

// decodeRow reads one row line: a JSON array of scalars (numbers keep their text).
func decodeRow(line string, n int) ([]any, error) {
	dec := json.NewDecoder(strings.NewReader(line))
	dec.UseNumber()
	var cells []any
	if err := dec.Decode(&cells); err != nil {
		return nil, fmt.Errorf("unexpected row from the query: %v", err)
	}
	if len(cells) != n {
		return nil, fmt.Errorf("a row has %d values, the header has %d", len(cells), n)
	}
	return cells, nil
}
