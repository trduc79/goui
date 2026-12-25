package rdpbridge

import (
	"bytes"
	"compress/flate"
	"encoding/binary"
	"errors"
	"io"
	"time"

	"goui/internal/jsonb"
)

// GBP (the message layer) is encoded compactly, not as JSON, because the
// carriers are bandwidth-starved. Three things keep a message tiny:
//
//  1. No redundancy with the Link. The Link frame already carries the sequence
//     number, the ack and a CRC, and the session id is fixed once at hello and
//     bound into the AEAD key, so none of them are repeated per message.
//  2. Opcodes, not field names. A message is a one-byte opcode followed by
//     varint- and length-prefixed fields - no JSON keys, no quotes.
//  3. Preset-dictionary DEFLATE. Pack runs the compact bytes through flate with
//     a shared dictionary primed with the tokens these messages actually use,
//     so even a ~20-byte message can shrink; a one-bit flag means we never pay
//     when compression would not help.
//
// Pack's output is what the Link sends (and, when a Sealer is set, encrypts).

// Message opcodes.
const (
	OpHello    uint8 = 1
	OpHelloAck uint8 = 2
	OpExec     uint8 = 3
	OpResult   uint8 = 4
	OpPing     uint8 = 5
	OpPong     uint8 = 6
	OpBye      uint8 = 7
	OpInput    uint8 = 8
)

// Exec operation codes (the allowlist of actions the in-session helper runs).
const (
	ExecNop        uint8 = 0
	ExecReadFile   uint8 = 1
	ExecWriteFile  uint8 = 2
	ExecClick      uint8 = 3
	ExecType       uint8 = 4
	ExecKey        uint8 = 5
	ExecQuery      uint8 = 6
	ExecScreenshot uint8 = 7
)

var errTruncated = errors.New("rdpbridge: truncated message")

// Hello is the helper's opening message: who and where it is, which
// carriers/capabilities it can offer, and a random session Token. Caps is a
// bitset the caller defines. Build is the helper's goui build (its commit), so
// the host can tell when the helper runs an older one; it is the last field on
// the wire, and a helper from before it was added sends none.
type Hello struct {
	Host  string
	User  string
	Caps  uint16
	Ver   uint8
	Token string
	Build string
}

// HelloAck is the host's reply. Echoing Token back - over the AEAD-encrypted
// link - proves the host holds the shared key and binds the session id.
type HelloAck struct {
	Nonce uint32
	Token string
}

// Exec is one command for the in-session helper. Arg carries the single string
// argument most ops need (a path, text, or a selector); richer ops can nest
// their own compact encoding inside Arg.
type Exec struct {
	ID  uint32
	Op  uint8
	Arg string
	// Hold is how long the helper may hold the task while a person uses the
	// session: whole seconds plus one, 0 when the host does not say. It is
	// only sent to a helper with HelloCapHold.
	Hold uint32

	received time.Time // set by the helper: Hold counts from here
}

// execHold is set on the Exec op byte when Hold follows it.
const execHold = 0x40

// resultJSONB marks a Result whose Data is in the jsonb form (bit 1 of the ok byte).
const resultJSONB = 2

// Result is the helper's reply to an Exec, correlated by ID.
type Result struct {
	ID   uint32
	OK   bool
	Data []byte
}

// Input is extra stdin data for a running Exec, correlated by the same ID.
// EOF closes the command's stdin.
type Input struct {
	ID   uint32
	Data string
	EOF  bool
}

// Encode returns the compact wire form of an Input message.
func (m Input) Encode() []byte {
	b := []byte{OpInput}
	b = binary.AppendUvarint(b, uint64(m.ID))
	var flags byte
	if m.EOF {
		flags = 1
	}
	b = append(b, flags)
	return appendStr(b, m.Data)
}

// DecodeInput parses an Input produced by Input.Encode.
func DecodeInput(msg []byte) (Input, error) {
	r := reader{b: msg}
	if op, _ := r.byte(); op != OpInput {
		return Input{}, errors.New("rdpbridge: not an input")
	}
	var in Input
	id := r.uvarint()
	if id > uint64(^uint32(0)) {
		return Input{}, errors.New("rdpbridge: input id out of range")
	}
	in.ID = uint32(id)
	flags, _ := r.byte()
	if flags&^byte(1) != 0 {
		return Input{}, errors.New("rdpbridge: unknown input flags")
	}
	in.EOF = flags&1 != 0
	in.Data = r.str()
	if in.EOF && in.Data != "" {
		return Input{}, errors.New("rdpbridge: input EOF carries data")
	}
	return in, r.err
}

