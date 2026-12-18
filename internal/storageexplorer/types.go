// Package storageexplorer drives Microsoft Azure Storage Explorer through UI
// Automation.
//
// It is read-focused: it lists the resource tree, selects nodes with
// SelectionItem to read their properties, and reads the Blob Explorer grid.
// It never deletes, uploads or edits storage resources.
package storageexplorer

// Node is one row of the resource tree (storage account, container, ...).
type Node struct {
	Index     int    `json:"index"` // position in the tree snapshot
	Name      string `json:"name"`
	ID        string `json:"id,omitempty"` // node-<id> automation id when present
	Detail    string `json:"detail,omitempty"`
	Depth     int    `json:"depth"`
	Selected  bool   `json:"selected,omitempty"`
	Offscreen bool   `json:"offscreen,omitempty"`
}

// Blob is one row of the Blob Explorer data grid.
type Blob struct {
	Name         string `json:"name"`
	Kind         string `json:"kind,omitempty"` // blob, directory, ...
	LastModified string `json:"last_modified,omitempty"`
	AccessTier   string `json:"access_tier,omitempty"`
	Selected     bool   `json:"selected,omitempty"`
	Offscreen    bool   `json:"offscreen,omitempty"`

	rowIndex int
}

// Property is one label/value pair from the Properties panel.
type Property struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Status describes what Azure Storage Explorer is currently showing.
type Status struct {
	HWND         uint64     `json:"hwnd"`
	WindowTitle  string     `json:"window_title"`
	SelectedNode *Node      `json:"selected_node,omitempty"`
	ActiveTab    string     `json:"active_tab,omitempty"`
	BlobPath     string     `json:"blob_path,omitempty"`
	BlobCount    int        `json:"blob_count,omitempty"`
	Properties   []Property `json:"properties,omitempty"`
}

// NodeStatus is the result of selecting a node: the node plus its Properties
// panel entries read before the previous selection was restored.
type NodeStatus struct {
	Node       Node       `json:"node"`
	Properties []Property `json:"properties"`
}

// ContainerResult is returned by OpenContainer: the selected node and the tab
// that serving it (reused when the container was already open).
type ContainerResult struct {
	Node      Node   `json:"node"`
	TabReused bool   `json:"tab_reused"`
	ActiveTab string `json:"active_tab,omitempty"`
	BlobPath  string `json:"blob_path,omitempty"`
	BlobCount int    `json:"blob_count,omitempty"`
}

// Prompt is a dialog that needs the user's answer. goui never answers it.
type Prompt struct {
	Text    string   `json:"text,omitempty"`
	Buttons []string `json:"buttons,omitempty"`
}

// LeaseResult is returned by BreakLease.
type LeaseResult struct {
	Blob        Blob    `json:"blob"`
	Action      string  `json:"action"` // needs_confirmation, unavailable, broken, dialog_pending
	MenuEnabled bool    `json:"menu_enabled"`
	Prompt      *Prompt `json:"prompt,omitempty"`
	Message     string  `json:"message,omitempty"`
}

// TreeItem is one entry found by Tree.
type TreeItem struct {
	Path         string `json:"path"` // container-relative path
	Name         string `json:"name"`
	Kind         string `json:"kind,omitempty"`
	Dir          bool   `json:"dir,omitempty"`
	LastModified string `json:"last_modified,omitempty"`
	AccessTier   string `json:"access_tier,omitempty"`
}

// TreeResult is a recursive listing under a path.
type TreeResult struct {
	StartPath          string     `json:"start_path"`
	EndPath            string     `json:"end_path,omitempty"`
	Items              []TreeItem `json:"items"`
	DirectoriesVisited int        `json:"directories_visited"`
	Truncated          bool       `json:"truncated,omitempty"`
	Restored           bool       `json:"restored"`
}
