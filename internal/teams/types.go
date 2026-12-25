// Package teams reads and drives Microsoft Teams through UI Automation.
//
// Navigation defaults to background input. Mutation APIs require explicit
// confirmation and never send merely because a command was invoked.
package teams

// Chat is one row from Teams' left rail: a chat, group chat, meeting chat,
// team, channel or community.
type Chat struct {
	ID       string `json:"id,omitempty"` // UIA automation id of the row
	Name     string `json:"name"`
	Kind     string `json:"kind"` // chat, group, meeting, channel, team, community
	Section  string `json:"section,omitempty"`
	Team     string `json:"team,omitempty"`    // owning team for channels
	Channel  string `json:"channel,omitempty"` // channel name for team rows
	Unread   bool   `json:"unread,omitempty"`
	Pinned   bool   `json:"pinned,omitempty"`
	Presence string `json:"presence,omitempty"`
	Selected bool   `json:"selected,omitempty"`
}

// Sidebar describes the visible Teams left rail.
type Sidebar struct {
	HWND        uint64   `json:"hwnd,omitempty"`
	WindowTitle string   `json:"window_title,omitempty"`
	Sections    []string `json:"sections,omitempty"`
	Chats       []Chat   `json:"chats"`
}

// Team is one card from the Teams and channels directory.
type Team struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Privacy     string `json:"privacy,omitempty"`
	Members     int    `json:"members,omitempty"`
	Channels    int    `json:"channels,omitempty"`
	Owned       bool   `json:"owned,omitempty"`
}

// TeamDirectory is the Teams and channels directory view.
type TeamDirectory struct {
	Filter string `json:"filter"`
	Teams  []Team `json:"teams"`
}

// ChatRef identifies the conversation open in the main pane.
type ChatRef struct {
	Name     string `json:"name,omitempty"`
	Kind     string `json:"kind,omitempty"` // chat, channel, ...
	Team     string `json:"team,omitempty"`
	ThreadID string `json:"thread_id,omitempty"`
}

// View describes what Teams is currently showing.
type View struct {
	HWND           uint64   `json:"hwnd"`
	ForegroundHWND uint64   `json:"-"`
	WindowTitle    string   `json:"window_title"`
	App            string   `json:"app,omitempty"` // chat, teams, calendar, calls, activity...
	View           string   `json:"view"`          // conversation, list, search, other
	Conversation   *ChatRef `json:"conversation,omitempty"`
	Compose        bool     `json:"compose"`
	SearchQuery    string   `json:"search_query,omitempty"`
}

// Reaction is an emoji reaction summary on a message.
type Reaction struct {
	Count int    `json:"count"`
	Emoji string `json:"emoji"`
}

// Quote is the quoted reply embedded in a message.
type Quote struct {
	Author string `json:"author,omitempty"`
	Time   string `json:"time,omitempty"`
	Text   string `json:"text,omitempty"`
}

// Message is a structured message from the conversation pane.
type Message struct {
	ID        string     `json:"id"`
	Author    string     `json:"author,omitempty"`
	Time      string     `json:"time,omitempty"`      // full accessible date/time
	Timestamp string     `json:"timestamp,omitempty"` // short visible time
	Text      string     `json:"text"`
	Quote     *Quote     `json:"quote,omitempty"`
	Mentions  []string   `json:"mentions,omitempty"`
	Reactions []Reaction `json:"reactions,omitempty"`
}

// Conversation is the result of reading the main message pane.
type Conversation struct {
	Chat     ChatRef   `json:"chat"`
	Total    int       `json:"total"`
	Messages []Message `json:"messages"`
}

// TeamConversation identifies a channel read within a team.
type TeamConversation struct {
	Team         Team         `json:"team"`
	Channel      string       `json:"channel"`
	Conversation Conversation `json:"conversation"`
}

// TeamSearchHit is one channel message that matched TeamFind.
type TeamSearchHit struct {
	Team    string  `json:"team"`
	Channel string  `json:"channel"`
	Message Message `json:"message"`
}

// TeamFindResult summarizes a team/channel history search.
type TeamFindResult struct {
	Team     string          `json:"team,omitempty"`
	Channel  string          `json:"channel,omitempty"`
	Text     string          `json:"text"`
	Hits     []TeamSearchHit `json:"hits"`
	Scanned  int             `json:"scanned_channels"`
	Messages int             `json:"messages_examined"`
	Skipped  []string        `json:"skipped,omitempty"`
}

// TeamWriteResult is a preview or completed channel-post result.
type TeamWriteResult struct {
	Action  string `json:"action"`
	Team    string `json:"team"`
	Channel string `json:"channel"`
	Preview string `json:"preview,omitempty"`
	Sent    bool   `json:"sent,omitempty"`
}

// TeamEmailResult is a preview or prepared email draft for a team's email.
type TeamEmailResult struct {
	Action  string `json:"action"`
	Team    string `json:"team"`
	Email   string `json:"email,omitempty"`
	Subject string `json:"subject,omitempty"`
	Body    string `json:"body,omitempty"`
	Preview string `json:"preview,omitempty"`
}

// TeamCreateResult is a preview or completed create-team result.
type TeamCreateResult struct {
	Action      string   `json:"action"`
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Channel     string   `json:"first_channel"`
	Privacy     string   `json:"privacy,omitempty"`
	Created     bool     `json:"created,omitempty"`
	Required    []string `json:"required,omitempty"`
}

// SearchItem is one visible entry on a Teams search results tab: a result row
// or a line of text such as an empty-state notice.
type SearchItem struct {
	Type string `json:"type"` // listitem, text, button, group...
	Name string `json:"name"`
}

// SearchResults is what Teams shows after a search.
type SearchResults struct {
	Query  string       `json:"query"`
	Tab    string       `json:"tab"`            // the results tab that was read
	Tabs   []string     `json:"tabs,omitempty"` // tabs Teams offers (People, Messages, Files, ...)
	Window string       `json:"window,omitempty"`
	Items  []SearchItem `json:"items"`
}
