// Package jsonb is a lossless binary form of JSON for the screen link.
//
// The helper's results are JSON, and over the optical link every byte costs
// time. The keys the helper uses ("window_title", "element_count", "automation_id"
// ...) are a fixed, known set, and so are many of the values ("button", "group"),
// so instead of spelling them out each one becomes a code from a table both ends
// share. Whitespace is dropped, small numbers and short strings carry their length
// in the tag byte, and everything else is a varint or a length-prefixed string.
//
// It loses nothing: Decode gives back compact JSON with the same keys in the same
// order and the same values, and numbers keep their exact text. Encode checks
// that itself before it returns, so a document it cannot reproduce exactly (such
// as one with invalid UTF-8) is refused and the caller sends it as it was.
//
// Layout of one value, by its first byte (the tag):
//
//	0x00 null   0x01 false   0x02 true
//	0x03 number kept as text   : uvarint length, bytes
//	0x04 string                : uvarint length, bytes
//	0x05 table string          : uvarint index into ValueTable
//	0x06 integer               : zigzag varint
//	0x07 array                 : uvarint count, values
//	0x08 object                : uvarint count, then (key, value) pairs
//	0x20-0x3F integer 0..31
//	0x40-0x7F string of 0..63 bytes (the bytes follow)
//	0x80-0x9F array of 0..31 values
//	0xA0-0xBF object of 0..31 pairs
//
// An object key is a uvarint: below len(KeyTable) it is an index into KeyTable;
// above, it is len(KeyTable)+n followed by n bytes of key text.
package jsonb

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"unicode/utf8"
)

// KeyTable holds the object keys of the helper's results. Append only: a key's
// position is its code, so reordering or removing would make the two ends
// disagree. A key that is not here still works; it is sent as text.
var KeyTable = []string{
	"name", "type", "x", "y", "w", "h", "id", "hwnd", "window", "window_title", "title", "text", "kind", "selected",
	"elements", "element_count", "truncated", "offscreen", "disabled", "automation_id", "class", "captured_at", "exe",
	"action", "matched", "element", "app", "path", "written", "chats", "messages", "sections", "section", "pinned",
	"presence", "unread", "muted", "mentions", "thread_id", "thread", "threads", "channel", "channels", "channel_id",
	"channel_name", "channel_type", "channel_filter", "conversation", "compose", "view", "status", "tab", "tabs",
	"active_tab", "query", "search_query", "effective_query", "items", "results", "count", "total", "index", "author",
	"time", "timestamp", "message", "reply_count", "replies", "reactions", "emoji", "quote", "last_reply", "is_root",
	"is_reply", "in_thread", "root", "root_ts", "list_title", "value", "workspace", "workspaces", "team", "reused",
	"tab_reused", "restored", "opened", "navigation", "steps_requested", "steps_done", "at_edge", "direction", "detail",
	"depth", "data", "context", "candidates", "ambiguous", "buttons", "links", "panel", "properties", "node",
	"selected_node", "start_path", "end_path", "directories_visited", "blob", "blob_path", "blob_count", "access_tier",
	"writable", "last_modified", "menu", "menu_enabled", "draft", "active", "args", "reply", "session", "ok", "err",
	"nth", "age_sec", "updated", "controls", "foreground", "open", "pin", "queue", "read", "scroll", "search",
	"snapshot", "unpinned", "logs", "prompt", "module", "quiet", "dir", "cmd", "op", "arg", "auth",
	"connect_ms", "call_ms", "queued_ms", "timeout_ms", "type_delay_ms", "new", "m", "t", "at", "age", "status_text",
	// shell replies (columnar tables from the helper's az / PowerShell operations)
	"cols", "rows", "n", "more", "ms", "tz", "s", "key", "job", "state", "verb", "same", "changed",
	// disk (bulk) replies
	"xs", "xc", "xn", "xb", "xt", "kbs", "eta", "disk", "lat", "stuck", "xid", "fmt", "sha256",
}

