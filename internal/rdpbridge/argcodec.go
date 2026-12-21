package rdpbridge

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"strings"
)

// The helper runs only a fixed set of commands, so a request does not need to
// carry the JSON text of its arguments: "action", "click", "teams", "Button" and
// the rest are drawn from short lists both ends know, and each becomes one byte.
// A request that fits is sent in this compact form (the Exec op byte has its high
// bit set); anything else, such as an app or action added later that is not in the
// lists, is sent as before, so the lists only have to grow to stay compact, never
// to stay working.
//
//	act:      app, action, control type, nth, name, value
//	teams:    subcommand, then its -flag value pairs
//	snapshot: app, max elements
//
// A compact request of about 14 bytes replaces about 77 for a click.

const execCompact = 0x80 // set on the Exec op byte when Arg is in compact form

// Tables for the compact form. Append only: an entry's position is its code, and
// both ends must agree. Code 0 is the empty string and 0xFF means "text follows".
var (
	cArgApps      = []string{"teams", "slack", "onenote", "storageexplorer"}
	cArgActions   = []string{"invoke", "select", "toggle", "expand", "setvalue", "click", "key", "type", "text"}
	cArgTeamsSubs = []string{"status", "chats", "open", "read", "scroll", "search", "clear-search", "snapshot"}
	cArgFlags     = []string{"hwnd", "chat", "limit", "direction", "steps", "query", "tab", "o", "max"}
	cArgTypes     = []string{
		"Button", "TabItem", "Edit", "MenuItem", "ListItem", "CheckBox", "ComboBox", "Hyperlink", "Text", "Group", "Pane",
		"Document", "TreeItem", "RadioButton", "button", "tabitem", "edit", "menuitem", "listitem", "checkbox", "combobox",
		"hyperlink", "text", "group", "pane", "document", "treeitem", "radiobutton",
	}
)

const cArgEscape = 0xFF

var errNotCompact = errors.New("rdpbridge: argument has no compact form")

// appendCode writes s as its table code, or as an escape plus the text.
func appendCode(b []byte, table []string, s string) []byte {
	if s == "" {
		return append(b, 0)
	}
	for i, t := range table {
		if t == s {
			return append(b, byte(i+1))
		}
	}
	b = append(b, cArgEscape)
	return appendStr(b, s)
}

func (r *reader) code(table []string) string {
	c, ok := r.byte()
	if !ok {
		return ""
	}
	switch {
	case c == 0:
		return ""
	case c == cArgEscape:
		return r.str()
	case int(c) <= len(table):
		return table[c-1]
	}
	r.fail()
	return ""
}

type actArg struct {
	App    string `json:"app"`
	Action string `json:"action"`
	Name   string `json:"name"`
	Type   string `json:"type"`
	Nth    int    `json:"nth"`
	Value  string `json:"value"`
}

type teamsArg struct {
	Args []string `json:"args"`
}

func strictUnmarshal(s string, v any) error {
	dec := json.NewDecoder(strings.NewReader(s))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return errNotCompact
	}
	return nil
}

