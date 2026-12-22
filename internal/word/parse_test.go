package word

import "testing"

func TestDocumentName(t *testing.T) {
	for in, want := range map[string]string{
		"report.docx - Word":             "report.docx",
		"notes.txt - Microsoft Word":     "notes.txt",
		"letter.docx - Word (Read-Only)": "letter.docx",
		"Nothing":                        "Nothing",
		"  spaced.docx - Word  ":         "spaced.docx",
	} {
		if got := DocumentName(in); got != want {
			t.Errorf("DocumentName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestStatusInfo(t *testing.T) {
	words, readOnly := StatusInfo([]string{"Focus", "Word Count 12 words", "Text Predictions: Off"})
	if words != 12 || readOnly {
		t.Errorf("StatusInfo = %d, %v; want 12, false", words, readOnly)
	}
	words, readOnly = StatusInfo([]string{"Word Count: 1,234 words", "Read-Only"})
	if words != 1234 || !readOnly {
		t.Errorf("StatusInfo = %d, %v; want 1234, true", words, readOnly)
	}
	if words, _ := StatusInfo(nil); words != 0 {
		t.Errorf("StatusInfo(nil) = %d", words)
	}
}

func TestCountWordsAndParagraphs(t *testing.T) {
	text := "Hello from the probe.\r\nSecond line.\n\n  Third line.  \n"
	if got := CountWords(text); got != 8 {
		t.Errorf("CountWords = %d, want 8", got)
	}
	paras := Paragraphs(text)
	want := []string{"Hello from the probe.", "Second line.", "Third line."}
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
	// "héllo": h=1, é=2 bytes, l, l, o. Cutting at 2 would split é.
	if got, cut := Truncate("héllo", 2); got != "h" || !cut {
		t.Errorf("Truncate(multibyte) = %q, %v; want %q, true", got, cut, "h")
	}
	if got, cut := Truncate("héllo", 3); got != "hé" || !cut {
		t.Errorf("Truncate(multibyte, 3) = %q, %v; want %q, true", got, cut, "hé")
	}
}