// ValueTable holds string values that repeat in results. Append only.
var ValueTable = []string{
	"button", "group", "pane", "text", "image", "document", "window", "edit", "list", "listitem", "menuitem", "tabitem",
	"hyperlink", "checkbox", "combobox", "custom", "tree", "treeitem", "toolbar", "scrollbar", "separator", "statusbar",
	"titlebar", "menu", "tab", "table", "header", "chat", "group chat", "meeting", "channel", "team", "conversation",
	"other", "click", "Chats", "Teams", "Favorites", "Copilot", "Quick views", "Available", "Away", "Busy",
	"DoNotDisturb", "Offline", "Messages", "People", "Files", "Communities", "All", "up", "down", "invoke", "select",
	"toggle", "expand", "setvalue", "key", "type", "teams", "slack", "onenote", "storageexplorer",
	// Azure Data Factory run states
	"Succeeded", "Failed", "InProgress", "Cancelled", "Queued", "Cancelling",
}

const (
	tagNull    = 0x00
	tagFalse   = 0x01
	tagTrue    = 0x02
	tagNumber  = 0x03
	tagString  = 0x04
	tagTabStr  = 0x05
	tagInt     = 0x06
	tagArray   = 0x07
	tagObject  = 0x08
	tagSmall   = 0x20 // 0x20..0x3F
	tagShort   = 0x40 // 0x40..0x7F
	tagArrSml  = 0x80 // 0x80..0x9F
	tagObjSml  = 0xA0 // 0xA0..0xBF
	maxDepth   = 64
	maxEntries = 1 << 20
)

var (
	keyIndex = map[string]int{}
	valIndex = map[string]int{}

	// ErrNotJSON means the input is not a single JSON document.
	ErrNotJSON = errors.New("jsonb: not JSON")
	// ErrCorrupt means the binary form is damaged or truncated.
	ErrCorrupt = errors.New("jsonb: corrupt data")
	// ErrNotExact means the document cannot be reproduced exactly, so it must be
	// sent as it is.
	ErrNotExact = errors.New("jsonb: document would not survive exactly")
)

func init() {
	for i, k := range KeyTable {
		if _, dup := keyIndex[k]; !dup {
			keyIndex[k] = i
		}
	}
	for i, v := range ValueTable {
		if _, dup := valIndex[v]; !dup {
			valIndex[v] = i
		}
	}
}

