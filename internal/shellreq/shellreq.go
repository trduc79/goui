// Package shellreq holds the request types of the helper's shell operations
// (PowerShell, Azure CLI, context). Both the helper (internal/shellx) and the
// link codec (internal/rdpbridge, which packs them into a compact form) use the
// same definitions, so the JSON text the host builds and the text the helper
// parses cannot drift apart. It has no dependencies.
package shellreq

import (
	"crypto/sha256"
	"encoding/hex"
)

// Limits shared by the host's checks and the helper's.
const (
	MaxScript = 100_000 // PowerShell script text, bytes
	MaxTokens = 64      // arguments of one az command
	MaxQuery  = 512     // az --query (JMESPath) text, bytes
	MaxValue  = 1024    // one az argument value, bytes
	MaxCols   = 64
	MaxSQL    = 20_000 // SQL text, bytes
	MaxParams = 100    // SQL parameters (@p1..@pN)
)

// Output modes of a PowerShell call.
const (
	AsText  = "text"  // the formatted text a console would show (default)
	AsTable = "table" // objects as CSV, sent as columns and rows
	AsJSON  = "json"  // objects as JSON, sent as columns and rows
)

// Opts are the options every shell call may carry. A zero value means the
// helper's default.
type Opts struct {
	MaxBytes int      `json:"max_bytes,omitempty"` // byte budget of the reply rows
	MaxRows  int      `json:"max_rows,omitempty"`
	Raw      bool     `json:"raw,omitempty"`      // do not shorten times, ids, long text
	FullIDs  bool     `json:"full_ids,omitempty"` // keep GUIDs whole instead of #short ids
	Cols     []string `json:"cols,omitempty"`     // only these columns, in this order
	Cell     int      `json:"cell,omitempty"`     // longest text cell, in characters
	As       string   `json:"as,omitempty"`       // ps: text, table or json
	// Wait is how many seconds the host waits for the answer before the call goes
	// on in the background as a job (helper default 15, at most 100).
	Wait int `json:"wait,omitempty"`
	// Changed (recipes): send only the rows that are new or different since the
	// last call of the same recipe with the same parameters ("same" counts the rest).
	Changed bool `json:"changed,omitempty"`
	// To (sql): "disk" sends the whole result over the disk path instead of back
	// in the reply; the reply is then one small row about the transfer. Fmt is the
	// file format (csv or jsonl, default csv).
	To  string `json:"to,omitempty"`
	Fmt string `json:"fmt,omitempty"`
}

// ToDisk is Opts.To for the disk path.
const ToDisk = "disk"

// AzReq is one Azure CLI command. Args are the words after "az": the command
// path first, then its flags. A word may be "@name" (a context value kept by the
// helper) or "#a1b2c3d4" (a short id the helper handed out earlier).
type AzReq struct {
	Args  []string `json:"args"`
	Query string   `json:"query,omitempty"` // JMESPath, sent as --query
	Opts
}

// PSReq is one PowerShell script. Params reach the script as $P.<name>; they are
// never pasted into the script text.
//
// Script cache: a script the helper has kept (Keep) can be run again by its Hash
// alone, so a script that is run many times crosses the link once. When the helper
// does not have the hash it answers NeedScript and the host sends the text again.
type PSReq struct {
	Script string            `json:"script,omitempty"`
	Hash   string            `json:"hash,omitempty"` // ScriptHash of a script the helper kept; with no Script
	Keep   bool              `json:"keep,omitempty"` // keep Script in the helper's memory under its hash
	Params map[string]string `json:"params,omitempty"`
	// FileRef is an upload on the remote (its uid, or a prefix) instead of a
	// Script: the helper reads the staged file. Only with -disk-update.
	FileRef string `json:"file_ref,omitempty"`
	Opts
}

// CmdReq is one command line for a classic command shell (cmd.exe; Git Bash is
// planned, see docs/plan-gitbash-shell.md). The command is run as it is given:
// it is not a PowerShell script, takes no parameters and has no stdin. The reply
// is always text.
type CmdReq struct {
	Command string `json:"command"`
	Opts
}

// NeedScript is what the helper's error says when it does not hold a script hash.
const NeedScript = "need-script"

// MinCacheScript is the shortest script worth caching: a hash costs about 25 bytes
// of JSON, so a shorter script is sent as it is.
const MinCacheScript = 60

