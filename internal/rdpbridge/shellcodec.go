package rdpbridge

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"goui/internal/shellreq"
)

// Compact requests for the shell operations (see argcodec.go for the idea): the
// Azure CLI words that make up an ADF exploration, the context keys and the
// options become one byte each. A typed byte costs about 15-25 ms over the link,
// so "az datafactory pipeline-run query-by-factory -g @rg --factory-name @df" goes
// from about 100 bytes of JSON to about 10.
//
// Layout of the options block that starts az requests:
//
//	flags  byte  0x01 max_bytes, 0x02 max_rows, 0x04 raw, 0x08 full_ids,
//	             0x10 cols, 0x20 cell, 0x40 as
//	then, in that order, for each flag set: uvarint max_bytes, uvarint max_rows,
//	(nothing for raw / full_ids), uvarint count + strings, uvarint cell, one byte
//	(1 text, 2 table, 3 json; 0x80 changed; 0x40 an extended options byte follows
//	at the end of the block: bit0 to disk, bits1-2 the format).
//
// The flags byte is full, so the extended options (the disk path) ride in the as
// byte and in one extra byte after it.
//
// az:  options, query (string), uvarint token count, tokens
// ctx: op byte (1 show, 2 set, 3 unset), uvarint count, items
//
// An az token is a code 1..len(cAzWords) from cAzWords, 0xFD + a key byte for
// "@<well-known key>", 0xFE + 4 bytes for "#<8 hex>", or 0xFF + string.

// cAzWords are the az words the ADF/SQL exploration uses most. Append only: a
// word's position is its code, and both ends must agree. At most 252 entries.
var cAzWords = []string{
	// groups and sub-groups
	"datafactory", "pipeline", "pipeline-run", "activity-run", "trigger", "trigger-run", "dataset",
	"linked-service", "integration-runtime", "data-flow", "account", "group", "resource", "monitor",
	"activity-log", "sql", "server", "db", "storage", "version",
	// verbs
	"list", "show", "query-by-factory", "query-by-pipeline-run", "get-status", "get-monitoring-data",
	// flags
	"--resource-group", "-g", "--factory-name", "--name", "-n", "--pipeline-name", "--run-id",
	"--last-updated-after", "--last-updated-before", "--filters", "--query", "--subscription", "--top",
	"--resource-type", "--server", "--trigger-name", "--dataset-name", "--linked-service-name",
	"--integration-runtime-name",
	// filter and status values
	"operand=Status", "operator=Equals", "values=Failed", "values=Succeeded", "values=InProgress",
	"operand=PipelineName", "operand=TriggerName", "operator=In", "Failed", "Succeeded", "InProgress",
	"Cancelled", "Queued",
	// the most common projection
	"[].name",
	// recipe names and their usual parameters (ops 0x29)
	"adf.factories", "adf.pipelines", "adf.pipeline", "adf.runs", "adf.run", "adf.acts", "adf.triggers",
	"adf.trigger-runs", "adf.linked", "adf.datasets", "adf.ir", "adf.health",
	"since=1h", "since=6h", "since=24h", "since=7d", "status=Failed", "status=Succeeded", "status=InProgress",
	// adf write recipes (appended later; the table is append-only)
	"adf.rerun", "adf.cancel", "from=failure", "from=start", "recursive=true", "recursive=false",
}

const (
	azTokCtx     = 0xFD
	azTokShortID = 0xFE
	azTokLiteral = 0xFF
)

// asChanged is set in the "as" byte of the options block when Opts.Changed is on.
const asChanged = 0x80

// asExt is set in the "as" byte when an extended options byte follows at the end
// of the options block. The flags byte is full (0x80 is wait), so the extension
// rides here, in the free bits of the as byte.
const asExt = 0x40

const (
	optMaxBytes = 1 << iota
	optMaxRows
	optRaw
	optFullIDs
	optCols
	optCell
	optAs
	optWait // 0x80
)