// Encode returns the binary form of the JSON document in data. It fails with
// ErrNotJSON when data is not one JSON document, and with ErrNotExact when the
// binary form would not decode to the very same document.
func Encode(data []byte) ([]byte, error) {
	// Go's decoder quietly replaces invalid UTF-8 and lone surrogate escapes, which
	// would change the document; refuse those rather than alter them.
	if !utf8.Valid(data) || hasSurrogateEscape(data) {
		return nil, ErrNotExact
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var out []byte
	out, err := encodeValue(dec, out, 0)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF { // trailing data
		return nil, ErrNotJSON
	}
	back, err := Decode(out)
	if err != nil || !sameDocument(data, back) {
		return nil, ErrNotExact
	}
	return out, nil
}

func encodeValue(dec *json.Decoder, out []byte, depth int) ([]byte, error) {
	if depth > maxDepth {
		return nil, ErrNotJSON
	}
	tok, err := dec.Token()
	if err != nil {
		return nil, ErrNotJSON
	}
	return encodeToken(dec, tok, out, depth)
}

func encodeToken(dec *json.Decoder, tok json.Token, out []byte, depth int) ([]byte, error) {
	switch v := tok.(type) {
	case nil:
		return append(out, tagNull), nil
	case bool:
		if v {
			return append(out, tagTrue), nil
		}
		return append(out, tagFalse), nil
	case json.Number:
		s := v.String()
		if n, err := strconv.ParseInt(s, 10, 64); err == nil && strconv.FormatInt(n, 10) == s {
			if n >= 0 && n < 32 {
				return append(out, byte(tagSmall+n)), nil
			}
			out = append(out, tagInt)
			return binary.AppendVarint(out, n), nil
		}
		out = append(out, tagNumber)
		return appendText(out, s), nil
	case string:
		if !utf8.ValidString(v) {
			return nil, ErrNotExact
		}
		if i, ok := valIndex[v]; ok {
			out = append(out, tagTabStr)
			return binary.AppendUvarint(out, uint64(i)), nil
		}
		if len(v) < 64 {
			out = append(out, byte(tagShort+len(v)))
			return append(out, v...), nil
		}
		out = append(out, tagString)
		return appendText(out, v), nil
	case json.Delim:
		switch v {
		case '[':
			return encodeArray(dec, out, depth)
		case '{':
			return encodeObject(dec, out, depth)
		}
	}
	return nil, ErrNotJSON
}

// containers are encoded after their count is known, so their items are encoded
// first into a side buffer.
func encodeArray(dec *json.Decoder, out []byte, depth int) ([]byte, error) {
	var body []byte
	n := 0
	for dec.More() {
		var err error
		if body, err = encodeValue(dec, body, depth+1); err != nil {
			return nil, err
		}
		if n++; n > maxEntries {
			return nil, ErrNotJSON
		}
	}
	if _, err := dec.Token(); err != nil { // the closing ]
		return nil, ErrNotJSON
	}
	if n < 32 {
		out = append(out, byte(tagArrSml+n))
	} else {
		out = append(out, tagArray)
		out = binary.AppendUvarint(out, uint64(n))
	}
	return append(out, body...), nil
}

func encodeObject(dec *json.Decoder, out []byte, depth int) ([]byte, error) {
	var body []byte
	n := 0
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return nil, ErrNotJSON
		}
		key, ok := kt.(string)
		if !ok || !utf8.ValidString(key) {
			return nil, ErrNotExact
		}
		body = appendKey(body, key)
		if body, err = encodeValue(dec, body, depth+1); err != nil {
			return nil, err
		}
		if n++; n > maxEntries {
			return nil, ErrNotJSON
		}
	}
	if _, err := dec.Token(); err != nil { // the closing }
		return nil, ErrNotJSON
	}
	if n < 32 {
		out = append(out, byte(tagObjSml+n))
	} else {
		out = append(out, tagObject)
		out = binary.AppendUvarint(out, uint64(n))
	}
	return append(out, body...), nil
}

func appendText(b []byte, s string) []byte {
	b = binary.AppendUvarint(b, uint64(len(s)))
	return append(b, s...)
}

func appendKey(b []byte, k string) []byte {
	if i, ok := keyIndex[k]; ok {
		return binary.AppendUvarint(b, uint64(i))
	}
	b = binary.AppendUvarint(b, uint64(len(KeyTable)+len(k)))
	return append(b, k...)
}

// ---- decoding ----

type reader struct {
	b []byte
}

func (r *reader) byte() (byte, error) {
	if len(r.b) == 0 {
		return 0, ErrCorrupt
	}
	c := r.b[0]
	r.b = r.b[1:]
	return c, nil
}

func (r *reader) uvarint() (uint64, error) {
	v, n := binary.Uvarint(r.b)
	if n <= 0 {
		return 0, ErrCorrupt
	}
	r.b = r.b[n:]
	return v, nil
}

func (r *reader) take(n uint64) ([]byte, error) {
	if uint64(len(r.b)) < n {
		return nil, ErrCorrupt
	}
	v := r.b[:n]
	r.b = r.b[n:]
	return v, nil
}

// Decode returns the compact JSON text for a document made by Encode.
func Decode(b []byte) ([]byte, error) {
	r := reader{b: b}
	var out bytes.Buffer
	if err := decodeValue(&r, &out, 0); err != nil {
		return nil, err
	}
	if len(r.b) != 0 {
		return nil, ErrCorrupt
	}
	return out.Bytes(), nil
}

func writeString(out *bytes.Buffer, s string) {
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	out.Truncate(out.Len() - 1) // the newline Encode adds
}

