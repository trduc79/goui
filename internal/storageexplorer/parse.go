//go:build windows

package storageexplorer

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"goui/internal/uia"
)

const dataItemType = "control(50029)"

func resourceTreeIndex(elems []uia.Element) int {
	for i, e := range elems {
		if e.Type == "tree" && strings.HasPrefix(e.Name, "Resource tree") {
			return i
		}
	}
	return -1
}

// parseNodes parses the resource tree. Depth is derived from vertical
// containment: a parent treeitem's cached rect spans its children.
func parseNodes(elems []uia.Element) []Node {
	start := resourceTreeIndex(elems)
	if start < 0 {
		return nil
	}
	type frame struct {
		index  int
		top    int32
		bottom int32
	}
	var out []Node
	var stack []frame
	for i := start + 1; i < len(elems); i++ {
		e := elems[i]
		if e.Type == "document" {
			break
		}
		if e.Type != "treeitem" {
			continue
		}
		n := Node{
			Index:     i,
			Name:      strings.TrimSpace(e.Name),
			Selected:  strings.Contains(e.ClassName, "selected"),
			Offscreen: e.Offscreen,
		}
		for j := i + 1; j < len(elems) && j < i+16; j++ {
			ce := elems[j]
			if ce.Type == "treeitem" {
				break
			}
			if ce.Type == "group" && ce.ClassName == "self" && strings.HasPrefix(ce.AutomationID, "node-") {
				n.ID = strings.TrimPrefix(ce.AutomationID, "node-")
			}
			if ce.Type == "group" && ce.ClassName == "" {
				t := strings.TrimSpace(ce.Name)
				if t != "" && !strings.EqualFold(t, n.Name) {
					n.Detail = t
				}
			}
		}
		top, bottom := e.Rect.Y, e.Rect.Y+e.Rect.Height
		for len(stack) > 0 {
			parent := stack[len(stack)-1]
			if top >= parent.top && bottom <= parent.bottom {
				break
			}
			stack = stack[:len(stack)-1]
		}
		n.Depth = len(stack)
		out = append(out, n)
		stack = append(stack, frame{index: len(out) - 1, top: top, bottom: bottom})
	}
	return out
}

// parseBlobPath reads the Blob Explorer breadcrumb after the address bar.
func parseBlobPath(elems []uia.Element) string {
	start := -1
	for i, e := range elems {
		if e.Type == "button" && e.Name == "address bar" {
			start = i
			break
		}
	}
	if start < 0 {
		return ""
	}
	var parts []string
	for i := start + 1; i < len(elems); i++ {
		e := elems[i]
		if e.Type == "edit" || e.Type == "document" {
			break
		}
		if e.Type == "button" {
			if n := strings.TrimSpace(e.Name); n != "" {
				parts = append(parts, n)
			}
		}
	}
	return strings.Join(parts, "/")
}

