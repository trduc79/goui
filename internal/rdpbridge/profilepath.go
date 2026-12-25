package rdpbridge

import "regexp"

// The helper's replies can quote paths from the other machine's user profile,
// which carry a person's name (AGENTS.md, "Paths in output"). This side does not
// know that profile, so it is recognised by its shape.

// remoteProfile matches X:\Users\<name>: with backslashes (also doubled, as in
// JSON) or slashes. A name with spaces is taken only when a separator ends it,
// so the words after a bare profile folder stay.
var remoteProfile = regexp.MustCompile(`(?i)\b[a-z]:[\\/]+users[\\/]+` +
	`([^\\/:*?"<>|\r\n]+[\\/]|[^\\/:*?"<>|\s',;()\[\]…]+)`)

// sharedProfile is a folder under Users that names nobody.
var sharedProfile = regexp.MustCompile(`(?i)[\\/](public|default|all users)([\\/]|$)`)

// maskProfiles replaces another machine's profile folders in data with ~.
func maskProfiles(data []byte) []byte {
	return remoteProfile.ReplaceAllFunc(data, func(m []byte) []byte {
		if sharedProfile.Match(m) {
			return m
		}
		if last := m[len(m)-1]; last == '\\' || last == '/' {
			// Keep the separator, all of it when it is an escaped one.
			i := len(m) - 1
			for i > 0 && m[i-1] == last {
				i--
			}
			return append([]byte("~"), m[i:]...)
		}
		return []byte("~")
	})
}

// maskResult hides profile folders in what is shown as it is: an error text and
// a plugin's output. The output of a shell command is data the caller may have
// to use again as a path, so it is left alone.
func maskResult(op uint8, r Result) Result {
	if !r.OK || op == ExecPlugin {
		r.Data = maskProfiles(r.Data)
	}
	return r
}