func decodeValue(r *reader, out *bytes.Buffer, depth int) error {
	if depth > maxDepth {
		return ErrCorrupt
	}
	tag, err := r.byte()
	if err != nil {
		return err
	}
	switch {
	case tag == tagNull:
		out.WriteString("null")
	case tag == tagFalse:
		out.WriteString("false")
	case tag == tagTrue:
		out.WriteString("true")
	case tag == tagNumber || tag == tagString:
		n, err := r.uvarint()
		if err != nil {
			return err
		}
		p, err := r.take(n)
		if err != nil {
			return err
		}
		if tag == tagNumber {
			out.Write(p)
		} else {
			writeString(out, string(p))
		}
	case tag == tagTabStr:
		i, err := r.uvarint()
		if err != nil || i >= uint64(len(ValueTable)) {
			return ErrCorrupt
		}
		writeString(out, ValueTable[i])
	case tag == tagInt:
		v, n := binary.Varint(r.b)
		if n <= 0 {
			return ErrCorrupt
		}
		r.b = r.b[n:]
		out.WriteString(strconv.FormatInt(v, 10))
	case tag >= tagSmall && tag < tagSmall+32:
		out.WriteString(strconv.Itoa(int(tag - tagSmall)))
	case tag >= tagShort && tag < tagShort+64:
		p, err := r.take(uint64(tag - tagShort))
		if err != nil {
			return err
		}
		writeString(out, string(p))
	case tag == tagArray || (tag >= tagArrSml && tag < tagArrSml+32):
		n := uint64(tag - tagArrSml)
		if tag == tagArray {
			if n, err = r.uvarint(); err != nil || n > maxEntries {
				return ErrCorrupt
			}
		}
		out.WriteByte('[')
		for i := uint64(0); i < n; i++ {
			if i > 0 {
				out.WriteByte(',')
			}
			if err := decodeValue(r, out, depth+1); err != nil {
				return err
			}
		}
		out.WriteByte(']')
	case tag == tagObject || (tag >= tagObjSml && tag < tagObjSml+32):
		n := uint64(tag - tagObjSml)
		if tag == tagObject {
			if n, err = r.uvarint(); err != nil || n > maxEntries {
				return ErrCorrupt
			}
		}
		out.WriteByte('{')
		for i := uint64(0); i < n; i++ {
			if i > 0 {
				out.WriteByte(',')
			}
			k, err := r.uvarint()
			if err != nil {
				return err
			}
			var key string
			if k < uint64(len(KeyTable)) {
				key = KeyTable[k]
			} else {
				p, err := r.take(k - uint64(len(KeyTable)))
				if err != nil {
					return err
				}
				key = string(p)
			}
			writeString(out, key)
			out.WriteByte(':')
			if err := decodeValue(r, out, depth+1); err != nil {
				return err
			}
		}
		out.WriteByte('}')
	default:
		return ErrCorrupt
	}
	return nil
}

// sameDocument reports whether a and b are the same JSON document: the same
// tokens in the same order, with numbers compared by their text.
func sameDocument(a, b []byte) bool {
	da, db := json.NewDecoder(bytes.NewReader(a)), json.NewDecoder(bytes.NewReader(b))
	da.UseNumber()
	db.UseNumber()
	for {
		ta, ea := da.Token()
		tb, eb := db.Token()
		if ea != nil || eb != nil {
			return ea == io.EOF && eb == io.EOF
		}
		if ta != tb {
			return false
		}
	}
}

// hasSurrogateEscape reports whether data has a \uD800..\uDFFF escape.
func hasSurrogateEscape(data []byte) bool {
	for i := 0; i+5 < len(data); i++ {
		if data[i] == '\\' && (data[i+1] == 'u' || data[i+1] == 'U') {
			if c := data[i+2] | 0x20; c == 'd' {
				if h := data[i+3] | 0x20; (h >= '8' && h <= '9') || (h >= 'a' && h <= 'f') {
					return true
				}
			}
		}
	}
	return false
}
