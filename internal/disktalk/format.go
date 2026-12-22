// Package disktalk moves large job results from the remote session to the host
// through the folder the RDP client redirects (\\tsclient\X\...). The screen link
// stays the control plane; this is the data plane (docs/plan-disktalk.md).
//
// Everything on the shared folder is a sealed .gdk file: a clear 32-byte header
// (authenticated as additional data) and an AES-256-GCM payload. The key comes from
// the link key, so a file that opens was written by someone who holds it.
package disktalk

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
)

// Kinds of sealed file.
const (
	KindChunk    byte = 1
	KindManifest byte = 2
	KindProbe    byte = 3
	KindAck      byte = 4
	KindUpload   byte = 5 // a file the host sends to the helper (Phase D4)
	KindRequest  byte = 6 // a queued request, or the queue's head (Phase D4)
)

// Flags of a sealed file.
const (
	FlagGzip byte = 1 << 0 // the payload is a gzip member
	FlagLast byte = 1 << 1 // the last data chunk
)

const (
	headerLen = 32
	tagLen    = 16
	// ManifestIndex is the index used for the manifest's name and nonce.
	ManifestIndex = 0xFFFFFFFF
)

var magic = [4]byte{'G', 'D', 'K', '1'}

// Header is the clear part of a sealed file.
type Header struct {
	Kind    byte
	Flags   byte
	XID     [8]byte
	Index   uint32
	Attempt uint16
	Plain   uint32 // length of the payload before sealing
	Sealed  uint32 // length of the ciphertext with its tag
}

func (h Header) bytes() []byte {
	b := make([]byte, headerLen)
	copy(b, magic[:])
	b[4], b[5] = h.Kind, h.Flags
	copy(b[6:14], h.XID[:])
	binary.LittleEndian.PutUint32(b[14:], h.Index)
	binary.LittleEndian.PutUint16(b[18:], h.Attempt)
	binary.LittleEndian.PutUint32(b[20:], h.Plain)
	binary.LittleEndian.PutUint32(b[24:], h.Sealed)
	binary.LittleEndian.PutUint32(b[28:], crc32.ChecksumIEEE(b[:28]))
	return b
}

// ErrShort says the file is not complete yet (the writer may still be going).
var ErrShort = errors.New("disktalk: file is incomplete")

// ErrBad says the file is not a valid sealed file for this key.
var ErrBad = errors.New("disktalk: not a valid file for this key")

// ParseHeader reads the clear header. It returns ErrShort when fewer than 32 bytes
// are there and ErrBad when the magic or the CRC is wrong.
func ParseHeader(b []byte) (Header, error) {
	var h Header
	if len(b) < headerLen {
		return h, ErrShort
	}
	if [4]byte(b[:4]) != magic || crc32.ChecksumIEEE(b[:28]) != binary.LittleEndian.Uint32(b[28:]) {
		return h, ErrBad
	}
	h.Kind, h.Flags = b[4], b[5]
	copy(h.XID[:], b[6:14])
	h.Index = binary.LittleEndian.Uint32(b[14:])
	h.Attempt = binary.LittleEndian.Uint16(b[18:])
	h.Plain = binary.LittleEndian.Uint32(b[20:])
	h.Sealed = binary.LittleEndian.Uint32(b[24:])
	if h.Sealed < tagLen || h.Sealed > 64<<20 {
		return h, ErrBad
	}
	return h, nil
}

// TotalLen is the size of the complete file this header describes.
func (h Header) TotalLen() int { return headerLen + int(h.Sealed) }

// Keys derives every key from the link key.
type Keys struct{ disk [32]byte }

// NewKeys builds the key set for a link key.
func NewKeys(linkKey []byte) Keys {
	m := hmac.New(sha256.New, linkKey)
	m.Write([]byte("goui disk v1"))
	var k Keys
	copy(k.disk[:], m.Sum(nil))
	return k
}

func (k Keys) derive(parts ...[]byte) []byte {
	m := hmac.New(sha256.New, k.disk[:])
	for i, p := range parts {
		if i > 0 {
			m.Write([]byte{0})
		}
		m.Write(p)
	}
	return m.Sum(nil)
}

// Transfer is the key of one transfer.
func (k Keys) Transfer(xid [8]byte) []byte { return k.derive([]byte("x"), xid[:]) }

// Ack is the key of the host's ack file in a namespace.
func (k Keys) Ack(ns string) []byte { return k.derive([]byte("ack"), []byte(ns)) }

// Probe is the key of probe files in a namespace.
func (k Keys) Probe(ns string) []byte { return k.derive([]byte("probe"), []byte(ns)) }

// Upload is the key of one host-to-remote upload.
func (k Keys) Upload(uid [8]byte) []byte { return k.derive([]byte("u"), uid[:]) }

// Queue is the key of the request queue in a namespace.
func (k Keys) Queue(ns string) []byte { return k.derive([]byte("q"), []byte(ns)) }

// Namespace is the folder name of one helper: 8 hex digits of an HMAC over the
// helper's host and user, so no host or user name appears on the share.
func (k Keys) Namespace(hostUser string) string {
	return hex.EncodeToString(k.derive([]byte("ns"), []byte(hostUser))[:4])
}

// nonce is unique per sealed file under one key. Most files are sealed once
// per (kind, index, attempt), but a queue file is rewritten and resealed (the
// head on every enqueue), so those take their nonce from the random file id in
// the header instead - the same key must never seal two files with one nonce.
func nonce(h Header) []byte {
	if h.Kind == KindRequest {
		sum := sha256.Sum256(h.XID[:])
		return sum[:12]
	}
	n := make([]byte, 12)
	n[0], n[1] = h.Kind, dirOf(h.Kind)
	binary.LittleEndian.PutUint32(n[4:], h.Index)
	binary.LittleEndian.PutUint16(n[8:], h.Attempt)
	return n
}

