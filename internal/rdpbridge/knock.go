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

// parseKnock reports whether line is a knock and returns its error form. A
// base32 frame line never starts with "K ", because base32 has no spaces.
func parseKnock(line string) (*KnockError, bool) {
	if !strings.HasPrefix(line, knockPrefix) {
		return nil, false
	}
	id, err := b32.DecodeString(strings.TrimSpace(line[len(knockPrefix):]))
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
