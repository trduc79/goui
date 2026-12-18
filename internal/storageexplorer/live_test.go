//go:build windows

package storageexplorer

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// Live tests are read-only and skipped unless GOUIASE_LIVE=1.

func liveClient(t *testing.T) *Client {
	t.Helper()
	if os.Getenv("GOUIASE_LIVE") == "" {
		t.Skip("set GOUIASE_LIVE=1 to run live read-only Azure Storage Explorer tests")
	}
	c, err := New(0)
	if err != nil {
		t.Skipf("Azure Storage Explorer not running: %v", err)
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
}

func TestLiveNodes(t *testing.T) {
	c := liveClient(t)
	nodes, err := c.Nodes()
	if err != nil {
		t.Fatal(err)
	}
	if len(nodes) == 0 {
		t.Fatal("no nodes parsed")
	}
	logJSON(t, "node counts", map[string]int{"nodes": len(nodes)})
	for _, n := range nodes {
		if n.Selected || n.Depth > 1 {
			logJSON(t, "node", n)
		}
	}
}

func TestLiveBlobs(t *testing.T) {
	c := liveClient(t)
	blobs, err := c.Blobs("", 5)
	if err != nil {
		t.Fatal(err)
	}
	logJSON(t, "blobs", blobs)
}

func TestLiveSort(t *testing.T) {
	c := liveClient(t)
	all, err := c.Blobs("", 0)
	if err != nil {
		t.Fatal(err)
	}
	initial, ok := blobOrder(all)
	if !ok {
		t.Skip("no parseable timestamps to sort")
	}
	sorted, err := c.SortBlobs(!initial, 3)
	if err != nil {
		t.Fatal(err)
	}
	if desc, ok := blobOrder(sorted); ok && desc != !initial {
		t.Errorf("sort order = %v, want %v", desc, !initial)
	}
	if _, err := c.SortBlobs(initial, 3); err != nil { // restore the user's sort
		t.Fatal(err)
	}
}

func TestLiveSelectCurrent(t *testing.T) {
	c := liveClient(t)
	st, err := c.Status()
	if err != nil {
		t.Fatal(err)
	}
	if st.SelectedNode == nil {
		t.Skip("nothing selected")
	}
	res, err := c.SelectNode(st.SelectedNode.Name)
	if err != nil {
		t.Fatal(err)
	}
	logJSON(t, "selected node", res.Node.Name)
	if len(res.Properties) == 0 {
		t.Fatal("no properties read")
	}
	logJSON(t, "properties", res.Properties)
}

func TestLiveOpenContainerCurrent(t *testing.T) {
	c := liveClient(t)
	st, err := c.Status()
	if err != nil {
		t.Fatal(err)
	}
	if st.SelectedNode == nil {
		t.Skip("nothing selected")
	}
	res, err := c.OpenContainer(st.SelectedNode.Name)
	if err != nil {
		t.Fatal(err)
	}
	logJSON(t, "container", res)
	if res.ActiveTab == "" {
		t.Error("no active tab detected")
	}
}

func TestLiveNavigateCurrent(t *testing.T) {
	c := liveClient(t)
	cur, err := c.CurrentPath()
	if err != nil {
		t.Fatal(err)
	}
	if cur == "" {
		t.Skip("no Blob Explorer path")
	}
	got, err := c.Navigate(cur)
	if err != nil {
		t.Fatal(err)
	}
	logJSON(t, "navigated", got)
	if !strings.EqualFold(strings.Trim(got, "/"), strings.Trim(cur, "/")) {
		t.Errorf("path = %q, want %q", got, cur)
	}
}

func TestLiveTreeCurrent(t *testing.T) {
	c := liveClient(t)
	res, err := c.Tree("", 0, 10) // current directory only
	if err != nil {
		t.Fatal(err)
	}
	logJSON(t, "tree", res)
	if len(res.Items) == 0 {
		t.Error("no items listed")
	}
	if !res.Restored {
		t.Error("path not restored")
	}
}

func TestLiveBreakLeaseProbe(t *testing.T) {
	c := liveClient(t)
	blobs, err := c.Blobs("", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(blobs) == 0 {
		t.Skip("no blobs")
	}
	res, err := c.BreakLease(blobs[0].Name, false)
	if err != nil {
		t.Fatal(err)
	}
	logJSON(t, "lease probe", res)
	if res.Action != "unavailable" && res.Action != "needs_confirmation" {
		t.Errorf("unexpected probe action %q", res.Action)
	}
}
