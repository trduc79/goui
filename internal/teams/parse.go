//go:build windows

package teams

import (
	"regexp"
	"strconv"
	"strings"

	"goui/internal/uia"
)

var (
	reShortTime = regexp.MustCompile(`^\d{1,2}-\d{1,2} \d{1,2}:\d{2}$`)
	reReaction  = regexp.MustCompile(`^(\d+)\s+(.+?)\s+reactions?\b`)
)

// sectionNames are the left-rail tree rows that group other rows.
var sectionNames = map[string]bool{
	"Copilot":            true,
	"Quick views":        true,
	"Favorites":          true,
	"Chats":              true,
	"Teams and channels": true,
	"Communities":        true,
}

type sidebarEntry struct {
	Index int
	Chat  Chat
}

func trimSuffixToken(s, token string) (string, bool) {
	if strings.HasSuffix(s, token) {
		return strings.TrimSpace(strings.TrimSuffix(s, token)), true
	}
	return s, false
}

// cleanRow strips Teams' status decorations from a row label and reports what
// was found. Decorations appear in a fixed but not fully predictable order, so
// this loops until nothing changes.
func cleanRow(s string) (name, presence string, unread, pinned bool) {
	s = strings.TrimSpace(s)
	for {
		changed := false
		var ok bool
		switch {
		case strings.HasSuffix(s, " Has context menu"):
			s, ok = trimSuffixToken(s, " Has context menu")
		case strings.HasSuffix(s, " Has pinned messages"):
			s, ok = trimSuffixToken(s, " Has pinned messages")
			pinned = pinned || ok
		case strings.HasSuffix(s, " Unread"):
			s, ok = trimSuffixToken(s, " Unread")
			unread = unread || ok
		}
		if ok {
			changed = true
		}
		for _, p := range []string{"Out of office", "Do not disturb", "Be right back", "In a meeting", "Available", "Away", "Busy", "Offline"} {
			if n, ok := trimSuffixToken(s, " "+p); ok {
				s = n
				if presence == "" {
					presence = p
				}
				changed = true
				break
			}
		}
		if !changed {
			return s, presence, unread, pinned
		}
	}
}

func addUnique(list []string, s string) []string {
	for _, v := range list {
		if v == s {
			return list
		}
	}
	return append(list, s)
}

// parseRailRow classifies one left-rail treeitem label.
func parseRailRow(name string) (Chat, bool) {
	kind := ""
	rest := ""
	switch {
	case strings.HasPrefix(name, "Group chat "):
		kind, rest = "group", strings.TrimPrefix(name, "Group chat ")
	case strings.HasPrefix(name, "Meeting chat "):
		kind, rest = "meeting", strings.TrimPrefix(name, "Meeting chat ")
	case strings.HasPrefix(name, "Chat "):
		kind, rest = "chat", strings.TrimPrefix(name, "Chat ")
	case strings.HasPrefix(name, "Community "):
		kind, rest = "community", strings.TrimPrefix(name, "Community ")
	case strings.HasPrefix(name, "Teams and channels "):
		kind, rest = "team", strings.TrimPrefix(name, "Teams and channels ")
	case strings.HasPrefix(name, "Team "):
		kind, rest = "team", strings.TrimPrefix(name, "Team ")
	default:
		return Chat{}, false
	}
	if strings.HasPrefix(rest, "See all") || strings.HasPrefix(rest, "Join ") || rest == "" {
		return Chat{}, false
	}

	if kind == "team" {
		teamPart := rest
		channelPart := ""
		if idx := strings.Index(rest, " Channel "); idx >= 0 {
			teamPart = rest[:idx]
			channelPart = strings.TrimSpace(rest[idx+len(" Channel "):])
		}
		teamPart = strings.TrimSpace(teamPart)
		unread := strings.Contains(rest, "Unread")
		for {
			if n, ok := trimSuffixToken(teamPart, " Private"); ok {
				teamPart = n
				continue
			}
			if n, ok := trimSuffixToken(teamPart, " Public"); ok {
				teamPart = n
				continue
			}
			if n, ok := trimSuffixToken(teamPart, " Unread"); ok {
				teamPart = n
				continue
			}
			if n, ok := trimPrefixToken(teamPart, "Unread "); ok {
				teamPart = n
				continue
			}
			if n, ok := trimPrefixToken(teamPart, "Team "); ok {
				teamPart = n
				continue
			}
			if n, ok := trimPrefixToken(teamPart, "Private "); ok {
				teamPart = n
				continue
			}
			if n, ok := trimPrefixToken(teamPart, "Public "); ok {
				teamPart = n
				continue
			}
			break
		}
		teamName, presence, u2, pinned := cleanRow(teamPart)
		channelName, _, u3, _ := cleanRow(channelPart)
		unread = unread || u2 || u3
		if channelName != "" {
			return Chat{Name: channelName, Kind: "channel", Team: teamName, Channel: channelName,
				Unread: unread, Pinned: pinned, Presence: presence}, true
		}
		if teamName != "" {
			return Chat{Name: teamName, Kind: "team", Team: teamName,
				Unread: unread, Pinned: pinned, Presence: presence}, true
		}
		return Chat{}, false
	}

	name2, presence, unread, pinned := cleanRow(rest)
	if name2 == "" {
		return Chat{}, false
	}
	return Chat{Name: name2, Kind: kind, Unread: unread, Pinned: pinned, Presence: presence}, true
}

