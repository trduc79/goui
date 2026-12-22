package word

import "testing"

func TestDocumentName(t *testing.T) {
	cases := []struct {
		in       string
		name     string
		readOnly bool
	}{
		{"report.docx - Word", "report.docx", false},
		{"notes.txt - Microsoft Word", "notes.txt", false},
		{"report.docx [Read-Only] - Word", "report.docx", true},
		{"report.docx [Compatibility Mode] - Word", "report.docx", false},
		{"old.doc [Protected View] - Word", "old.doc", true},
		{"mixed.docx [Read-Only] [Compatibility Mode] - Word", "mixed.docx", true},
		{"report.docx - Saved - Word", "report.docx", false},
		{"report.docx  -  Last saved by user - Word", "report.docx", false},
		{"Microsoft Word", "", false},
		{"Word", "", false},
		{"  spaced.docx - Word  ", "spaced.docx", false},
	}
	for _, c := range cases {
		name, readOnly := DocumentName(c.in)
		if name != c.name || readOnly != c.readOnly {
			t.Errorf("DocumentName(%q) = %q, %v; want %q, %v", c.in, name, readOnly, c.name, c.readOnly)
		}
	}
}

func TestStatusInfo(t *testing.T) {
	cases := []struct {
		names []string
		words int
		found bool
	}{
		{[]string{"Focus", "Word Count 12 words", "Text Predictions: Off"}, 12, true},
		{[]string{"Word Count: 1,234 words", "Read-Only"}, 1234, true},
		{[]string{"12 of 14 words"}, 14, true}, // a selection: report the total
		{[]string{"Words: 7"}, 7, true},
		{[]string{"9 words"}, 9, true},
		{[]string{"Focus", "Page 1 of 3"}, 0, false},
		{nil, 0, false},
	}
	for _, c := range cases {
		words, found := StatusInfo(c.names)
		if words != c.words || found != c.found {
			t.Errorf("StatusInfo(%q) = %d, %v; want %d, %v", c.names, words, found, c.words, c.found)
		}
	}
}

func TestCountWordsAndParagraphs(t *testing.T) {
	text := "Hello from the probe.\rSecond line.\r\r  Third line.  \r"
	if got := CountWords(text); got != 8 {
		t.Errorf("CountWords = %d, want 8", got)
	}
	// Word's paragraph mark is a bare \r; \r\n, \n, \v and \a also split.
	paras := Paragraphs("a\rb\r\nc\nd\ve\af\n\n")
	want := []string{"a", "b", "c", "d", "e", "f"}
	if len(paras) != len(want) {
		t.Fatalf("Paragraphs = %q", paras)
	}
	for i := range want {
		if paras[i] != want[i] {
			t.Errorf("paragraph %d = %q, want %q", i, paras[i], want[i])
		}
	}
}

func TestTruncate(t *testing.T) {
	if got, cut := Truncate("hello", 10); got != "hello" || cut {
		t.Errorf("Truncate(short) = %q, %v", got, cut)
	}
	if got, cut := Truncate("hello", 0); got != "hello" || cut {
		t.Errorf("Truncate(0) = %q, %v", got, cut)
	}
	// Max counts characters, not bytes: "héllo" is 5 characters.
	if got, cut := Truncate("héllo", 2); got != "hé" || !cut {
		t.Errorf("Truncate(multibyte, 2) = %q, %v; want %q, true", got, cut, "hé")
	}
	if got, cut := Truncate("héllo", 5); got != "héllo" || cut {
		t.Errorf("Truncate(multibyte, 5) = %q, %v", got, cut)
	}
	if got := RuneCount("héllo"); got != 5 {
		t.Errorf("RuneCount = %d, want 5", got)
	}
}