// The extended options byte (docs/plan-disktalk.md 9.2): bit0 the result goes to
// the disk path, bits1-2 the export format. The rest is reserved and must be 0.
const (
	extToDisk = 1 << iota
	extFmt0
	extFmt1
	extUsed = extToDisk | extFmt0 | extFmt1
)

// diskFmts are the export formats of the disk path. Append only: an entry's
// position is its code (0 is no format, the helper's default). The extended
// options byte holds the code in two bits, so at most four entries fit.
var diskFmts = []string{"", "csv", "jsonl", "text"}

func diskFmtCode(f string) (byte, bool) {
	for i, t := range diskFmts {
		if t == f {
			return byte(i), true
		}
	}
	return 0, false
}

func diskFmtFromCode(c byte) string {
	if int(c) >= len(diskFmts) {
		return ""
	}
	return diskFmts[c]
}

var shortIDTokenRe = regexp.MustCompile(`^#[0-9a-f]{8}$`)

func asCode(as string) (byte, bool) {
	switch as {
	case "":
		return 0, true
	case shellreq.AsText:
		return 1, true
	case shellreq.AsTable:
		return 2, true
	case shellreq.AsJSON:
		return 3, true
	}
	return 0, false
}

func asFromCode(c byte) (string, bool) {
	switch c {
	case 1:
		return shellreq.AsText, true
	case 2:
		return shellreq.AsTable, true
	case 3:
		return shellreq.AsJSON, true
	}
	return "", false
}

// appendOpts writes the options block; it reports false for options it cannot hold.
func appendOpts(b []byte, o shellreq.Opts) ([]byte, bool) {
	if o.MaxBytes < 0 || o.MaxRows < 0 || o.Cell < 0 || len(o.Cols) > shellreq.MaxCols {
		return nil, false
	}
	if o.To != "" && o.To != shellreq.ToDisk {
		return nil, false
	}
	ac, ok := asCode(o.As)
	if !ok {
		return nil, false
	}
	fc, ok := diskFmtCode(o.Fmt)
	if !ok {
		return nil, false
	}
	var ext byte
	if o.To == shellreq.ToDisk {
		ext |= extToDisk
	}
	ext |= fc << 1
	if ext != 0 {
		ac |= asExt // the extended options byte follows at the end of the block
	}
	if o.Changed {
		ac |= asChanged // rides in the as byte: the flags byte is full
	}
	var flags byte
	if o.MaxBytes > 0 {
		flags |= optMaxBytes
	}
	if o.MaxRows > 0 {
		flags |= optMaxRows
	}
	if o.Raw {
		flags |= optRaw
	}
	if o.FullIDs {
		flags |= optFullIDs
	}
	if len(o.Cols) > 0 {
		flags |= optCols
	}
	if o.Cell > 0 {
		flags |= optCell
	}
	if ac != 0 {
		flags |= optAs
	}
	if o.Wait < 0 {
		return nil, false
	}
	if o.Wait > 0 {
		flags |= optWait
	}
	b = append(b, flags)
	if flags&optMaxBytes != 0 {
		b = binary.AppendUvarint(b, uint64(o.MaxBytes))
	}
	if flags&optMaxRows != 0 {
		b = binary.AppendUvarint(b, uint64(o.MaxRows))
	}
	if flags&optCols != 0 {
		b = binary.AppendUvarint(b, uint64(len(o.Cols)))
		for _, c := range o.Cols {
			b = appendStr(b, c)
		}
	}
	if flags&optCell != 0 {
		b = binary.AppendUvarint(b, uint64(o.Cell))
	}
	if flags&optAs != 0 {
		b = append(b, ac)
	}
	if flags&optWait != 0 {
		b = binary.AppendUvarint(b, uint64(o.Wait))
	}
	if ext != 0 {
		b = append(b, ext)
	}
	return b, true
}