func trimPrefixToken(s, token string) (string, bool) {
	if strings.HasPrefix(s, token) {
		return strings.TrimSpace(strings.TrimPrefix(s, token)), true
	}
	return s, false
}

// scanSidebar parses the left rail. selectedName marks the row of the
// conversation currently open in the main pane.
func scanSidebar(snap uia.Snapshot, selectedName string) (Sidebar, []sidebarEntry) {
	sb := Sidebar{HWND: uint64(snap.HWND), Chats: []Chat{}}
	if len(snap.Elements) > 0 {
		sb.WindowTitle = snap.Elements[0].Name
	}
	ti := -1
	for i, e := range snap.Elements {
		if e.Type == "tree" && e.Name == "Teams" {
			ti = i
			break
		}
	}
	if ti < 0 {
		return sb, nil
	}
	var entries []sidebarEntry
	section := ""
	for i := ti + 1; i < len(snap.Elements); i++ {
		e := snap.Elements[i]
		if e.Type == "tree" {
			break
		}
		if e.Type == "toolbar" && e.Name == "Jump to" {
			break
		}
		if e.Type != "treeitem" {
			continue
		}
		name := strings.TrimSpace(e.Name)
		if name == "" {
			continue
		}
		if sectionNames[name] {
			section = name
			sb.Sections = addUnique(sb.Sections, name)
			continue
		}
		ch, ok := parseRailRow(name)
		if !ok {
			continue
		}
		ch.Section = section
		ch.ID = e.AutomationID
		if selectedName != "" && strings.EqualFold(ch.Name, selectedName) {
			ch.Selected = true
		}
		sb.Chats = append(sb.Chats, ch)
		entries = append(entries, sidebarEntry{Index: i, Chat: ch})
	}
	return sb, entries
}

// parseHeader finds the conversation header group and its accessible name.
func parseHeader(elems []uia.Element) *ChatRef {
	for i, e := range elems {
		if e.Type != "group" {
			continue
		}
		kind := ""
		switch {
		case strings.HasPrefix(e.AutomationID, "chat-header-"):
			kind = "chat"
		case strings.HasPrefix(e.AutomationID, "channel-header-"):
			kind = "channel"
		default:
			continue
		}
		ref := &ChatRef{Kind: kind}
		if idx := strings.Index(e.AutomationID, "-header-"); idx >= 0 {
			ref.ThreadID = e.AutomationID[idx+len("-header-"):]
		}
		for j := i + 1; j < len(elems) && j < i+12; j++ {
			ce := elems[j]
			if ce.Type == "group" && strings.Contains(ce.AutomationID, "-header-") {
				break
			}
			if ce.Type == "text" && strings.TrimSpace(ce.Name) != "" {
				ref.Name = strings.TrimSpace(ce.Name)
				break
			}
		}
		return ref
	}
	for _, e := range elems {
		if (e.Type == "text" && strings.EqualFold(strings.TrimSpace(e.Name), "Your teams and channels")) ||
			(e.Type == "toolbar" && strings.EqualFold(strings.TrimSpace(e.Name), "Channel list toolbar")) {
			return nil
		}
	}
	for _, e := range elems {
		if e.Type != "window" {
			continue
		}
		parts := strings.Split(e.Name, " | ")
		if len(parts) == 4 && strings.EqualFold(strings.TrimSpace(parts[0]), "Chat") &&
			strings.EqualFold(strings.TrimSpace(parts[3]), "Microsoft Teams") {
			return &ChatRef{
				Name: strings.TrimSpace(parts[2]),
				Kind: "channel",
				Team: strings.TrimSpace(parts[1]),
			}
		}
		break
	}
	return nil
}