// Encode returns the compact (uncompressed) wire form of a Hello.
func (m Hello) Encode() []byte {
	b := []byte{OpHello, m.Ver}
	b = binary.LittleEndian.AppendUint16(b, m.Caps)
	b = appendStr(b, m.Host)
	b = appendStr(b, m.User)
	b = appendStr(b, m.Token)
	if m.Build != "" {
		// Last, and only when set: an older host ignores the bytes after the
		// token, and an older helper's hello still decodes.
		b = appendStr(b, m.Build)
	}
	return b
}

// Encode returns the compact wire form of a HelloAck.
func (m HelloAck) Encode() []byte {
	b := []byte{OpHelloAck}
	b = binary.AppendUvarint(b, uint64(m.Nonce))
	b = appendStr(b, m.Token)
	return b
}

// Encode returns the compact (uncompressed) wire form of an Exec.
func (m Exec) Encode() []byte {
	b := []byte{OpExec}
	b = binary.AppendUvarint(b, uint64(m.ID))
	var flag byte
	var hold []byte
	if m.Hold > 0 {
		flag, hold = execHold, binary.AppendUvarint(nil, uint64(m.Hold))
	}
	if c, ok := compactArg(m.Op, m.Arg); ok {
		// Known command: arguments as short codes, taking the rest of the message.
		b = append(append(b, m.Op|execCompact|flag), hold...)
		return append(b, c...)
	}
	b = append(append(b, m.Op|flag), hold...)
	b = appendStr(b, m.Arg)
	return b
}

// Encode returns the compact (uncompressed) wire form of a Result.
func (m Result) Encode() []byte {
	b := []byte{OpResult}
	b = binary.AppendUvarint(b, uint64(m.ID))
	var ok byte
	if m.OK {
		ok = 1
	}
	// A JSON result travels in the compact binary form (jsonb) when that is smaller
	// and decodes to exactly the same document; it takes the rest of the message.
	if enc, err := jsonb.Encode(m.Data); err == nil && len(enc) < len(m.Data) {
		b = append(b, ok|resultJSONB)
		return append(b, enc...)
	}
	b = append(b, ok)
	b = appendBytes(b, m.Data)
	return b
}

// OpcodeOf returns the opcode of a compact message, for dispatch.
func OpcodeOf(msg []byte) (uint8, bool) {
	if len(msg) == 0 {
		return 0, false
	}
	return msg[0], true
}

// DecodeHello parses a Hello produced by Hello.Encode.
func DecodeHello(msg []byte) (Hello, error) {
	r := reader{b: msg}
	if op, _ := r.byte(); op != OpHello {
		return Hello{}, errors.New("rdpbridge: not a hello")
	}
	var h Hello
	h.Ver, _ = r.byte()
	h.Caps = r.uint16()
	h.Host = r.str()
	h.User = r.str()
	h.Token = r.str()
	if r.err == nil && len(r.b) > 0 {
		h.Build = r.str()
	}
	return h, r.err
}

// DecodeHelloAck parses a HelloAck produced by HelloAck.Encode.
func DecodeHelloAck(msg []byte) (HelloAck, error) {
	r := reader{b: msg}
	if op, _ := r.byte(); op != OpHelloAck {
		return HelloAck{}, errors.New("rdpbridge: not a hello_ack")
	}
	var a HelloAck
	a.Nonce = uint32(r.uvarint())
	a.Token = r.str()
	return a, r.err
}

// DecodeExec parses an Exec produced by Exec.Encode.
func DecodeExec(msg []byte) (Exec, error) {
	r := reader{b: msg}
	if op, _ := r.byte(); op != OpExec {
		return Exec{}, errors.New("rdpbridge: not an exec")
	}
	var e Exec
	e.ID = uint32(r.uvarint())
	e.Op, _ = r.byte()
	if e.Op&execHold != 0 {
		e.Op &^= execHold
		e.Hold = uint32(r.uvarint())
	}
	if e.Op&execCompact != 0 {
		e.Op &^= execCompact
		if r.err != nil {
			return e, r.err
		}
		arg, err := expandArg(e.Op, r.b)
		if err != nil {
			return Exec{}, err
		}
		e.Arg = arg
		return e, nil
	}
	e.Arg = r.str()
	return e, r.err
}

// DecodeResult parses a Result produced by Result.Encode.
func DecodeResult(msg []byte) (Result, error) {
	r := reader{b: msg}
	if op, _ := r.byte(); op != OpResult {
		return Result{}, errors.New("rdpbridge: not a result")
	}
	var res Result
	res.ID = uint32(r.uvarint())
	ok, _ := r.byte()
	res.OK = ok&1 == 1
	if ok&resultJSONB != 0 {
		if r.err != nil {
			return res, r.err
		}
		data, err := jsonb.Decode(r.b)
		if err != nil {
			return Result{}, err
		}
		res.Data = data
		return res, nil
	}
	res.Data = r.bytes()
	return res, r.err
}

