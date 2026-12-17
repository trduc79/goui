// Package slack reads and drives Slack Desktop through UI Automation.
//
// It never sends messages or changes message contents. All navigation and
// reading uses background UIA patterns (Invoke, SelectionItem, ExpandCollapse,
// Value, ScrollItem) so it works while Slack is behind other windows and does
// not steal focus.
package slack

// Channel is one conversation row from the Slack sidebar.
type Channel struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Kind     string `json:"kind"` // channel, group_dm, dm
	Section  string `json:"section,omitempty"`
	Unread   bool   `json:"unread,omitempty"`
	Selected bool   `json:"selected,omitempty"`
	Draft    bool   `json:"draft,omitempty"`
	Muted    bool   `json:"muted,omitempty"`
	Presence string `json:"presence,omitempty"`
}

// Link is a non-conversation sidebar entry (Threads, Drafts, Saved, ...).
type Link struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Unread   bool   `json:"unread,omitempty"`
	Selected bool   `json:"selected,omitempty"`
}

// Workspace is a workspace tab in Slack's workspace rail.
type Workspace struct {
	Name   string `json:"name"`
	Active bool   `json:"active,omitempty"`
}

// Sidebar describes the visible Slack workspace sidebar.
type Sidebar struct {
	HWND        uint64      `json:"hwnd,omitempty"`
	WindowTitle string      `json:"window_title,omitempty"`
	Workspace   string      `json:"workspace,omitempty"`
	Workspaces  []Workspace `json:"workspaces,omitempty"`
	Channels    []Channel   `json:"channels"`
	Links       []Link      `json:"links,omitempty"`
}

// ChannelRef identifies a channel/conversation.
type ChannelRef struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name,omitempty"`
	Kind string `json:"kind,omitempty"`
}

// ThreadRef identifies an open thread pane.
type ThreadRef struct {
	ChannelID   string `json:"channel_id,omitempty"`
	ChannelName string `json:"channel_name,omitempty"`
	ChannelType string `json:"channel_type,omitempty"`
	RootTS      string `json:"root_ts,omitempty"`
	ReplyCount  int    `json:"reply_count,omitempty"`
}

// View describes what Slack is currently showing.
type View struct {
	HWND           uint64      `json:"hwnd"`
	ForegroundHWND uint64      `json:"-"`
	WindowTitle    string      `json:"window_title"`
	Workspace      string      `json:"workspace,omitempty"`
	Workspaces     []Workspace `json:"workspaces,omitempty"`
	Tab            string      `json:"tab,omitempty"`
	View           string      `json:"view"` // channel, threads, search_results, search, other
	Channel        *ChannelRef `json:"channel,omitempty"`
	ThreadOpen     bool        `json:"thread_open"`
	Thread         *ThreadRef  `json:"thread,omitempty"`
	SearchQuery    string      `json:"search_query,omitempty"`
}

// Reaction is an emoji reaction summary on a message.
type Reaction struct {
	Count int    `json:"count"`
	Emoji string `json:"emoji"`
}

// Message is a structured Slack message or reply.
type Message struct {
	ID         string     `json:"id"`
	ChannelID  string     `json:"channel_id,omitempty"`
	Author     string     `json:"author,omitempty"`
	Time       string     `json:"time,omitempty"`
	Timestamp  string     `json:"timestamp,omitempty"`
	Text       string     `json:"text"`
	ThreadID   string     `json:"thread_id,omitempty"`
	IsRoot     bool       `json:"is_root,omitempty"`
	IsReply    bool       `json:"is_reply,omitempty"`
	ReplyCount int        `json:"reply_count,omitempty"`
	LastReply  string     `json:"last_reply,omitempty"`
	Reactions  []Reaction `json:"reactions,omitempty"`
}

// ChannelMessages is the result of reading the channel message list.
type ChannelMessages struct {
	Channel  ChannelRef `json:"channel"`
	Messages []Message  `json:"messages"`
}

// Thread is the result of reading an open thread pane.
type Thread struct {
	Channel ChannelRef `json:"channel"`
	Thread  ThreadRef  `json:"thread"`
	Root    *Message   `json:"root,omitempty"`
	Replies []Message  `json:"replies"`
}

// ThreadActivity is one unread/active thread reply from the Threads view.
type ThreadActivity struct {
	ChannelID   string  `json:"channel_id"`
	ChannelName string  `json:"channel_name,omitempty"`
	ThreadID    string  `json:"thread_id"`
	Message     Message `json:"message"`
	New         bool    `json:"new,omitempty"`
}

// ThreadsList is the Threads view listing.
type ThreadsList struct {
	ListTitle string           `json:"list_title"`
	Threads   []ThreadActivity `json:"threads"`
}

// ScrollResult is returned after scrolling a message list.
type ScrollResult struct {
	Panel          string      `json:"panel"` // channel or thread
	Direction      string      `json:"direction"`
	StepsRequested int         `json:"steps_requested"`
	StepsDone      int         `json:"steps_done"`
	AtEdge         bool        `json:"at_edge,omitempty"`
	Channel        *ChannelRef `json:"channel,omitempty"`
	Thread         *ThreadRef  `json:"thread,omitempty"`
	Messages       []Message   `json:"messages"`
}

// SearchResultItem is one message hit in Slack's search results.
type SearchResultItem struct {
	Index     int    `json:"index"`
	Author    string `json:"author,omitempty"`
	Time      string `json:"time,omitempty"`
	Context   string `json:"context,omitempty"`
	Channel   string `json:"channel,omitempty"`
	InThread  bool   `json:"in_thread,omitempty"`
	Text      string `json:"text"`
	Truncated bool   `json:"truncated,omitempty"`
}

// SearchResults is the structured result of a Slack search.
type SearchResults struct {
	Query         string             `json:"query"`
	Effective     string             `json:"effective_query,omitempty"`
	ChannelFilter string             `json:"channel_filter,omitempty"`
	ListTitle     string             `json:"list_title,omitempty"`
	Total         int                `json:"total,omitempty"`
	Results       []SearchResultItem `json:"results"`
}