func hasMessageList(elems []uia.Element) bool {
	for _, e := range elems {
		if e.Type == "group" && e.Name == "Message List" {
			return true
		}
	}
	return false
}

func hasCompose(elems []uia.Element) bool {
	for _, e := range elems {
		if e.Type == "edit" && strings.HasPrefix(e.AutomationID, "new-message-") {
			return true
		}
	}
	return false
}

// parseView describes the current Teams view from a snapshot and sidebar.
func parseView(snap uia.Snapshot, sidebar *Sidebar) View {
	v := View{HWND: uint64(snap.HWND), View: "other"}
	elems := snap.Elements
	if len(elems) > 0 {
		v.WindowTitle = elems[0].Name
	}
	if parts := strings.SplitN(v.WindowTitle, " | ", 2); len(parts) == 2 {
		v.App = strings.ToLower(strings.TrimSpace(parts[0]))
	}
	v.Conversation = parseHeader(elems)
	v.Compose = hasCompose(elems)
	switch {
	case v.Conversation != nil && hasMessageList(elems):
		v.View = "conversation"
	case v.Conversation != nil:
		v.View = "conversation"
	case sidebar != nil && len(sidebar.Chats) > 0:
		v.View = "list"
	}
	return v
}

func splitQuote(text string) (string, *Quote) {
	const begin = "Begin quote, "
	const endMark = ", End quote"
	idx := strings.Index(text, begin)
	if idx < 0 {
		return text, nil
	}
	rest := text[idx+len(begin):]
	e := strings.Index(rest, endMark)
	if e < 0 {
		return text, nil
	}
	inner := rest[:e]
	after := rest[e+len(endMark):]
	cleaned := strings.TrimSpace(strings.TrimSpace(text[:idx]) + " " + strings.TrimSpace(after))
	parts := strings.SplitN(inner, ", ", 3)
	q := &Quote{}
	if len(parts) > 0 {
		q.Author = strings.TrimSpace(parts[0])
	}
	if len(parts) > 1 {
		q.Time = strings.TrimSpace(parts[1])
	}
	if len(parts) > 2 {
		q.Text = strings.TrimSpace(parts[2])
	}
	return cleaned, q
}

func parseReactionButton(name string) (int, string) {
	m := reReaction.FindStringSubmatch(strings.TrimSpace(name))
	if len(m) != 3 {
		return 0, ""
	}
	n, _ := strconv.Atoi(m[1])
	emoji := m[2]
	if idx := strings.Index(emoji, " with "); idx >= 0 {
		emoji = emoji[:idx]
	}
	return n, strings.TrimSpace(emoji)
}

// authorBefore finds the author element preceding a message timestamp.
func authorBefore(elems []uia.Element, tsIdx, bodyIdx int) string {
	for j := tsIdx - 1; j >= 0 && j >= tsIdx-12 && j < bodyIdx; j-- {
		e := elems[j]
		if e.Type == "group" && strings.HasPrefix(e.AutomationID, "message-body-") {
			break
		}
		if e.Type != "text" && e.Type != "button" {
			continue
		}
		name := strings.TrimSpace(e.Name)
		if name == "" || reShortTime.MatchString(name) ||
			strings.Contains(e.ClassName, "ChatMessage__timestamp") ||
			strings.HasPrefix(name, "Begin quote") || strings.HasPrefix(name, "Mentioned ") ||
			name == "Translate" || strings.HasPrefix(name, "More ") {
			continue
		}
		if _, emoji := parseReactionButton(name); emoji != "" {
			continue // a reaction pill from the previous message
		}
		return name
	}
	return ""
}

