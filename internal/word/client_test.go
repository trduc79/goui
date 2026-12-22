//go:build windows

package word

import (
	"testing"

	"goui/internal/uia"
)

func TestDocumentIndex(t *testing.T) {
	snap := uia.Snapshot{Elements: []uia.Element{
		{Type: "document", ClassName: "_WwG", Name: "Header", Offscreen: true},
		{Type: "document", ClassName: "_WwG", Name: "other.docx"},
		{Type: "document", ClassName: "_WwG", Name: "report.docx"},
		{Type: "edit", AutomationID: "Body"},
	}}
	if i, err := documentIndex(snap, "report.docx"); err != nil || i != 2 {
		t.Errorf("matching document = %d, %v; want 2", i, err)
	}
	// No name match: the first visible _WwG document, never the offscreen one.
	if i, err := documentIndex(snap, "missing.docx"); err != nil || i != 1 {
		t.Errorf("first visible document = %d, %v; want 1", i, err)
	}
	body := uia.Snapshot{Elements: []uia.Element{{Type: "edit", AutomationID: "Body"}}}
	if i, err := documentIndex(body, ""); err != nil || i != 0 {
		t.Errorf("Body edit fallback = %d, %v; want 0", i, err)
	}
	if _, err := documentIndex(uia.Snapshot{}, ""); err == nil {
		t.Error("empty snapshot should be an error")
	}
}

func TestNodes(t *testing.T) {
	c := &Client{}
	snap := uia.Snapshot{Elements: []uia.Element{
		{Type: "window", Name: "doc.docx - Word", ClassName: "OpusApp"},
		{Type: "document", Name: "doc.docx", ClassName: "_WwG", HelpText: "Document", Offscreen: false},
	}}
	nodes := c.nodes(snap)
	if len(nodes) != 2 || nodes[1].HelpText != "Document" || nodes[0].ClassName != "OpusApp" {
		t.Errorf("nodes = %+v", nodes)
	}
}
