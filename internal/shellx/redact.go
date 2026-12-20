package shellx

import (
	"encoding/json"
	"regexp"
	"strings"
)

// Redaction masks what must not travel to the host PC by default: payment card
// numbers and e-mail addresses. It is a safety net, not a guarantee, and it errs
// on the side of masking: any 13-19 digit run that passes the Luhn check is
// masked, even if it is only an id. The full value stays in whatever the command
// itself produced on the remote; only what goes over the link is masked.

var (
	cardRe  = regexp.MustCompile(`\d(?:[ -]?\d){12,18}`)
	emailRe = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}`)
)

// Redact masks card numbers (to ****1234) and e-mail addresses (to a***@domain).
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
	return emailRe.ReplaceAllStringFunc(s, func(m string) string {
		at := strings.LastIndexByte(m, '@')
		return m[:1] + "***" + m[at:]
	})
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