// parseMessages extracts messages from the flat UIA sequence. limit keeps the
// most recent N messages (0 = all). total is the number parsed before limiting.
func parseMessages(elems []uia.Element, limit int) (msgs []Message, total int) {
	msgs = []Message{}
	seen := map[string]bool{}
	prevAuthor := ""
	for i := 0; i < len(elems); i++ {
		e := elems[i]
		if e.Type != "group" || !strings.HasPrefix(e.AutomationID, "message-body-") {
			continue
		}
		id := strings.TrimPrefix(e.AutomationID, "message-body-")
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		end := len(elems)
		for j := i + 1; j < len(elems); j++ {
			if elems[j].Type == "group" && strings.HasPrefix(elems[j].AutomationID, "message-body-") {
				end = j
				break
			}
		}
		m := Message{ID: id}
		tsIdx := -1
		for j := i - 1; j >= 0 && j >= i-80; j-- {
			prev := elems[j]
			if prev.Type == "group" && strings.HasPrefix(prev.AutomationID, "message-body-") {
				break
			}
			if prev.Type == "text" && prev.AutomationID == "timestamp-"+id {
				tsIdx = j
				break
			}
		}
		if tsIdx >= 0 {
			m.Time = strings.TrimSuffix(strings.TrimSpace(elems[tsIdx].Name), ".")
			for j := tsIdx + 1; j < i; j++ {
				if elems[j].Type == "text" && reShortTime.MatchString(strings.TrimSpace(elems[j].Name)) {
					m.Timestamp = strings.TrimSpace(elems[j].Name)
					break
				}
			}
			m.Author = authorBefore(elems, tsIdx, i)
		}
		if m.Author == "" {
			m.Author = prevAuthor
		} else {
			prevAuthor = m.Author
		}
		contentIdx := -1
		for j := i + 1; j < end; j++ {
			if elems[j].Type == "group" && elems[j].AutomationID == "content-"+id {
				contentIdx = j
				break
			}
		}
		if contentIdx >= 0 {
			m.Text, m.Quote = splitQuote(strings.TrimSpace(elems[contentIdx].Name))
		} else if strings.TrimSpace(e.Name) != "" {
			m.Text, m.Quote = splitQuote(strings.TrimSpace(e.Name))
		}
		for j := i + 1; j < end; j++ {
			ce := elems[j]
			if ce.Type != "button" {
				continue
			}
			cn := strings.TrimSpace(ce.Name)
			if strings.HasPrefix(cn, "Mentioned ") {
				m.Mentions = append(m.Mentions, strings.TrimPrefix(cn, "Mentioned "))
				continue
			}
			if n, emoji := parseReactionButton(cn); n > 0 && emoji != "" {
				m.Reactions = append(m.Reactions, Reaction{Count: n, Emoji: emoji})
			}
		}
		msgs = append(msgs, m)
	}
	total = len(msgs)
	if limit > 0 && len(msgs) > limit {
		msgs = msgs[len(msgs)-limit:]
	}
	return msgs, total
}

// Exported parsing entry points keep the Teams adapter testable without live
// UI.

// ScanSidebar parses the left rail from a snapshot.
func ScanSidebar(snap uia.Snapshot, selectedName string) (Sidebar, []sidebarEntry) {
	return scanSidebar(snap, selectedName)
}

// ParseView describes the current view from a snapshot and optional sidebar.
func ParseView(snap uia.Snapshot, sidebar *Sidebar) View { return parseView(snap, sidebar) }

// ParseMessages extracts structured messages from a conversation snapshot.
func ParseMessages(elems []uia.Element, limit int) ([]Message, int) {
	return parseMessages(elems, limit)
}

// ParseConversation reads the open conversation pane.
func ParseConversation(elems []uia.Element, limit int) Conversation {
	conv := Conversation{Messages: []Message{}}
	if h := parseHeader(elems); h != nil {
		conv.Chat = *h
	}
	conv.Messages, conv.Total = parseMessages(elems, limit)
	return conv
}