// flateDict primes the DEFLATE window with the tokens these messages carry, so
// short messages still compress. It must stay identical on both ends; append to
// it, never reorder (a mismatch only hurts ratio, it does not corrupt data).
var flateDict = []byte("" +
	"read_filewrite_fileclickscreenshotqueryresulthelloconsentexec" +
	"C:\\Users\\C:\\Windows\\C:\\ProgramData\\C:\\temp\\.log.json.txt.png" +
	"okerrorpathtextselectorbuttonwindowdeviceWorkspace")

// Pack flags: 0 raw, then one per deflate dictionary (see dicts.go). Pack tries
// every dictionary and keeps the smallest result, so a message about SQL is
// primed with SQL words and one about az with az words. Both ends run the same
// build: a peer from before the extra dictionaries answers "bad pack flag" to
// flags above 1.
const (
	packRaw  = 0
	packBase = 1 // flateDict
	packPS   = 2 // dictPS
	packSQL  = 3 // dictSQL
	packAz   = 4 // dictAz
)

var packDicts = map[byte][]byte{packBase: flateDict, packPS: dictPS, packSQL: dictSQL, packAz: dictAz}

// Pack compresses a compact message when that helps and prefixes a one-byte
// flag. The result is the Link payload.
func Pack(msg []byte) []byte {
	best, bestFlag := msg, byte(packRaw)
	for _, flag := range []byte{packBase, packPS, packSQL, packAz} {
		if c, ok := deflateWith(msg, packDicts[flag]); ok && len(c) < len(best) {
			best, bestFlag = c, flag
		}
	}
	return append([]byte{bestFlag}, best...)
}

// Unpack reverses Pack.
func Unpack(b []byte) ([]byte, error) {
	if len(b) == 0 {
		return nil, errTruncated
	}
	if b[0] == packRaw {
		return append([]byte(nil), b[1:]...), nil
	}
	dict, ok := packDicts[b[0]]
	if !ok {
		return nil, errors.New("rdpbridge: bad pack flag")
	}
	return inflateWith(b[1:], dict)
}

func deflate(msg []byte) ([]byte, bool) { return deflateWith(msg, flateDict) }

func deflateWith(msg, dict []byte) ([]byte, bool) {
	var buf bytes.Buffer
	w, err := flate.NewWriterDict(&buf, flate.BestCompression, dict)
	if err != nil {
		return nil, false
	}
	if _, err := w.Write(msg); err != nil {
		return nil, false
	}
	if err := w.Close(); err != nil {
		return nil, false
	}
	if buf.Len() >= len(msg) {
		return nil, false // compression did not help; send raw
	}
	return buf.Bytes(), true
}

func inflate(b []byte) ([]byte, error) { return inflateWith(b, flateDict) }

func inflateWith(b, dict []byte) ([]byte, error) {
	r := flate.NewReaderDict(bytes.NewReader(b), dict)
	defer r.Close()
	return io.ReadAll(r)
}

// --- small encode/decode helpers ---

func appendStr(b []byte, s string) []byte {
	b = binary.AppendUvarint(b, uint64(len(s)))
	return append(b, s...)
}

func appendBytes(b, p []byte) []byte {
	b = binary.AppendUvarint(b, uint64(len(p)))
	return append(b, p...)
}

type reader struct {
	b   []byte
	err error
}

func (r *reader) byte() (byte, bool) {
	if r.err != nil || len(r.b) < 1 {
		r.fail()
		return 0, false
	}
	v := r.b[0]
	r.b = r.b[1:]
	return v, true
}

func (r *reader) uint16() uint16 {
	if r.err != nil || len(r.b) < 2 {
		r.fail()
		return 0
	}
	v := binary.LittleEndian.Uint16(r.b)
	r.b = r.b[2:]
	return v
}

func (r *reader) uvarint() uint64 {
	if r.err != nil {
		return 0
	}
	v, n := binary.Uvarint(r.b)
	if n <= 0 {
		r.fail()
		return 0
	}
	r.b = r.b[n:]
	return v
}

func (r *reader) bytes() []byte {
	n := r.uvarint()
	if r.err != nil || uint64(len(r.b)) < n {
		r.fail()
		return nil
	}
	v := append([]byte(nil), r.b[:n]...)
	r.b = r.b[n:]
	return v
}

func (r *reader) str() string {
	return string(r.bytes())
}

func (r *reader) fail() {
	if r.err == nil {
		r.err = errTruncated
	}
}