// parseBlobs parses the Blob Explorer grid rows. Row header DataItems span the
// full grid width; their cells follow in column order (name, last modified,
// tier). The header row is skipped.
func parseBlobs(elems []uia.Element) []Blob {
	from := 0
	for i, e := range elems {
		// The grid container is exposed as a group or a DataGrid control
		// depending on the app's current render state.
		if e.Name == "data grid" && (e.Type == "group" || strings.HasPrefix(e.Type, "control(")) {
			from = i + 1
			break
		}
	}
	// Row headers are the widest DataItems of the grid.
	maxWidth := int32(0)
	seen := false
	for i := from; i < len(elems); i++ {
		e := elems[i]
		if e.Type == dataItemType {
			seen = true
			if e.Rect.Width > maxWidth {
				maxWidth = e.Rect.Width
			}
			continue
		}
		if seen && e.Type == "document" {
			break
		}
	}
	if maxWidth == 0 {
		return nil
	}
	var out []Blob
	seen = false
	for i := from; i < len(elems); i++ {
		e := elems[i]
		if e.Type == dataItemType {
			seen = true
		}
		if e.Type == "document" && seen {
			break
		}
		if e.Type != dataItemType || e.Rect.Width < maxWidth {
			continue
		}
		end := len(elems)
		for j := i + 1; j < len(elems); j++ {
			if elems[j].Type == "document" || (elems[j].Type == dataItemType && elems[j].Rect.Width >= maxWidth) {
				end = j
				break
			}
		}
		header := false
		for j := i + 1; j < end; j++ {
			if elems[j].Type == "button" && strings.Contains(elems[j].ClassName, "cell header") {
				header = true
				break
			}
		}
		if header {
			i = end - 1
			continue
		}
		name := strings.TrimSpace(e.Name)
		kind := ""
		if sp := strings.IndexByte(name, ' '); sp > 0 {
			kind, name = name[:sp], name[sp+1:]
		}
		b := Blob{
			Kind:      kind,
			Selected:  strings.Contains(e.ClassName, "selected"),
			Offscreen: e.Offscreen,
			rowIndex:  i,
		}
		cell := 0
		for j := i + 1; j < end; j++ {
			ce := elems[j]
			if ce.Type != dataItemType {
				continue
			}
			v := strings.TrimSpace(ce.Name)
			switch cell {
			case 0:
				// The name cell repeats the row icon's accessible name.
				if kind != "" && len(v) > len(kind) && strings.EqualFold(v[:len(kind)], kind) && v[len(kind)] == ' ' {
					v = strings.TrimSpace(v[len(kind)+1:])
				}
				b.Name = v
			case 1:
				b.LastModified = v
			case 2:
				b.AccessTier = v
			}
			cell++
		}
		if b.Name != "" {
			out = append(out, b)
		}
		i = end - 1
	}
	return out
}

// activeTab reports the active content tab (the ones with component-<n> ids).
func activeTab(elems []uia.Element) string {
	for _, e := range elems {
		if e.Type == "tabitem" && strings.HasPrefix(e.AutomationID, "component-") &&
			strings.Contains(e.ClassName, "active") {
			return strings.TrimSpace(e.Name)
		}
	}
	return ""
}

func selectedNode(nodes []Node) *Node {
	for i := range nodes {
		if nodes[i].Selected {
			return &nodes[i]
		}
	}
	return nil
}

func parseStatus(elems []uia.Element) Status {
	st := Status{}
	if len(elems) > 0 {
		st.WindowTitle = elems[0].Name
	}
	nodes := parseNodes(elems)
	st.SelectedNode = selectedNode(nodes)
	st.ActiveTab = activeTab(elems)
	st.BlobPath = parseBlobPath(elems)
	st.BlobCount = len(parseBlobs(elems))
	return st
}

func findNode(nodes []Node, nameOrID string) (Node, error) {
	n := strings.TrimSpace(nameOrID)
	if n == "" {
		return Node{}, errNodeNameRequired
	}
	lower := strings.ToLower(n)
	for _, node := range nodes {
		if (node.ID != "" && strings.EqualFold(node.ID, n)) || strings.EqualFold(node.Name, n) {
			return node, nil
		}
	}
	for _, node := range nodes {
		if strings.Contains(strings.ToLower(node.Name), lower) {
			return node, nil
		}
	}
	return Node{}, errNodeNotFound(n)
}

// contentTabs lists the open content tabs (component-<n>), in tab-strip order.
func contentTabs(elems []uia.Element) []string {
	var out []string
	for _, e := range elems {
		if e.Type == "tabitem" && strings.HasPrefix(e.AutomationID, "component-") {
			out = append(out, strings.TrimSpace(e.Name))
		}
	}
	return out
}

func findBlob(blobs []Blob, name string) (Blob, error) {
	n := strings.TrimSpace(name)
	if n == "" {
		return Blob{}, errors.New("blob name is required")
	}
	for _, b := range blobs {
		if strings.EqualFold(b.Name, n) {
			return b, nil
		}
	}
	lower := strings.ToLower(n)
	for _, b := range blobs {
		if strings.Contains(strings.ToLower(b.Name), lower) {
			return b, nil
		}
	}
	return Blob{}, fmt.Errorf("blob %q not found in the Blob Explorer grid", n)
}

