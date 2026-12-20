//go:build windows

package rdpbridge

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"time"
)

// Logf writes one timestamped line to stderr. The helper's console shows these
// lines so a run can be followed on the remote machine: billboard up, host
// connected, each operation and its result.
var Logf = func(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "%s %s\n", time.Now().Format("15:04:05"), fmt.Sprintf(format, args...))
}

// LinkAuth derives a value from the link key that proves its holder knows it, for
// the local hub to check, without revealing the key.
func LinkAuth(key []byte) string {
	sum := sha256.Sum256(append([]byte("goui-hub-v1"), key...))
	return hex.EncodeToString(sum[:])
}

// KeyFingerprint is keyFingerprint for other packages: safe to print.
func KeyFingerprint(key []byte) string { return keyFingerprint(key) }

// keyFingerprint identifies a link key in logs without revealing it: the first
// four bytes of its SHA-256. Both ends must print the same value.
func keyFingerprint(key []byte) string {
	sum := sha256.Sum256(key)
	return hex.EncodeToString(sum[:4])
}