func (r *reader) opts() shellreq.Opts {
	var o shellreq.Opts
	flags, _ := r.byte()
	if flags&optMaxBytes != 0 {
		o.MaxBytes = int(r.uvarint())
	}
	if flags&optMaxRows != 0 {
		o.MaxRows = int(r.uvarint())
	}
	o.Raw = flags&optRaw != 0
	o.FullIDs = flags&optFullIDs != 0
	if flags&optCols != 0 {
		n := r.uvarint()
		if n > shellreq.MaxCols {
			r.fail()
			return o
		}
		for i := uint64(0); i < n; i++ {
			o.Cols = append(o.Cols, r.str())
		}
	}
	if flags&optCell != 0 {
		o.Cell = int(r.uvarint())
	}
	ext := false
	if flags&optAs != 0 {
		c, _ := r.byte()
		o.Changed = c&asChanged != 0
		ext = c&asExt != 0
		c &^= asChanged | asExt
		if c != 0 {
			as, ok := asFromCode(c)
			if !ok {
				r.fail()
			}
			o.As = as
		}
	}
	if flags&optWait != 0 {
		o.Wait = int(r.uvarint())
	}
	if ext {
		e, _ := r.byte()
		if e&^extUsed != 0 {
			r.fail()
		}
		if e&extToDisk != 0 {
			o.To = shellreq.ToDisk
		}
		o.Fmt = diskFmtFromCode((e >> 1) & 3)
	}
	return o
}

// encodeAz returns the compact form of an az request, or false when it has none.
func encodeAz(arg string) ([]byte, bool) {
	var a shellreq.AzReq
	if strictUnmarshal(arg, &a) != nil || len(a.Args) > shellreq.MaxTokens {
		return nil, false
	}
	b, ok := appendOpts(nil, a.Opts)
	if !ok {
		return nil, false
	}
	b = appendStr(b, a.Query)
	b = binary.AppendUvarint(b, uint64(len(a.Args)))
	for _, tok := range a.Args {
		b = appendAzToken(b, tok)
	}
	return b, true
}

func appendAzToken(b []byte, tok string) []byte {
	for i, w := range cAzWords {
		if w == tok {
			return append(b, byte(i+1))
		}
	}
	if len(tok) > 1 && tok[0] == '@' {
		for i, k := range shellreq.CtxKeys {
			if tok[1:] == k {
				return append(b, azTokCtx, byte(i+1))
			}
		}
	}
	if shortIDTokenRe.MatchString(tok) {
		raw, _ := hex.DecodeString(tok[1:])
		return append(append(b, azTokShortID), raw...)
	}
	return appendStr(append(b, azTokLiteral), tok)
}

func (r *reader) azToken() string {
	c, ok := r.byte()
	if !ok {
		return ""
	}
	switch {
	case c == azTokLiteral:
		return r.str()
	case c == azTokCtx:
		k, _ := r.byte()
		if k == 0 || int(k) > len(shellreq.CtxKeys) {
			r.fail()
			return ""
		}
		return "@" + shellreq.CtxKeys[k-1]
	case c == azTokShortID:
		if len(r.b) < 4 {
			r.fail()
			return ""
		}
		s := "#" + hex.EncodeToString(r.b[:4])
		r.b = r.b[4:]
		return s
	case c >= 1 && int(c) <= len(cAzWords):
		return cAzWords[c-1]
	}
	r.fail()
	return ""
}

// encodeRecipe: options, uvarint argument count, name token, argument tokens.
func encodeRecipe(arg string) ([]byte, bool) {
	var a shellreq.RecipeReq
	if strictUnmarshal(arg, &a) != nil || len(a.Args) > shellreq.MaxTokens || a.Name == "" {
		return nil, false
	}
	b, ok := appendOpts(nil, a.Opts)
	if !ok {
		return nil, false
	}
	b = binary.AppendUvarint(b, uint64(len(a.Args)))
	b = appendAzToken(b, a.Name)
	for _, tok := range a.Args {
		b = appendAzToken(b, tok)
	}
	return b, true
}