func parseBlobTime(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	for _, layout := range []string{"2006-01-02 15:04", "2006-01-02 3:04"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// blobOrder reports whether the grid rows are sorted descending by Last
// Modified. ok is false when no two rows have parseable timestamps.
func blobOrder(blobs []Blob) (descending, ok bool) {
	var prev time.Time
	first := true
	for _, b := range blobs {
		tm, valid := parseBlobTime(b.LastModified)
		if !valid {
			continue
		}
		if first {
			prev, first = tm, false
			continue
		}
		if tm.Equal(prev) {
			continue
		}
		return prev.After(tm), true
	}
	return false, false
}

func trimBlobs(blobs []Blob, limit int) []Blob {
	if limit > 0 && len(blobs) > limit {
		return blobs[:limit]
	}
	return blobs
}

// findLeaseDialog looks for the app's lease-break confirmation dialog and its
// affirmative button.
func findLeaseDialog(elems []uia.Element) (*Prompt, int) {
	for i, e := range elems {
		if e.Type != "group" && e.Type != "window" {
			continue
		}
		low := strings.ToLower(e.Name + " " + e.ClassName)
		if !strings.Contains(low, "break") && !strings.Contains(low, "lease") && !strings.Contains(low, "dialog") {
			continue
		}
		p := &Prompt{Text: strings.TrimSpace(e.Name)}
		okIndex := -1
		for j := i + 1; j < len(elems) && j < i+50; j++ {
			ce := elems[j]
			if ce.Offscreen {
				continue
			}
			switch ce.Type {
			case "button":
				n := strings.TrimSpace(ce.Name)
				if n == "" || len(n) > 40 {
					continue
				}
				p.Buttons = addUniqueStrings(p.Buttons, n)
				if okIndex < 0 && (strings.EqualFold(n, "OK") || strings.EqualFold(n, "Yes") || strings.EqualFold(n, "Break Lease")) {
					okIndex = j
				}
			case "text":
				t := strings.TrimSpace(ce.Name)
				if t != "" && len(t) < 300 && !strings.Contains(p.Text, t) {
					p.Text += " " + t
				}
			}
		}
		if len(p.Buttons) > 0 {
			return p, okIndex
		}
	}
	return nil, -1
}

func addUniqueStrings(list []string, s string) []string {
	for _, v := range list {
		if v == s {
			return list
		}
	}
	return append(list, s)
}

func joinPath(base, name string) string {
	base = strings.Trim(strings.TrimSpace(base), "/")
	name = strings.Trim(strings.TrimSpace(name), "/")
	switch {
	case base == "":
		return name
	case name == "":
		return base
	}
	return base + "/" + name
}

func isDirKind(kind string) bool {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "directory", "folder", "dir":
		return true
	}
	return false
}

// walk lists start and every directory below it depth-first. maxDepth is the
// maximum number of directory levels to descend (-1 = unlimited); limit caps
// the number of items (0 = unlimited). list returns the rows of one directory.
func walk(start string, maxDepth, limit int, list func(string) ([]Blob, error)) TreeResult {
	res := TreeResult{StartPath: start, Items: []TreeItem{}}
	visited := map[string]bool{}
	var visit func(path string, depth int)
	visit = func(path string, depth int) {
		if visited[path] {
			return
		}
		visited[path] = true
		res.DirectoriesVisited++
		rows, err := list(path)
		if err != nil {
			return
		}
		for _, b := range rows {
			if strings.TrimSpace(b.Name) == "" {
				continue
			}
			item := TreeItem{
				Path:         joinPath(path, b.Name),
				Name:         b.Name,
				Kind:         b.Kind,
				Dir:          isDirKind(b.Kind),
				LastModified: b.LastModified,
				AccessTier:   b.AccessTier,
			}
			res.Items = append(res.Items, item)
			if limit > 0 && len(res.Items) >= limit {
				res.Truncated = true
				return
			}
			if item.Dir && (maxDepth < 0 || depth < maxDepth) {
				visit(item.Path, depth+1)
				if res.Truncated {
					return
				}
			}
		}
	}
	visit(start, 0)
	return res
}
