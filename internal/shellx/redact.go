package shellx

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Redaction masks what must not travel to the host PC by default: payment card
// numbers, e-mail addresses, secrets that leak into error text, and data values
// that messages quote back (a duplicate key, a URL's query string). It is a
// safety net, not a guarantee, and it errs on the side of masking. The full value
// stays in whatever the command produced on the remote; only what goes over the
// link is masked.

var (
	cardRe  = regexp.MustCompile(`\d(?:[ -]?\d){12,18}`)
	emailRe = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}`)
	// URL text: its query string often carries a SAS signature or an API key.
	urlTextRe = regexp.MustCompile(`(?i)\b(?:https?|ftp)://[^\s"'<>]+`)
	// Authorization headers and key=value secrets.
	bearerRe = regexp.MustCompile(`(?i)\b(bearer)\s+[A-Za-z0-9._~+/=-]{8,}`)
	secretRe = regexp.MustCompile(`(?i)\b(accountkey|password|pwd|client_secret|clientsecret|sharedaccesskey|sig|token)\s*=\s*[^;&\s"']+`)
	// A duplicate key message quotes the offending key value.
	dupKeyRe = regexp.MustCompile(`(?i)(duplicate key value is\s*)\([^)]*\)`)
	// Long digit runs (an account number, an id that is not a card).
	longDigitsRe  = regexp.MustCompile(`\d{9,}`)
	trailingPunct = ".,;:)]}'\""
)

// Redact masks card numbers (to ****1234), e-mail addresses (to a***@domain),
// URL query strings, bearer tokens, key=value secrets, duplicate key values and
// long digit runs. The card check runs first: a Luhn-valid number keeps its last
// four digits instead of becoming a run of #.
func Redact(s string) string {
	if len(s) < 6 {
		return s
	}
	s = cardRe.ReplaceAllStringFunc(s, func(m string) string {
		digits := make([]byte, 0, len(m))
		for i := 0; i < len(m); i++ {
			if m[i] >= '0' && m[i] <= '9' {
				digits = append(digits, m[i])
			}
		}
		if len(digits) < 13 || len(digits) > 19 || !luhn(digits) {
			return m
		}
		return "****" + string(digits[len(digits)-4:])
	})
	s = emailRe.ReplaceAllStringFunc(s, func(m string) string {
		at := strings.LastIndexByte(m, '@')
		return m[:1] + "***" + m[at:]
	})
	s = urlTextRe.ReplaceAllStringFunc(s, func(u string) string {
		end := len(u)
		for end > 0 && strings.ContainsRune(trailingPunct, rune(u[end-1])) {
			end--
		}
		u, tail := u[:end], u[end:]
		if i := strings.IndexAny(u, "?#"); i >= 0 {
			u = u[:i]
		}
		return u + tail
	})
	s = bearerRe.ReplaceAllString(s, "$1 ***")
	s = secretRe.ReplaceAllString(s, "$1=***")
	s = dupKeyRe.ReplaceAllString(s, "$1(?)")
	s = longDigitsRe.ReplaceAllString(s, "########")
	return s
}

// maxTraceLine is how long one line of a stack trace may be.
const maxTraceLine = 200

// RedactTrace redacts a multi-line error text (a stack trace) and cuts every line
// to 200 characters: the useful part of a trace line is at its start.
func RedactTrace(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if utf8.RuneCountInString(l) > maxTraceLine {
			l = string([]rune(l)[:maxTraceLine]) + "…"
		}
		lines[i] = l
	}
	return Redact(strings.Join(lines, "\n"))
}

func luhn(d []byte) bool {
	sum, alt := 0, false
	for i := len(d) - 1; i >= 0; i-- {
		n := int(d[i] - '0')
		if alt {
			n *= 2
			if n > 9 {
				n -= 9
			}
		}
		sum += n
		alt = !alt
	}
	return sum%10 == 0
}

// redactCell masks one table cell. A number that is a card number is turned into
// masked text.
func redactCell(v any) any {
	switch x := v.(type) {
	case string:
		return Redact(x)
	case json.Number:
		if len(x) >= 13 {
			if r := Redact(string(x)); r != string(x) {
				return r
			}
		}
	}
	return v
}