// ScriptHash is the short hash (16 hex digits) the script cache uses.
func ScriptHash(script string) string {
	h := sha256.Sum256([]byte(script))
	return hex.EncodeToString(h[:8])
}

// SQLReq is one read-only SELECT. Host is an alias the helper's operator
// configured (GOUI_SQL_<ALIAS>_SERVER...); the server name itself never crosses
// the link. Params are scalars bound as @p1..@pN. Timeout is in seconds.
type SQLReq struct {
	Host    string   `json:"host,omitempty"` // default: the context value "sql"
	DB      string   `json:"db,omitempty"`   // default: the alias's database, or the context value "db"
	Query   string   `json:"query"`
	Params  []string `json:"params,omitempty"`
	Timeout int      `json:"timeout,omitempty"`
	// FileRef is an upload on the remote (its uid, or a prefix) instead of a
	// Query: the helper reads the staged file. Only with -disk-update.
	FileRef string `json:"file_ref,omitempty"`
	Opts
}

// RecipeReq runs a named recipe (a prepared, read-only exploration such as
// "adf.runs"). Args are "name=value" parameters (the recipe's own, plus rg= and
// df= to override the context) or positional values such as a run id.
type RecipeReq struct {
	Name string   `json:"name"`
	Args []string `json:"args,omitempty"`
	Opts
}

// Job operations (the helper keeps the result of a call that took longer than
// the wait, or that was cut short by the caller's budget).
const (
	JobList   = "list"
	JobStatus = "status"
	JobGet    = "get"
	JobCancel = "cancel"
	JobDrop   = "drop"
)

// JobReq works on a job. get reshapes the stored result without running anything
// again: Where holds "col=value", "col!=value", "col~text" (contains), "col>n" and
// "col<n"; Sort is a column, "-col" for descending; From skips rows (or lines of a
// text result); Sum adds up one column. Opts.Wait makes get wait for a running job.
type JobReq struct {
	Op    string   `json:"op"`
	ID    int      `json:"id,omitempty"`
	Where []string `json:"where,omitempty"`
	Sort  string   `json:"sort,omitempty"`
	From  int      `json:"from,omitempty"`
	Sum   string   `json:"sum,omitempty"`
	Opts
}

// Context operations.
const (
	CtxShow  = "show"
	CtxSet   = "set"
	CtxUnset = "unset"
)

// CtxReq reads or changes the helper's context values.
type CtxReq struct {
	Op   string            `json:"op"`
	KV   map[string]string `json:"kv,omitempty"`   // set
	Keys []string          `json:"keys,omitempty"` // unset
}

// CtxKeys are the well-known context keys. Append only: the compact request form
// sends a key as its position in this list.
//
//	sub  Azure subscription (id or name); added to az calls as --subscription
//	rg   resource group
//	df   data factory name
//	sql  SQL alias (used by the SQL family)
//	db   SQL database
//	tz   display time zone
//
// Any other key made of lower-case letters, digits and "_" is a free variable;
// "@key" in an az argument is replaced by its value.
var CtxKeys = []string{"sub", "rg", "df", "sql", "db", "tz"}

// Disk operations (the bulk path over the redirected drive, docs/plan-disktalk.md).
const (
	DiskStatus  = "status"
	DiskProbe   = "probe"
	DiskExport  = "export"
	DiskResend  = "resend"
	DiskCancel  = "cancel"
	DiskResume  = "resume"
	DiskAck     = "ack"
	DiskPull    = "pull"
	DiskInstall = "install"
	DiskUnzip   = "unzip"
)

// DiskReq is one disk operation. ID is the job number.
type DiskReq struct {
	Op     string `json:"op"`
	ID     int    `json:"id,omitempty"`
	Chunks string `json:"chunks,omitempty"` // resend: "18,20-22"
	Fmt    string `json:"fmt,omitempty"`    // export: csv, jsonl or text
	Upto   int    `json:"upto,omitempty"`   // ack: every chunk up to this index arrived
	// The host-to-remote upload (Phase D4; needs -disk-update on the helper).
	UID    string `json:"uid,omitempty"`    // upload id, 16 hex
	SHA    string `json:"sha256,omitempty"` // pull: sha256 of the whole file, 64 hex
	Name   string `json:"name,omitempty"`   // pull: the file name to keep
	Target string `json:"target,omitempty"` // install: goui or plugin:<name>
	To     string `json:"to,omitempty"`     // unzip: destination directory on the remote
}
