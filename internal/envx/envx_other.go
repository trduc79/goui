//go:build !windows

package envx

// lookupPlatform has no persistent environment to read outside Windows: the
// process environment (and .env) is all there is.
func lookupPlatform(name string) (string, Source, bool) {
	return "", SourceMissing, false
}
