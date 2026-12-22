package word

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

var (
	// "12 of 14 words" (a selection is active): the document total is last.
	wordCountOfRE = regexp.MustCompile(`(?i)([0-9][0-9,]*)\s+of\s+([0-9][0-9,]*)\s+words?`)
	// "Word Count 12 words", "Words: 12".
	wordCountRE = regexp.MustCompile(`(?i)(?:word count|words?)\s*[: ]\s*([0-9][0-9,]*)`)
	// Any "12 words".
	wordsRE = regexp.MustCompile(`(?i)([0-9][0-9,]*)\s+words?`)
)

var (
	// " - Word" / " - Microsoft Word" at the end of the window title.
	wordTitleSuffixRE = regexp.MustCompile(`(?i)\s+-\s+(microsoft )?word\s*$`)
	// Save-state markers Word puts before the app suffix.
	wordSaveMarkerRE = regexp.MustCompile(`(?i)\s+-\s+(last saved by user|saved)\s*$`)
)

// DocumentName returns the document name from Word's window title and whether
// the title marks it read-only or protected. Word puts state markers before the
// app suffix: "report.docx [Read-Only] - Word", "[Compatibility Mode]",
// "[Protected View]". A bare app name means no document is open.
func DocumentName(title string) (name string, readOnly bool) {
	t := strings.TrimSpace(title)
	t = wordTitleSuffixRE.ReplaceAllString(t, "")
	t = wordSaveMarkerRE.ReplaceAllString(t, "")
	for {
		t = strings.TrimSpace(t)
		var i int
		switch {
		case strings.HasSuffix(t, "]"):
			i = strings.LastIndex(t, "[")
		case strings.HasSuffix(t, ")"):
			i = strings.LastIndex(t, "(")
		default:
			i = -1
		}
		if i < 0 {
			break
		}
		marker := strings.ToLower(t[i:])
		if strings.Contains(marker, "read-only") || strings.Contains(marker, "protected view") || strings.Contains(marker, "restricted") {
			readOnly = true
		}
		t = strings.TrimSpace(t[:i])
	}
	switch strings.ToLower(t) {
	case "", "word", "microsoft word":
		return "", readOnly
	}
	return t, readOnly
}

// StatusInfo reads the word count from the status bar's accessible names and
// reports whether any of them carried a count. A selection ("12 of 14 words")
// reports the document total.
func StatusInfo(names []string) (words int, found bool) {
	for _, name := range names {
		if m := wordCountOfRE.FindStringSubmatch(name); m != nil {
			n, _ := strconv.Atoi(strings.ReplaceAll(m[2], ",", ""))
			return n, true
		}
	}
	for _, name := range names {
		if m := wordCountRE.FindStringSubmatch(name); m != nil {
			n, _ := strconv.Atoi(strings.ReplaceAll(m[1], ",", ""))
			return n, true
		}
	}
	for _, name := range names {
		if m := wordsRE.FindStringSubmatch(name); m != nil {
			n, _ := strconv.Atoi(strings.ReplaceAll(m[1], ",", ""))
			return n, true
		}
	}
	return 0, false
}

// CountWords counts whitespace-separated words.
func CountWords(text string) int {
	return len(strings.Fields(text))
}

// Paragraphs splits text into non-empty trimmed paragraphs. Word's TextPattern
// uses a bare carriage return for a paragraph mark, so \r, \r\n and \n all end
// a paragraph; \v (line break) and \a (cell mark) are treated as newlines too.
func Paragraphs(text string) []string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.NewReplacer("\r", "\n", "\v", "\n", "\a", "\n").Replace(text)
	var out []string
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			out = append(out, line)
		}
	}
	return out
}

// Truncate cuts text to max runes (characters, not bytes).
func Truncate(text string, max int) (string, bool) {
	if max <= 0 {
		return text, false
	}
	count := 0
	for i := range text {
		if count == max {
			return text[:i], true
		}
		count++
	}
	return text, false
}

// RuneCount is the number of characters in text.
func RuneCount(text string) int { return utf8.RuneCountInString(text) }
