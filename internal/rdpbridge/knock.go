package rdpbridge

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"strings"
)

// A connection starts with a knock. The host picks a random connection ID,
// types it into the billboard as "K <base32>", and derives a key for that
// connection from the link key. The helper, idle or in an older session, reads
// the knock and starts a fresh session with that key. Nothing is reused across
// connections: each one has its own key, so frame numbers can start again.

const (
	knockPrefix = "K "
	connIDLen   = 16
	sessionDom  = "goui-session-v1"
)

// KnockError is returned by a helper transport when a knock line arrives. It
// names the connection the host chose.
type KnockError struct {
	ConnID []byte
}

func (e *KnockError) Error() string { return "rdpbridge: host knock" }

// NewConnID returns a random connection ID.
func NewConnID() ([]byte, error) {
	id := make([]byte, connIDLen)
	if _, err := rand.Read(id); err != nil {
		return nil, err
	}
	return id, nil
}

// EncodeKnock returns the line the host types to start a connection.
func EncodeKnock(connID []byte) string {
	return knockPrefix + b32.EncodeToString(connID)
}

// decodeB32 decodes a Base32 line case-insensitively: background input can
// only send unshifted keys, so the client sees lowercase letters that mean the
// same as the uppercase ones the encoder produces.
func decodeB32(s string) ([]byte, error) {
	return b32.DecodeString(strings.ToUpper(strings.TrimSpace(s)))
}

// parseKnock reports whether line is a knock and returns its error form. A
// base32 frame line never starts with "K ", because base32 has no spaces. The
// prefix and the payload are accepted in any case (background input is
// lowercase).
func parseKnock(line string) (*KnockError, bool) {
	line = strings.TrimSpace(line)
	if len(line) < len(knockPrefix) || !strings.EqualFold(line[:len(knockPrefix)], knockPrefix) {
		return nil, false
	}
	id, err := decodeB32(line[len(knockPrefix):])
	if err != nil || len(id) != connIDLen {
		return nil, false
	}
	return &KnockError{ConnID: id}, true
}

// SessionKey derives the key for one connection from the link key and the
// connection ID.
func SessionKey(key, connID []byte) []byte {
	h := sha256.New()
	h.Write([]byte(sessionDom))
	h.Write(key)
	h.Write(connID)
	return h.Sum(nil)
}

// asKnock returns the knock inside err, if err is one.
func asKnock(err error) (*KnockError, bool) {
	var k *KnockError
	if errors.As(err, &k) {
		return k, true
	}
	return nil, false
}