// direction byte: 0 remote to host, 1 host to remote.
func dirOf(kind byte) byte {
	if kind == KindAck || kind == KindUpload || kind == KindRequest {
		return 1
	}
	return 0
}

func gcm(key []byte) (cipher.AEAD, error) {
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(blk)
}

// Seal builds a whole file: header, then the sealed payload.
func Seal(key []byte, h Header, payload []byte) ([]byte, error) {
	g, err := gcm(key)
	if err != nil {
		return nil, err
	}
	h.Plain = uint32(len(payload))
	h.Sealed = uint32(len(payload) + tagLen)
	hb := h.bytes()
	out := append([]byte(nil), hb...)
	return g.Seal(out, nonce(h), payload, hb), nil
}

// Open checks and decrypts a whole file. It returns ErrShort for a file that is
// still being written and ErrBad when the header or the tag does not verify.
func Open(key []byte, file []byte) (Header, []byte, error) {
	h, err := ParseHeader(file)
	if err != nil {
		return h, nil, err
	}
	if len(file) < h.TotalLen() {
		return h, nil, ErrShort
	}
	if len(file) > h.TotalLen() {
		return h, nil, ErrBad
	}
	g, err := gcm(key)
	if err != nil {
		return h, nil, err
	}
	pt, err := g.Open(nil, nonce(h), file[headerLen:], file[:headerLen])
	if err != nil {
		return h, nil, ErrBad
	}
	if uint32(len(pt)) != h.Plain {
		return h, nil, ErrBad
	}
	return h, pt, nil
}

// XIDString is the 16-hex-digit transfer id used in file names.
func XIDString(x [8]byte) string { return hex.EncodeToString(x[:]) }

// ParseXID reads a 16-hex-digit transfer id.
func ParseXID(s string) ([8]byte, error) {
	var x [8]byte
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != 8 {
		return x, fmt.Errorf("bad transfer id %q", s)
	}
	copy(x[:], b)
	return x, nil
}

// ChunkName is the file name of a data chunk.
func ChunkName(x [8]byte, idx uint32, attempt uint16) string {
	return fmt.Sprintf("x%s-%06d-a%d.gdk", XIDString(x), idx, attempt)
}

// ManifestName is the file name of a manifest.
func ManifestName(x [8]byte, attempt uint16) string {
	return fmt.Sprintf("x%s-man-a%d.gdk", XIDString(x), attempt)
}

// ProbeName is the file name of a probe.
func ProbeName(rand8 string) string { return "p" + rand8 + ".gdk" }

// AckName is the host's ack file in in\.
const AckName = "ack.gdk"

// UploadChunk is the payload size of one upload chunk, fixed on both sides.
const UploadChunk = 1 << 20

// UploadMax is the largest upload accepted (a goui.exe is about 12 MB).
const UploadMax = 256 << 20

// UploadName is the file name of one upload chunk in in\.
func UploadName(uid [8]byte, idx uint32) string {
	return fmt.Sprintf("u%s-%06d.gdk", XIDString(uid), idx)
}

// QueueHeadName is the fixed-name file that says how far the queue goes: the
// helper reads it (one small file) instead of listing in\.
const QueueHeadName = "q.gdk"

// RequestName is the file name of one queued request.
func RequestName(seq uint64) string {
	return fmt.Sprintf("r%016x.gdk", seq)
}

// ResponseDir is the folder under out\ where a request's answer is written
// (the collector skips folders, so it never touches them).
const ResponseDir = "res"

// ResponseName is the file name of the answer to request seq.
func ResponseName(seq uint64) string {
	return fmt.Sprintf("r%016x-res.gdk", seq)
}

// ParsedName is what a file name in out\ says before the file is opened.
type ParsedName struct {
	Kind    byte
	XID     [8]byte
	Index   uint32
	Attempt uint16
	Rand    string // probes
}

// ParseName reads an out\ file name; ok is false for anything else.
func ParseName(name string) (p ParsedName, ok bool) {
	var xid string
	var idx, att int
	if n, _ := fmt.Sscanf(name, "x%16s", &xid); n == 1 && len(name) > 18 {
		rest := name[1+16:]
		if _, err := fmt.Sscanf(rest, "-%06d-a%d.gdk", &idx, &att); err == nil && rest == fmt.Sprintf("-%06d-a%d.gdk", idx, att) {
			x, err := ParseXID(xid)
			if err != nil || idx < 0 || att < 0 || att > 65535 {
				return p, false
			}
			return ParsedName{Kind: KindChunk, XID: x, Index: uint32(idx), Attempt: uint16(att)}, true
		}
		if _, err := fmt.Sscanf(rest, "-man-a%d.gdk", &att); err == nil && rest == fmt.Sprintf("-man-a%d.gdk", att) {
			x, err := ParseXID(xid)
			if err != nil || att < 0 || att > 65535 {
				return p, false
			}
			return ParsedName{Kind: KindManifest, XID: x, Index: ManifestIndex, Attempt: uint16(att)}, true
		}
	}
	if len(name) == 13 && name[0] == 'p' && name[9:] == ".gdk" {
		if _, err := hex.DecodeString(name[1:9]); err == nil {
			return ParsedName{Kind: KindProbe, Rand: name[1:9]}, true
		}
	}
	return p, false
}
