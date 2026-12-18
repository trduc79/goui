//go:build windows

package storageexplorer

import (
	"os"
	"testing"

	"goui/internal/uia"
)

func rect(x, y, w, h int32) uia.Rect { return uia.Rect{X: x, Y: y, Width: w, Height: h} }

func treeItem(name string, r uia.Rect, selected bool, kids ...uia.Element) []uia.Element {
	class := "node"
	if selected {
		class = "node selected"
	}
	out := []uia.Element{{Type: "treeitem", Name: name, ClassName: class, Rect: r}}
	out = append(out, kids...)
	return out
}

func TestParseNodes(t *testing.T) {
	var elems []uia.Element
	elems = append(elems, uia.Element{Type: "tree", Name: "Resource tree, use the navigation keys to navigate"})
	elems = append(elems, treeItem("Parent", rect(65, 100, 400, 100), false,
		uia.Element{Type: "group", ClassName: "self", AutomationID: "node-Node:1", Rect: rect(65, 100, 400, 20)})...)
	elems = append(elems, treeItem("Child", rect(65, 120, 400, 20), true,
		uia.Element{Type: "group", ClassName: "self", AutomationID: "node-Node:2", Rect: rect(65, 120, 400, 20)},
		uia.Element{Type: "group", Name: "Child", Rect: rect(139, 120, 60, 19)},
		uia.Element{Type: "group", Name: " (ADLS Gen2)", Rect: rect(200, 120, 76, 19)})...)
	elems = append(elems, treeItem("Other", rect(65, 200, 400, 20), false,
		uia.Element{Type: "group", ClassName: "self", AutomationID: "node-Node:3", Rect: rect(65, 200, 400, 20)})...)
	elems = append(elems, uia.Element{Type: "document", Name: "Blob Explorer"})

	nodes := parseNodes(elems)
	if len(nodes) != 3 {
		t.Fatalf("nodes = %+v", nodes)
	}
	if nodes[0].Depth != 0 || nodes[1].Depth != 1 || nodes[2].Depth != 0 {
		t.Fatalf("depths = %d %d %d", nodes[0].Depth, nodes[1].Depth, nodes[2].Depth)
	}
	if !nodes[1].Selected || nodes[1].Detail != "(ADLS Gen2)" || nodes[1].ID != "Node:2" {
		t.Fatalf("child = %+v", nodes[1])
	}
}

func TestParseBlobs(t *testing.T) {
	const rowW = int32(1000)
	dataItem := func(name string, w int32) uia.Element {
		return uia.Element{Type: dataItemType, Name: name, Rect: rect(414, 0, w, 30)}
	}
	elems := []uia.Element{
		{Type: "group", Name: "data grid"},
		dataItem("Name Last Modified Access Tier", rowW),
		dataItem("Name", 700),
		{Type: "button", Name: "Name", ClassName: "cell header"},
		dataItem("Last Modified", 150),
		dataItem("Access Tier", 150),
		dataItem("blob a.csv 2026-01-01 9:00 Hot", rowW),
		dataItem("blob a.csv", 700),
		{Type: "image", Name: "blob"},
		dataItem("2026-01-01 9:00", 150),
		dataItem("Hot", 150),
		dataItem("directory folder 2026-01-02 Cool", rowW),
		dataItem("directory folder", 700),
		dataItem("2026-01-02", 150),
		dataItem("Cool", 150),
		{Type: "document", Name: "Activities"},
	}
	blobs := parseBlobs(elems)
	if len(blobs) != 2 {
		t.Fatalf("blobs = %+v", blobs)
	}
	if blobs[0].Name != "a.csv" || blobs[0].Kind != "blob" || blobs[0].LastModified != "2026-01-01 9:00" || blobs[0].AccessTier != "Hot" {
		t.Fatalf("blob 0 = %+v", blobs[0])
	}
	if blobs[1].Name != "folder" || blobs[1].Kind != "directory" {
		t.Fatalf("blob 1 = %+v", blobs[1])
	}
}

func TestParseBlobPathAndTab(t *testing.T) {
	elems := []uia.Element{
		{Type: "button", Name: "address bar"},
		{Type: "button", Name: "sharepoint-mirror"},
		{Type: "button", Name: "write"},
		{Type: "edit", Name: ""},
		{Type: "tabitem", Name: "Properties", ClassName: "tab active"},
		{Type: "tabitem", Name: "sharepoint-mirror", ClassName: "tab active", AutomationID: "component-17"},
	}
	if p := parseBlobPath(elems); p != "sharepoint-mirror/write" {
		t.Fatalf("path = %q", p)
	}
	if tab := activeTab(elems); tab != "sharepoint-mirror" {
		t.Fatalf("tab = %q", tab)
	}
}

func TestJoinPath(t *testing.T) {
	tests := [][3]string{
		{"", "a", "a"},
		{"c", "a", "c/a"},
		{"c/", "/a", "c/a"},
		{"c", "", "c"},
	}
	for _, tt := range tests {
		if got := joinPath(tt[0], tt[1]); got != tt[2] {
			t.Errorf("joinPath(%q, %q) = %q, want %q", tt[0], tt[1], got, tt[2])
		}
	}
}

func TestWalk(t *testing.T) {
	tree := map[string][]Blob{
		"c": {
			{Name: "a.txt", Kind: "blob", LastModified: "2026-01-01 1:00"},
			{Name: "dir1", Kind: "directory"},
			{Name: "b.txt", Kind: "blob"},
		},
		"c/dir1": {
			{Name: "nested.txt", Kind: "blob", AccessTier: "Hot"},
			{Name: "dir2", Kind: "directory"},
		},
		"c/dir1/dir2": {{Name: "deep.txt", Kind: "blob"}},
	}
	list := func(p string) ([]Blob, error) { return tree[p], nil }

	res := walk("c", -1, 0, list)
	want := []string{"c/a.txt", "c/dir1", "c/dir1/nested.txt", "c/dir1/dir2", "c/dir1/dir2/deep.txt", "c/b.txt"}
	if len(res.Items) != len(want) {
		t.Fatalf("items = %+v", res.Items)
	}
	for i, w := range want {
		if res.Items[i].Path != w {
			t.Errorf("item %d = %q, want %q", i, res.Items[i].Path, w)
		}
	}
	if res.DirectoriesVisited != 3 || res.Truncated {
		t.Fatalf("visited=%d truncated=%v", res.DirectoriesVisited, res.Truncated)
	}
	if res.Items[2].AccessTier != "Hot" || !res.Items[1].Dir {
		t.Errorf("metadata missing: %+v", res.Items[2])
	}

	res = walk("c", 0, 0, list) // no descent
	if len(res.Items) != 3 || res.DirectoriesVisited != 1 {
		t.Fatalf("depth 0: items=%d visited=%d", len(res.Items), res.DirectoriesVisited)
	}

	res = walk("c", -1, 2, list) // truncation
	if len(res.Items) != 2 || !res.Truncated {
		t.Fatalf("limit: items=%d truncated=%v", len(res.Items), res.Truncated)
	}

	res = walk("c", -1, 0, func(p string) ([]Blob, error) { return nil, os.ErrNotExist })
	if len(res.Items) != 0 || res.DirectoriesVisited != 1 {
		t.Fatalf("error handling: %+v", res)
	}
}