// compactArg encodes arg for op in compact form. It reports false when there is
// none, or when decoding the result would not give back the same arguments.
func compactArg(op uint8, arg string) ([]byte, bool) {
	var b []byte
	switch op {
	case ExecAppAct:
		var a actArg
		if strictUnmarshal(arg, &a) != nil || a.Nth < 0 {
			return nil, false
		}
		b = appendCode(b, cArgApps, a.App)
		b = appendCode(b, cArgActions, a.Action)
		b = appendCode(b, cArgTypes, a.Type)
		b = binary.AppendUvarint(b, uint64(a.Nth))
		b = appendStr(b, a.Name)
		b = appendStr(b, a.Value)
	case ExecTeams:
		var t teamsArg
		if strictUnmarshal(arg, &t) != nil || len(t.Args) == 0 || len(t.Args)%2 != 1 {
			return nil, false
		}
		b = appendCode(b, cArgTeamsSubs, t.Args[0])
		pairs := (len(t.Args) - 1) / 2
		b = binary.AppendUvarint(b, uint64(pairs))
		for i := 1; i < len(t.Args); i += 2 {
			flag := t.Args[i]
			if !strings.HasPrefix(flag, "-") || strings.HasPrefix(flag, "--") || len(flag) < 2 {
				return nil, false
			}
			b = appendCode(b, cArgFlags, flag[1:])
			b = appendStr(b, t.Args[i+1])
		}
	case ExecAz:
		bb, ok := encodeAz(arg)
		if !ok {
			return nil, false
		}
		b = bb
	case ExecJob:
		bb, ok := encodeJob(arg)
		if !ok {
			return nil, false
		}
		b = bb
	case ExecSQL:
		bb, ok := encodeSQL(arg)
		if !ok {
			return nil, false
		}
		b = bb
	case ExecRecipe:
		bb, ok := encodeRecipe(arg)
		if !ok {
			return nil, false
		}
		b = bb
	case ExecCtx:
		bb, ok := encodeCtx(arg)
		if !ok {
			return nil, false
		}
		b = bb
	case ExecDisk:
		bb, ok := encodeDisk(arg)
		if !ok {
			return nil, false
		}
		b = bb
	case ExecAppSnapshot:
		f := strings.Fields(arg)
		if len(f) < 1 || len(f) > 2 {
			return nil, false
		}
		max := 0
		if len(f) == 2 {
			n, err := strconv.Atoi(f[1])
			if err != nil || n <= 0 || n > 1<<20 {
				return nil, false
			}
			max = n
		}
		b = appendCode(b, cArgApps, f[0])
		b = binary.AppendUvarint(b, uint64(max))
	default:
		return nil, false
	}
	// Only use it when it decodes to the same arguments and is really shorter.
	back, err := expandArg(op, b)
	if err != nil || !sameArg(op, back, arg) || len(b) >= len(arg) {
		return nil, false
	}
	return b, true
}

// expandArg turns a compact argument back into the text the helper's handler for
// op expects.
func expandArg(op uint8, b []byte) (string, error) {
	r := reader{b: b}
	switch op {
	case ExecAppAct:
		a := actArg{App: r.code(cArgApps), Action: r.code(cArgActions), Type: r.code(cArgTypes)}
		a.Nth = int(r.uvarint())
		a.Name = r.str()
		a.Value = r.str()
		if r.err != nil || len(r.b) != 0 {
			return "", errTruncated
		}
		out, err := json.Marshal(a)
		return string(out), err
	case ExecTeams:
		t := teamsArg{Args: []string{r.code(cArgTeamsSubs)}}
		pairs := r.uvarint()
		if pairs > 64 {
			return "", errTruncated
		}
		for i := uint64(0); i < pairs; i++ {
			flag := r.code(cArgFlags)
			t.Args = append(t.Args, "-"+flag, r.str())
		}
		if r.err != nil || len(r.b) != 0 {
			return "", errTruncated
		}
		out, err := json.Marshal(t)
		return string(out), err
	case ExecAz:
		return decodeAz(b)
	case ExecCtx:
		return decodeCtx(b)
	case ExecDisk:
		return decodeDisk(b)
	case ExecRecipe:
		return decodeRecipe(b)
	case ExecSQL:
		return decodeSQL(b)
	case ExecJob:
		return decodeJob(b)
	case ExecAppSnapshot:
		app := r.code(cArgApps)
		max := r.uvarint()
		if r.err != nil || len(r.b) != 0 {
			return "", errTruncated
		}
		if max == 0 {
			return app, nil
		}
		return app + " " + strconv.FormatUint(max, 10), nil
	}
	return "", errNotCompact
}

// sameArg reports whether two argument texts mean the same to op's handler.
func sameArg(op uint8, a, b string) bool {
	switch op {
	case ExecAppAct:
		var x, y actArg
		return strictUnmarshal(a, &x) == nil && strictUnmarshal(b, &y) == nil && x == y
	case ExecTeams:
		var x, y teamsArg
		return strictUnmarshal(a, &x) == nil && strictUnmarshal(b, &y) == nil && reflect.DeepEqual(x, y)
	case ExecAz, ExecCtx, ExecRecipe, ExecSQL, ExecJob, ExecDisk:
		return sameShellArg(op, a, b)
	case ExecAppSnapshot:
		return strings.Join(strings.Fields(a), " ") == strings.Join(strings.Fields(b), " ")
	}
	return a == b
}