func decodeRecipe(b []byte) (string, error) {
	r := reader{b: b}
	a := shellreq.RecipeReq{Opts: r.opts()}
	n := r.uvarint()
	if n > shellreq.MaxTokens {
		return "", errTruncated
	}
	a.Name = r.azToken()
	for i := uint64(0); i < n; i++ {
		a.Args = append(a.Args, r.azToken())
	}
	if r.err != nil || len(r.b) != 0 {
		return "", errTruncated
	}
	out, err := json.Marshal(a)
	return string(out), err
}

// encodeSQL: options, host, db, query, uvarint timeout, uvarint param count, params.
func encodeSQL(arg string) ([]byte, bool) {
	var a shellreq.SQLReq
	if strictUnmarshal(arg, &a) != nil || len(a.Params) > shellreq.MaxParams || a.Timeout < 0 {
		return nil, false
	}
	b, ok := appendOpts(nil, a.Opts)
	if !ok {
		return nil, false
	}
	b = appendStr(b, a.Host)
	b = appendStr(b, a.DB)
	b = appendStr(b, a.Query)
	b = binary.AppendUvarint(b, uint64(a.Timeout))
	b = binary.AppendUvarint(b, uint64(len(a.Params)))
	for _, p := range a.Params {
		b = appendStr(b, p)
	}
	return b, true
}

func decodeSQL(b []byte) (string, error) {
	r := reader{b: b}
	a := shellreq.SQLReq{Opts: r.opts()}
	a.Host = r.str()
	a.DB = r.str()
	a.Query = r.str()
	a.Timeout = int(r.uvarint())
	n := r.uvarint()
	if n > shellreq.MaxParams {
		return "", errTruncated
	}
	for i := uint64(0); i < n; i++ {
		a.Params = append(a.Params, r.str())
	}
	if r.err != nil || len(r.b) != 0 {
		return "", errTruncated
	}
	out, err := json.Marshal(a)
	return string(out), err
}

var jobOps = []string{"", shellreq.JobList, shellreq.JobStatus, shellreq.JobGet, shellreq.JobCancel, shellreq.JobDrop}

// encodeJob: options, op code, uvarint id, uvarint from, sort, sum, where count and strings.
func encodeJob(arg string) ([]byte, bool) {
	var a shellreq.JobReq
	if strictUnmarshal(arg, &a) != nil || a.ID < 0 || a.From < 0 || len(a.Where) > 16 {
		return nil, false
	}
	code := byte(0)
	for i, op := range jobOps {
		if i > 0 && op == a.Op {
			code = byte(i)
		}
	}
	if code == 0 {
		return nil, false
	}
	b, ok := appendOpts(nil, a.Opts)
	if !ok {
		return nil, false
	}
	b = append(b, code)
	b = binary.AppendUvarint(b, uint64(a.ID))
	b = binary.AppendUvarint(b, uint64(a.From))
	b = appendStr(b, a.Sort)
	b = appendStr(b, a.Sum)
	b = binary.AppendUvarint(b, uint64(len(a.Where)))
	for _, w := range a.Where {
		b = appendStr(b, w)
	}
	return b, true
}

func decodeJob(b []byte) (string, error) {
	r := reader{b: b}
	a := shellreq.JobReq{Opts: r.opts()}
	c, _ := r.byte()
	if c == 0 || int(c) >= len(jobOps) {
		return "", errTruncated
	}
	a.Op = jobOps[c]
	a.ID = int(r.uvarint())
	a.From = int(r.uvarint())
	a.Sort = r.str()
	a.Sum = r.str()
	n := r.uvarint()
	if n > 16 {
		return "", errTruncated
	}
	for i := uint64(0); i < n; i++ {
		a.Where = append(a.Where, r.str())
	}
	if r.err != nil || len(r.b) != 0 {
		return "", errTruncated
	}
	out, err := json.Marshal(a)
	return string(out), err
}

func decodeAz(b []byte) (string, error) {
	r := reader{b: b}
	a := shellreq.AzReq{Opts: r.opts()}
	a.Query = r.str()
	n := r.uvarint()
	if n > shellreq.MaxTokens {
		return "", errTruncated
	}
	a.Args = make([]string, 0, n)
	for i := uint64(0); i < n; i++ {
		a.Args = append(a.Args, r.azToken())
	}
	if r.err != nil || len(r.b) != 0 {
		return "", errTruncated
	}
	out, err := json.Marshal(a)
	return string(out), err
}

