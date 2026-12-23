package rdpbridge

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"fmt"
)

// Sealer encrypts and authenticates a frame payload. It is deliberately driven
// by the frame sequence number: the nonce is derived from (direction, seq) so
// nothing extra rides the wire, and the only per-message overhead is the
// authentication tag. Because a retransmitted frame reuses the same seq and the
// same plaintext, the resulting ciphertext is identical, so nonce reuse is safe.
type Sealer interface {
	// Overhead is how many bytes sealing adds (the tag size).
	Overhead() int
	// Seal encrypts plaintext for the given frame seq.
	Seal(seq uint32, plaintext []byte) []byte
	// Open authenticates and decrypts; a non-nil error means the frame was
	// forged, tampered with, or belongs to another key and must be dropped.
	Open(seq uint32, ciphertext []byte) ([]byte, error)
}

// AESGCM is a stdlib-only (zero-dependency) Sealer built on AES-256-GCM. The
// key is pre-shared out of band (deploy-time secret, or a one-time Teams/PAKE
// bootstrap - see docs/WINDOWS_APP_PLAN.md); it is never sent over a screen-visible
// channel. sendDir and recvDir separate the two directions' nonce spaces so the
// two ends can share one key without ever colliding on a (key, nonce) pair.
type AESGCM struct {
	aead             cipher.AEAD
	sendDir, recvDir byte
}

// NewAESGCM builds a Sealer. key must be 16, 24 or 32 bytes (AES-128/192/256).
// tagSize is the authentication tag length in bytes: 16 is standard; 12 is the
// smallest GCM allows and trims 4 bytes per message on a bandwidth-starved
// carrier at a modest drop in forgery resistance (2^-96 -> 2^-64). Pass sendDir
// != recvDir on the two peers (e.g. host 0/1, helper 1/0).
func NewAESGCM(key []byte, sendDir, recvDir byte, tagSize int) (*AESGCM, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("rdpbridge: aes key: %w", err)
	}
	var aead cipher.AEAD
	if tagSize == 0 || tagSize == 16 {
		aead, err = cipher.NewGCM(block)
	} else {
		aead, err = cipher.NewGCMWithTagSize(block, tagSize)
	}
	if err != nil {
		return nil, fmt.Errorf("rdpbridge: gcm: %w", err)
	}
	if sendDir == recvDir {
		return nil, fmt.Errorf("rdpbridge: sendDir and recvDir must differ")
	}
	return &AESGCM{aead: aead, sendDir: sendDir, recvDir: recvDir}, nil
}

func (s *AESGCM) Overhead() int { return s.aead.Overhead() }

func (s *AESGCM) Seal(seq uint32, plaintext []byte) []byte {
	return s.aead.Seal(nil, s.nonce(s.sendDir, seq), plaintext, aad(seq))
}

func (s *AESGCM) Open(seq uint32, ciphertext []byte) ([]byte, error) {
	return s.aead.Open(nil, s.nonce(s.recvDir, seq), ciphertext, aad(seq))
}

// nonce lays the direction byte and the big-endian seq into a zeroed nonce.
func (s *AESGCM) nonce(dir byte, seq uint32) []byte {
	n := make([]byte, s.aead.NonceSize())
	n[0] = dir
	binary.BigEndian.PutUint32(n[len(n)-4:], seq)
	return n
}

// aad binds the sequence number into the authentication tag so a frame cannot
// be replayed under a different seq.
func aad(seq uint32) []byte {
	var a [4]byte
	binary.BigEndian.PutUint32(a[:], seq)
	return a[:]
}
