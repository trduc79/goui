//go:build windows

package excel

import (
	"encoding/json"
	"os"
	"testing"
)

// Live tests are read-only and skipped unless GOUI_EXCEL_LIVE=1 and Excel is
// already open. They never start Excel and never change a workbook.

func liveClient(t *testing.T) *Client {
	t.Helper()
	if os.Getenv("GOUI_EXCEL_LIVE") == "" {
		t.Skip("set GOUI_EXCEL_LIVE=1 to run live read-only Excel tests")
	}
	c, err := New(0)
	if err != nil {
		t.Skipf("Microsoft Excel not running: %v", err)
	}
	t.Cleanup(c.Close)
	return c
}

func logJSON(t *testing.T, label string, v any) {
	t.Helper()
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s: %s", label, b)
}

func TestLiveStatus(t *testing.T) {
	c := liveClient(t)
	st, err := c.Status()
	if err != nil {
		t.Fatal(err)
	}
	logJSON(t, "status", st)
	if st.Workbook == "" {
		t.Error("no workbook name")
	}
}

func TestLiveSheets(t *testing.T) {
	c := liveClient(t)
	sheets, err := c.Sheets()
	if err != nil {
		t.Fatal(err)
	}
	logJSON(t, "sheets", sheets)
	if len(sheets) == 0 {
		t.Error("no sheet tabs parsed")
	}
}

func TestLiveRead(t *testing.T) {
	c := liveClient(t)
	res, err := c.Read("", "", 20)
	if err != nil {
		t.Fatal(err)
	}
	logJSON(t, "read", map[string]any{"sheet": res.Sheet, "range": res.Range, "rows": res.Rows, "cols": res.Cols, "cells": len(res.Cells)})
	if len(res.Cells) == 0 {
		t.Error("no cells parsed from the visible grid")
	}
}

func TestLiveSelectCurrent(t *testing.T) {
	c := liveClient(t)
	st, err := c.Status()
	if err != nil {
		t.Fatal(err)
	}
	if st.Selection == "" {
		t.Skip("no selected cell detected")
	}
	res, err := c.Select(st.Selection)
	if err != nil {
		t.Fatal(err)
	}
	if res.Selected != st.Selection {
		t.Errorf("selected %q, want %q", res.Selected, st.Selection)
	}
}