var ctxOps = []string{shellreq.CtxShow, shellreq.CtxSet, shellreq.CtxUnset}

// encodeCtx returns the compact form of a ctx request, or false.
func encodeCtx(arg string) ([]byte, bool) {
	var c shellreq.CtxReq
	if strictUnmarshal(arg, &c) != nil {
		return nil, false
	}
	var b []byte
	switch c.Op {
	case shellreq.CtxShow:
		if len(c.KV) > 0 || len(c.Keys) > 0 {
			return nil, false
		}
		b = append(b, 1, 0)
	case shellreq.CtxSet:
		if len(c.Keys) > 0 || len(c.KV) == 0 || len(c.KV) > 32 {
			return nil, false
		}
		keys := make([]string, 0, len(c.KV))
		for k := range c.KV {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b = append(b, 2)
		b = binary.AppendUvarint(b, uint64(len(keys)))
		for _, k := range keys {
			b = appendCode(b, shellreq.CtxKeys, k)
			b = appendStr(b, c.KV[k])
		}
	case shellreq.CtxUnset:
		if len(c.KV) > 0 || len(c.Keys) == 0 || len(c.Keys) > 32 {
			return nil, false
		}
		b = append(b, 3)
		b = binary.AppendUvarint(b, uint64(len(c.Keys)))
		for _, k := range c.Keys {
			b = appendCode(b, shellreq.CtxKeys, k)
		}
	default:
		return nil, false
	}
	return b, true
}

func decodeCtx(b []byte) (string, error) {
	r := reader{b: b}
	op, _ := r.byte()
	n := r.uvarint()
	if n > 32 {
		return "", errTruncated
	}
	var c shellreq.CtxReq
	switch op {
	case 1:
		c.Op = shellreq.CtxShow
	case 2:
		c.Op = shellreq.CtxSet
		c.KV = map[string]string{}
		for i := uint64(0); i < n; i++ {
			k := r.code(shellreq.CtxKeys)
			c.KV[k] = r.str()
		}
	case 3:
		c.Op = shellreq.CtxUnset
		for i := uint64(0); i < n; i++ {
			c.Keys = append(c.Keys, r.code(shellreq.CtxKeys))
		}
	default:
		return "", errTruncated
	}
	if r.err != nil || len(r.b) != 0 {
		return "", errTruncated
	}
	out, err := json.Marshal(c)
	return string(out), err
}

// diskSubs are the disk operations that have a compact form. Append only: a
// sub-op's position is its code, and 0 is never a sub-op.
//
//	1 status [id]        2 probe
//	3 export id fmt      4 resend id, ranges
//	5 cancel id          6 resume id
//	7 ack id upto
//	8 pull uid sha256 name     9 install uid target
//	10 unzip uid to
var diskSubs = []string{"", shellreq.DiskStatus, shellreq.DiskProbe, shellreq.DiskExport, shellreq.DiskResend, shellreq.DiskCancel, shellreq.DiskResume, shellreq.DiskAck, shellreq.DiskPull, shellreq.DiskInstall, shellreq.DiskUnzip}

// chunkRange is one "a" or "a-b" item of a resend list.
type chunkRange struct{ start, n int }

const maxChunkList = 64

func parseChunks(s string) ([]chunkRange, bool) {
	if s == "" {
		return nil, false
	}
	var out []chunkRange
	for _, item := range strings.Split(s, ",") {
		lo, hi := item, item
		if i := strings.IndexByte(item, '-'); i >= 0 {
			lo, hi = item[:i], item[i+1:]
		}
		a, err1 := strconv.Atoi(lo)
		b, err2 := strconv.Atoi(hi)
		// The decoder checks start+length <= 1<<24, so the last index is 1<<24-1.
		if err1 != nil || err2 != nil || a < 0 || b < a || b >= 1<<24 {
			return nil, false
		}
		out = append(out, chunkRange{start: a, n: b - a + 1})
		if len(out) > maxChunkList {
			return nil, false
		}
	}
	return out, true
}

func formatChunks(rs []chunkRange) string {
	var sb strings.Builder
	for i, rg := range rs {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(strconv.Itoa(rg.start))
		if rg.n > 1 {
			sb.WriteByte('-')
			sb.WriteString(strconv.Itoa(rg.start + rg.n - 1))
		}
	}
	return sb.String()
}

// encodeDisk returns the compact form of a disk request, or false.
func encodeDisk(arg string) ([]byte, bool) {
	var a shellreq.DiskReq
	if strictUnmarshal(arg, &a) != nil || a.ID < 0 {
		return nil, false
	}
	code := byte(0)
	for i, op := range diskSubs {
		if i > 0 && op == a.Op {
			code = byte(i)
			break
		}
	}
	if code == 0 {
		return nil, false
	}
	b := []byte{code}
	switch a.Op {
	case shellreq.DiskStatus:
		if a.Chunks != "" || a.Fmt != "" {
			return nil, false
		}
		b = binary.AppendUvarint(b, uint64(a.ID))
	case shellreq.DiskProbe:
		if a.ID != 0 || a.Chunks != "" || a.Fmt != "" {
			return nil, false
		}
	case shellreq.DiskExport:
		fc, ok := diskFmtCode(a.Fmt)
		if a.ID == 0 || a.Chunks != "" || !ok {
			return nil, false
		}
		b = binary.AppendUvarint(b, uint64(a.ID))
		b = append(b, fc)
	case shellreq.DiskResend:
		rs, ok := parseChunks(a.Chunks)
		if a.ID == 0 || a.Fmt != "" || !ok || formatChunks(rs) != a.Chunks {
			return nil, false
		}
		b = binary.AppendUvarint(b, uint64(a.ID))
		b = binary.AppendUvarint(b, uint64(len(rs)))
		for _, rg := range rs {
			b = binary.AppendUvarint(b, uint64(rg.start))
			b = binary.AppendUvarint(b, uint64(rg.n))
		}
	case shellreq.DiskAck:
		if a.ID == 0 || a.Chunks != "" || a.Fmt != "" || a.Upto < 0 {
			return nil, false
		}
		b = binary.AppendUvarint(b, uint64(a.ID))
		b = binary.AppendUvarint(b, uint64(a.Upto))
	case shellreq.DiskPull:
		uid, uerr := hex.DecodeString(a.UID)
		sha, serr := hex.DecodeString(a.SHA)
		if a.ID != 0 || a.Chunks != "" || a.Fmt != "" || a.Upto != 0 || a.Target != "" || a.To != "" ||
			uerr != nil || len(uid) != 8 || serr != nil || len(sha) != 32 {
			return nil, false
		}
		b = append(append(b, uid...), sha...)
		b = appendStr(b, a.Name)
	case shellreq.DiskInstall:
		uid, uerr := hex.DecodeString(a.UID)
		if a.ID != 0 || a.Chunks != "" || a.Fmt != "" || a.Upto != 0 || a.SHA != "" || a.Name != "" ||
			a.Target == "" || a.To != "" || uerr != nil || len(uid) != 8 {
			return nil, false
		}
		b = append(b, uid...)
		b = appendStr(b, a.Target)
	case shellreq.DiskUnzip:
		uid, uerr := hex.DecodeString(a.UID)
		if a.ID != 0 || a.Chunks != "" || a.Fmt != "" || a.Upto != 0 || a.SHA != "" || a.Name != "" ||
			a.Target != "" || a.To == "" || uerr != nil || len(uid) != 8 {
			return nil, false
		}
		b = append(b, uid...)
		b = appendStr(b, a.To)
	default: // cancel, resume
		if a.ID == 0 || a.Chunks != "" || a.Fmt != "" {
			return nil, false
		}
		b = binary.AppendUvarint(b, uint64(a.ID))
	}
	return b, true
}

// boundedInt reads a uvarint that has to fit an int32 (a job number or a chunk
// index), so the conversion cannot wrap to a negative int.
func (r *reader) boundedInt() int {
	n := r.uvarint()
	if n > 1<<31-1 {
		r.fail()
	}
	return int(n)
}

func decodeDisk(b []byte) (string, error) {
	r := reader{b: b}
	sub, _ := r.byte()
	if sub == 0 || int(sub) >= len(diskSubs) {
		return "", errTruncated
	}
	var a shellreq.DiskReq
	a.Op = diskSubs[sub]
	switch a.Op {
	case shellreq.DiskStatus:
		a.ID = r.boundedInt()
	case shellreq.DiskProbe:
	case shellreq.DiskExport:
		a.ID = r.boundedInt()
		c, _ := r.byte()
		if int(c) >= len(diskFmts) {
			r.fail()
		}
		a.Fmt = diskFmtFromCode(c)
	case shellreq.DiskResend:
		a.ID = r.boundedInt()
		n := r.uvarint()
		if n > maxChunkList {
			return "", errTruncated
		}
		rs := make([]chunkRange, 0, n)
		for i := uint64(0); i < n; i++ {
			start, ln := r.uvarint(), r.uvarint()
			if ln == 0 || start > 1<<24 || ln > 1<<24 || start+ln > 1<<24 {
				r.fail()
			}
			rs = append(rs, chunkRange{start: int(start), n: int(ln)})
		}
		a.Chunks = formatChunks(rs)
	case shellreq.DiskAck:
		a.ID = r.boundedInt()
		a.Upto = r.boundedInt()
	case shellreq.DiskPull:
		var uid [8]byte
		var sha [32]byte
		for i := range uid {
			uid[i], _ = r.byte()
		}
		for i := range sha {
			sha[i], _ = r.byte()
		}
		a.UID, a.SHA, a.Name = hex.EncodeToString(uid[:]), hex.EncodeToString(sha[:]), r.str()
	case shellreq.DiskInstall:
		var uid [8]byte
		for i := range uid {
			uid[i], _ = r.byte()
		}
		a.UID, a.Target = hex.EncodeToString(uid[:]), r.str()
	case shellreq.DiskUnzip:
		var uid [8]byte
		for i := range uid {
			uid[i], _ = r.byte()
		}
		a.UID, a.To = hex.EncodeToString(uid[:]), r.str()
	default:
		a.ID = r.boundedInt()
	}
	if r.err != nil || len(r.b) != 0 {
		return "", errTruncated
	}
	out, err := json.Marshal(a)
	return string(out), err
}

// sameShellArg reports whether two argument texts of a shell op mean the same.
func sameShellArg(op uint8, a, b string) bool {
	switch op {
	case ExecAz:
		var x, y shellreq.AzReq
		return strictUnmarshal(a, &x) == nil && strictUnmarshal(b, &y) == nil && reflect.DeepEqual(x, y)
	case ExecJob:
		var x, y shellreq.JobReq
		return strictUnmarshal(a, &x) == nil && strictUnmarshal(b, &y) == nil && reflect.DeepEqual(x, y)
	case ExecSQL:
		var x, y shellreq.SQLReq
		return strictUnmarshal(a, &x) == nil && strictUnmarshal(b, &y) == nil && reflect.DeepEqual(x, y)
	case ExecRecipe:
		var x, y shellreq.RecipeReq
		return strictUnmarshal(a, &x) == nil && strictUnmarshal(b, &y) == nil && reflect.DeepEqual(x, y)
	case ExecCtx:
		var x, y shellreq.CtxReq
		return strictUnmarshal(a, &x) == nil && strictUnmarshal(b, &y) == nil && reflect.DeepEqual(x, y)
	case ExecDisk:
		var x, y shellreq.DiskReq
		return strictUnmarshal(a, &x) == nil && strictUnmarshal(b, &y) == nil && reflect.DeepEqual(x, y)
	}
	return a == b
}
