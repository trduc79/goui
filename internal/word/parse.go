package word

import (
	"regexp"
	"strconv"
	"strings"
)

// wordCountRE finds the status bar's word count ("Word Count 12 words").
var wordCountRE = regexp.MustCompile(`(?i)word count\s*[: ]\s*([0-9][0-9,]*)`)

// DocumentName strips Word's window suffix from a title
// ("report.docx - Word" -> "report.docx").
func DocumentName(title string) string {
	t := strings.TrimSpace(title)
	for _, suffix := range []string{" - Word", " - Microsoft Word", " - Word (Read-Only)", " - Word (Protection)"} {
		if strings.HasSuffix(strings.ToLower(t), strings.ToLower(suffix)) {
			return strings.TrimSpace(t[:len(t)-len(suffix)])
		}
	}
	return t
}

// StatusInfo reads the word count and read-only flag from the status bar's
// accessible names.
func StatusInfo(names []string) (words int, readOnly bool) {
	for _, name := range names {
		if m := wordCountRE.FindStringSubmatch(name); m != nil {
			n, _ := strconv.Atoi(strings.ReplaceAll(m[1], ",", ""))
			words = n
		}
		if strings.Contains(strings.ToLower(name), "read-only") || strings.Contains(strings.ToLower(name), "read only") {
			readOnly = true
		}
	}
	return words, readOnly
}

// CountWords counts whitespace-separated words.
func CountWords(text string) int {
	return len(strings.Fields(text))
}

// Paragraphs splits text into non-empty trimmed paragraphs.
func Paragraphs(text string) []string {
	var out []string
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			out = append(out, line)
		}
	}
	return out
}

// Truncate cuts text to max bytes at a rune boundary.
func Truncate(text string, max int) (string, bool) {
	if max <= 0 || len(text) <= max {
		return text, false
	}
	cut := max
	for cut > 0 && !utf8Start(text[cut]) {
		cut--
	}
	return text[:cut], true
}

// utf8Start reports whether b starts a rune (not a continuation byte).
func utf8Start(b byte) bool { return b&0xC0 != 0x80 }
