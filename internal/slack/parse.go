//go:build windows

package slack

import (
	"regexp"
	"strconv"
	"strings"

	"goui/internal/uia"
)

var (
	reReactionName = regexp.MustCompile(`^(\d+)\s+reactions?,?\s+react with\s+(.+?)\s+emoji$`)
	reTrailingNum  = regexp.MustCompile(`\s+\d+$`)
	reMessageTS    = regexp.MustCompile(`^\d+\.\d+$`)
	reResultsCount = regexp.MustCompile(`^(\d+)\s+results?$`)
)

type sidebarEntry struct {
	Index       int
	InvokeIndex int
	IsChannel   bool
	Channel     Channel
	Link        Link
}

func hasClassToken(className, token string) bool {
	for _, f := range strings.Fields(className) {
		if f == token {
			return true
		}
	}
	return false
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func leadingInt(s string) int {
	s = strings.TrimSpace(s)
	n := 0
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		n = n*10 + int(s[i]-'0')
		i++
	}
	if i == 0 {
		return 0
	}
	return n
}

func cleanLinkName(s string) string {
	s = strings.TrimSpace(s)
	return strings.TrimSpace(reTrailingNum.ReplaceAllString(s, ""))
}

func cleanTimestamp(s string) string {
	s = strings.TrimSpace(s)
	if idx := strings.Index(s, ". Open in channel"); idx >= 0 {
		s = s[:idx]
	}
	return strings.TrimSpace(s)
}

func emojiFromImageName(name string) string {
	name = strings.TrimSpace(name)
	lower := strings.ToLower(name)
	if !strings.HasSuffix(lower, " emoji") {
		return ""
	}
	base := strings.TrimSpace(name[:len(name)-len(" emoji")])
	if base == "" {
		return ""
	}
	return ":" + strings.ReplaceAll(base, " ", "_") + ":"
}

func parseReactionButton(name string) (int, string) {
	m := reReactionName.FindStringSubmatch(strings.TrimSpace(name))
	if len(m) != 3 {
		return 0, ""
	}
	n, _ := strconv.Atoi(m[1])
	return n, strings.TrimSpace(m[2])
}

func parseWorkspaces(elems []uia.Element) (string, []Workspace) {
	var list []Workspace
	activeName := ""
	for i := 0; i < len(elems); i++ {
		e := elems[i]
		if e.Type != "tabitem" || !strings.Contains(e.ClassName, "p-team_sidebar__item") {
			continue
		}
		name := ""
		for j := i + 1; j < len(elems) && j <= i+4; j++ {
			if elems[j].Type == "tabitem" {
				break
			}
			if elems[j].Type == "image" && strings.Contains(elems[j].ClassName, "c-team_icon") {
				name = strings.TrimSpace(elems[j].Name)
				break
			}
		}
		if name == "" {
			name = cleanLinkName(e.Name)
		}
		active := strings.Contains(e.ClassName, "p-team_sidebar__item--active")
		list = append(list, Workspace{Name: name, Active: active})
		if active {
			activeName = name
		}
	}
	return activeName, list
}

func treeIndex(elems []uia.Element) int {
	for i, e := range elems {
		if e.Type == "tree" && e.Name == "Channels and direct messages" {
			return i
		}
	}
	return -1
}

func hasSidebar(elems []uia.Element) bool { return treeIndex(elems) >= 0 }

func looksLikeChannelID(aid string) bool {
	if len(aid) < 2 {
		return false
	}
	return aid[0] == 'C' || aid[0] == 'G' || aid[0] == 'D'
}

// scanSidebar parses the Slack sidebar. rawFn returns raw-view descendants for
// a snapshot element index (Slack channel names live in raw-only text nodes).
func scanSidebar(snap uia.Snapshot, rawFn func(int) []uia.Element) (Sidebar, []sidebarEntry) {
	sb := Sidebar{HWND: uint64(snap.HWND), Channels: []Channel{}}
	if len(snap.Elements) > 0 {
		sb.WindowTitle = snap.Elements[0].Name
	}
	sb.Workspace, sb.Workspaces = parseWorkspaces(snap.Elements)
	ti := treeIndex(snap.Elements)
	if ti < 0 {
		return sb, nil
	}
	var entries []sidebarEntry
	section := ""
	for i := ti + 1; i < len(snap.Elements); i++ {
		e := snap.Elements[i]
		if e.Type != "treeitem" {
			// Stop at the sidebar controls / primary view or another tree.
			if e.Type == "tree" || e.Type == "toolbar" || strings.Contains(e.ClassName, "p-view_contents") ||
				strings.Contains(e.ClassName, "p-resizer__input") {
				if len(entries) > 0 || e.Type != "group" {
					break
				}
			}
			continue
		}
		aid := e.AutomationID
		if aid == "" {
			continue
		}
		if strings.HasPrefix(aid, "sectionHeading-") {
			section = strings.TrimSpace(e.Name)
			continue
		}
		// Combine class names from the snapshot children and raw descendants.
		var classes []string
		if e.ClassName != "" {
			classes = append(classes, e.ClassName)
		}
		invokeIdx := -1
		for j := i + 1; j < len(snap.Elements) && j <= i+14; j++ {
			ce := snap.Elements[j]
			if ce.Type == "treeitem" || ce.Type == "tree" {
				break
			}
			if ce.ClassName != "" {
				classes = append(classes, ce.ClassName)
			}
			if invokeIdx < 0 && ce.Type == "group" &&
				(strings.Contains(ce.ClassName, "p-channel_sidebar__channel") || strings.Contains(ce.ClassName, "p-channel_sidebar__link")) {
				invokeIdx = j
			}
		}
		var raw []uia.Element
		if rawFn != nil {
			raw = rawFn(i)
		}
		var texts []string
		presence := ""
		for _, r := range raw {
			if r.ClassName != "" {
				classes = append(classes, r.ClassName)
			}
			if r.Type == "text" {
				t := strings.TrimSpace(r.Name)
				if t != "" && !allDigits(t) {
					texts = append(texts, r.Name)
				}
			}
			if r.Type == "image" && r.Name != "" {
				low := strings.ToLower(r.Name)
				if strings.Contains(low, "active") || strings.Contains(low, "away") || strings.Contains(low, "snooz") {
					presence = strings.TrimSpace(r.Name)
				}
			}
		}
		rawName := strings.TrimSpace(strings.Join(texts, ""))
		cls := strings.Join(classes, " ")
		selected := strings.Contains(cls, "p-channel_sidebar__static_list__item--selected") ||
			strings.Contains(cls, "p-channel_sidebar__channel--selected") ||
			strings.Contains(cls, "p-channel_sidebar__link--selected")
		unread := strings.Contains(cls, "p-channel_sidebar__channel--unread") ||
			strings.Contains(cls, "p-channel_sidebar__link--unread")
		if invokeIdx < 0 {
			invokeIdx = i
		}
		if looksLikeChannelID(aid) {
			name := rawName
			if name == "" {
				name = cleanLinkName(e.Name)
			}
			kind := "channel"
			if aid[0] == 'D' {
				kind = "dm"
			}
			if strings.Contains(cls, "p-channel_sidebar__channel--mpim") {
				kind = "group_dm"
			}
			ch := Channel{
				ID:       aid,
				Name:     name,
				Kind:     kind,
				Section:  section,
				Unread:   unread,
				Selected: selected,
				Draft:    strings.Contains(cls, "p-channel_sidebar__channel--draft"),
				Muted:    strings.Contains(cls, "p-channel_sidebar__channel--muted") || strings.Contains(strings.ToLower(presence), "snooz"),
				Presence: presence,
			}
			sb.Channels = append(sb.Channels, ch)
			entries = append(entries, sidebarEntry{Index: i, InvokeIndex: invokeIdx, IsChannel: true, Channel: ch})
		} else {
			name := rawName
			if name == "" {
				name = cleanLinkName(e.Name)
			}
			ln := Link{ID: aid, Name: name, Unread: unread, Selected: selected}
			sb.Links = append(sb.Links, ln)
			entries = append(entries, sidebarEntry{Index: i, InvokeIndex: invokeIdx, IsChannel: false, Link: ln})
		}
	}
	return sb, entries
}

func selectedChannel(sb *Sidebar) *Channel {
	if sb == nil {
		return nil
	}
	for i := range sb.Channels {
		if sb.Channels[i].Selected {
			return &sb.Channels[i]
		}
	}
	return nil
}

func cleanChannelGroupName(name string) (string, bool) {
	if !strings.HasPrefix(name, "Channel ") {
		return "", false
	}
	n := strings.TrimSpace(strings.TrimPrefix(name, "Channel "))
	for _, suf := range []string{" (private)", " (group DM)", " (private channel)"} {
		if strings.HasSuffix(n, suf) {
			n = strings.TrimSpace(strings.TrimSuffix(n, suf))
		}
	}
	return n, true
}

func primaryViewName(elems []uia.Element) (string, bool) {
	for _, e := range elems {
		if e.Type == "group" && hasClassToken(e.ClassName, "p-view_contents--primary") {
			return e.Name, true
		}
	}
	return "", false
}

func findSearchModal(elems []uia.Element) int {
	for i, e := range elems {
		if e.Type == "window" && e.Name == "Search" && strings.Contains(e.ClassName, "ReactModal__Content") {
			return i
		}
	}
	return -1
}

func modalQuery(elems []uia.Element) string {
	modal := findSearchModal(elems)
	if modal < 0 {
		return ""
	}
	for i := modal + 1; i < len(elems); i++ {
		if elems[i].Type == "window" {
			break
		}
		if elems[i].Type == "combobox" && strings.Contains(elems[i].ClassName, "ql-editor") {
			for j := i + 1; j < len(elems); j++ {
				if elems[j].Type == "combobox" || elems[j].Type == "list" {
					break
				}
				if elems[j].Type == "text" {
					t := strings.TrimSpace(elems[j].Name)
					if t != "" && t != "Describe what you are looking for" {
						return t
					}
				}
			}
		}
	}
	return ""
}

func parseThreadListName(name string) (ThreadRef, bool) {
	var ref ThreadRef
	if !strings.HasPrefix(name, "Thread in ") {
		return ref, false
	}
	rest := strings.TrimPrefix(name, "Thread in ")
	idx := strings.LastIndex(rest, " (")
	if idx > 0 && strings.HasSuffix(rest, ")") {
		ref.ChannelName = strings.TrimSpace(rest[:idx])
		inside := rest[idx+2 : len(rest)-1]
		if comma := strings.LastIndex(inside, ", "); comma >= 0 {
			ref.ChannelType = strings.TrimSpace(inside[:comma])
			ref.ReplyCount = leadingInt(inside[comma+2:])
		} else {
			ref.ChannelType = strings.TrimSpace(inside)
		}
	} else {
		ref.ChannelName = strings.TrimSpace(rest)
	}
	return ref, true
}

func findThreadListIndex(elems []uia.Element) int {
	for i, e := range elems {
		if e.Type == "list" && strings.HasPrefix(e.Name, "Thread in ") {
			return i
		}
	}
	return -1
}

func parseThreadAid(aid string) (channelID, rootTS, replyID string, ok bool) {
	const marker = "-thread-list-Thread_"
	idx := strings.Index(aid, marker)
	if idx < 0 {
		return "", "", "", false
	}
	head := aid[:idx]
	replyID = aid[idx+len(marker):]
	parts := strings.SplitN(head, "-", 2)
	if len(parts) != 2 || replyID == "" || replyID == "input" {
		return "", "", "", false
	}
	return parts[0], parts[1], replyID, true
}

func findChannelMessageListIndex(elems []uia.Element) int {
	firstSR := -1
	for i, e := range elems {
		if e.Type != "list" || !strings.Contains(e.ClassName, "sr-only") {
			continue
		}
		if firstSR < 0 {
			firstSR = i
		}
		for j := i + 1; j < len(elems); j++ {
			if elems[j].Type == "list" {
				break
			}
			if elems[j].Type == "listitem" && isActualMessageID(elems[j].AutomationID) {
				return i
			}
		}
	}
	return firstSR
}

func isActualMessageID(aid string) bool {
	if !strings.HasPrefix(aid, "message-list_") {
		return false
	}
	rest := strings.TrimPrefix(aid, "message-list_")
	return reMessageTS.MatchString(rest)
}

func messageTS(aid string) (string, bool) {
	if !isActualMessageID(aid) {
		return "", false
	}
	return strings.TrimPrefix(aid, "message-list_"), true
}

func nextListitemEnd(elems []uia.Element, start int) int {
	for j := start + 1; j < len(elems); j++ {
		if elems[j].Type == "listitem" || elems[j].Type == "list" {
			return j
		}
	}
	return len(elems)
}

func findSenderIndex(elems []uia.Element, start, end int) int {
	for j := start + 1; j < end; j++ {
		e := elems[j]
		if e.Type == "button" && strings.Contains(e.ClassName, "c-message__sender_button") {
			return j
		}
	}
	return -1
}

func findTimestampIndex(elems []uia.Element, start, end int) int {
	for j := start + 1; j < end; j++ {
		e := elems[j]
		if e.Type == "hyperlink" && strings.Contains(e.ClassName, "c-timestamp") {
			return j
		}
	}
	return -1
}

func parseReactions(elems []uia.Element, start, end int) []Reaction {
	var out []Reaction
	for j := start + 1; j < end; j++ {
		e := elems[j]
		if e.Type != "button" || !hasClassToken(e.ClassName, "c-reaction") {
			continue
		}
		count, emoji := parseReactionButton(e.Name)
		if count == 0 || emoji == "" {
			for k := j + 1; k < end; k++ {
				ce := elems[k]
				if ce.Type == "button" && hasClassToken(ce.ClassName, "c-reaction") {
					break
				}
				if ce.Type == "button" && hasClassToken(ce.ClassName, "c-reaction_add") {
					break
				}
				if ce.Type == "group" && strings.Contains(ce.ClassName, "c-reaction_bar") && k > j+1 {
					break
				}
				if emoji == "" && ce.Type == "image" && strings.Contains(ce.ClassName, "c-emoji") {
					emoji = strings.TrimSuffix(strings.TrimSpace(ce.Name), " emoji")
				}
				if count == 0 && ce.Type == "text" {
					if n := leadingInt(ce.Name); n > 0 && allDigits(strings.TrimSpace(ce.Name)) {
						count = n
					}
				}
			}
		}
		if emoji != "" {
			if count == 0 {
				count = 1
			}
			out = append(out, Reaction{Count: count, Emoji: emoji})
		}
	}
	return out
}

// Exported parsing entry points keep Slack integration testable without live UI.
func ScanSidebar(snap uia.Snapshot, rawFn func(int) []uia.Element) (Sidebar, []sidebarEntry) {
	return scanSidebar(snap, rawFn)
}

func ParseView(snap uia.Snapshot, sidebar *Sidebar) View {
	return parseView(snap, sidebar)
}

func ParseChannelMessages(elems []uia.Element, ref ChannelRef) ChannelMessages {
	return parseChannelMessages(elems, ref)
}

func ParseThreadPane(elems []uia.Element) (Thread, bool) {
	return parseThreadPane(elems)
}

func ParseThreadsView(elems []uia.Element, channelNames map[string]string) ThreadsList {
	return parseThreadsView(elems, channelNames)
}

func ParseSearchResults(elems []uia.Element, query, effective, channelFilter string) SearchResults {
	return parseSearchResults(elems, query, effective, channelFilter)
}

func buildMessageBody(elems []uia.Element, bodyStart, end int) (string, bool) {
	var b strings.Builder
	leading := true
	truncated := false
	for j := bodyStart; j < end; j++ {
		e := elems[j]
		if e.Type == "group" && strings.Contains(e.ClassName, "c-reaction_bar") {
			break
		}
		if e.Type == "button" {
			if strings.Contains(e.ClassName, "c-message__reply_count") {
				break
			}
			if strings.Contains(e.ClassName, "c-search__expand") {
				truncated = true
				continue
			}
			if strings.Contains(e.ClassName, "c-reaction") || strings.Contains(e.ClassName, "c-reaction_add") {
				continue
			}
			if strings.Contains(e.ClassName, "c-link--button") {
				name := strings.TrimSpace(e.Name)
				if name == "" || name == "Add reaction." || name == "... Show more" {
					continue
				}
				if leading {
					leading = false
				}
				b.WriteString(name)
			}
			continue
		}
		if e.Type == "text" {
			if strings.HasPrefix(strings.TrimSpace(e.Name), "Last reply ") {
				break
			}
			text := e.Name
			if leading {
				trimmed := strings.TrimLeft(text, "\r\n")
				if strings.TrimSpace(trimmed) == "" {
					continue
				}
				text = trimmed
				leading = false
			}
			b.WriteString(text)
			continue
		}
		if e.Type == "hyperlink" {
			if strings.Contains(e.ClassName, "c-timestamp") {
				continue
			}
			text := e.Name
			if leading && strings.TrimSpace(text) == "" {
				continue
			}
			leading = false
			b.WriteString(text)
			continue
		}
		if e.Type == "image" {
			if em := emojiFromImageName(e.Name); em != "" {
				leading = false
				b.WriteString(em)
			}
			continue
		}
		if e.Type == "group" && strings.Contains(e.ClassName, "c-mrkdwn__br") {
			if !leading {
				b.WriteString("\n")
			}
			continue
		}
	}
	return strings.TrimSpace(b.String()), truncated
}

func parseMessageItem(elems []uia.Element, start, end int, id, channelID, threadID, inheritAuthor string, isReply bool) Message {
	m := Message{ID: id, ChannelID: channelID}
	senderIdx := findSenderIndex(elems, start, end)
	if senderIdx >= 0 {
		m.Author = strings.TrimSpace(elems[senderIdx].Name)
	}
	if m.Author == "" && inheritAuthor != "" {
		m.Author = inheritAuthor
	}
	tsIdx := findTimestampIndex(elems, start, end)
	if tsIdx >= 0 {
		m.Time = cleanTimestamp(elems[tsIdx].Name)
	}
	bodyStart := start + 1
	if tsIdx >= 0 {
		bodyStart = tsIdx + 1
	} else if senderIdx >= 0 {
		bodyStart = senderIdx + 1
	}
	m.Text, _ = buildMessageBody(elems, bodyStart, end)
	m.Reactions = parseReactions(elems, start, end)
	for j := start + 1; j < end; j++ {
		e := elems[j]
		if e.Type == "button" && strings.Contains(e.ClassName, "c-message__reply_count") {
			m.ReplyCount = leadingInt(e.Name)
			for k := j + 1; k < end; k++ {
				if elems[k].Type == "listitem" {
					break
				}
				if elems[k].Type == "text" && strings.HasPrefix(elems[k].Name, "Last reply ") {
					m.LastReply = strings.TrimSpace(strings.TrimPrefix(elems[k].Name, "Last reply "))
					break
				}
			}
			break
		}
	}
	if isReply {
		m.IsReply = true
		if threadID != "" {
			m.ThreadID = threadID
		}
	} else if m.ReplyCount > 0 {
		m.IsRoot = true
		m.ThreadID = m.ID
	}
	return m
}

func parseChannelMessages(elems []uia.Element, ref ChannelRef) ChannelMessages {
	res := ChannelMessages{Channel: ref, Messages: []Message{}}
	li := findChannelMessageListIndex(elems)
	if li < 0 {
		return res
	}
	prevAuthor := ""
	for i := li + 1; i < len(elems); i++ {
		e := elems[i]
		if e.Type == "list" {
			break
		}
		if e.Type != "listitem" {
			continue
		}
		id, ok := messageTS(e.AutomationID)
		if !ok {
			continue
		}
		end := nextListitemEnd(elems, i)
		m := parseMessageItem(elems, i, end, id, ref.ID, "", prevAuthor, false)
		if m.Author != "" {
			prevAuthor = m.Author
		}
		res.Messages = append(res.Messages, m)
	}
	return res
}

func parseThreadPane(elems []uia.Element) (Thread, bool) {
	li := findThreadListIndex(elems)
	if li < 0 {
		return Thread{}, false
	}
	ref, _ := parseThreadListName(elems[li].Name)
	th := Thread{Thread: ref, Replies: []Message{}}
	prevAuthor := ""
	for i := li + 1; i < len(elems); i++ {
		e := elems[i]
		if e.Type == "list" {
			break
		}
		if e.Type != "listitem" {
			continue
		}
		aid := e.AutomationID
		if strings.HasSuffix(aid, "-thread-list-Thread_input") {
			break
		}
		chID, rootTS, replyID, ok := parseThreadAid(aid)
		if !ok {
			continue
		}
		if th.Thread.ChannelID == "" {
			th.Thread.ChannelID = chID
		}
		if th.Thread.RootTS == "" {
			th.Thread.RootTS = rootTS
		}
		end := nextListitemEnd(elems, i)
		m := parseMessageItem(elems, i, end, replyID, th.Thread.ChannelID, th.Thread.RootTS, prevAuthor, true)
		if m.Author != "" {
			prevAuthor = m.Author
		}
		th.Replies = append(th.Replies, m)
	}
	th.Channel = ChannelRef{ID: th.Thread.ChannelID, Name: th.Thread.ChannelName, Kind: th.Thread.ChannelType}
	return th, true
}

func findThreadsListIndex(elems []uia.Element) int {
	for i, e := range elems {
		if e.Type == "list" && (e.Name == "Threads" || strings.HasPrefix(e.Name, "Threads,")) {
			return i
		}
	}
	return -1
}

func parseThreadsView(elems []uia.Element, channelNames map[string]string) ThreadsList {
	out := ThreadsList{Threads: []ThreadActivity{}}
	li := findThreadsListIndex(elems)
	if li < 0 {
		return out
	}
	out.ListTitle = elems[li].Name
	newSection := false
	prevRoot := ""
	prevAuthor := ""
	for i := li + 1; i < len(elems); i++ {
		e := elems[i]
		if e.Type == "list" {
			break
		}
		if e.Type != "listitem" {
			continue
		}
		aid := e.AutomationID
		if !strings.HasPrefix(aid, "threads_view_") {
			continue
		}
		if strings.HasPrefix(aid, "threads_view_divider-") {
			newSection = true
			continue
		}
		if strings.HasPrefix(aid, "threads_view_heading-") || strings.HasPrefix(aid, "threads_view_footer-") {
			continue
		}
		base := strings.TrimPrefix(aid, "threads_view_")
		parts := strings.Split(base, "-")
		if len(parts) != 3 || !strings.Contains(parts[1], ".") || !strings.Contains(parts[2], ".") {
			continue
		}
		chID, rootTS, replyTS := parts[0], parts[1], parts[2]
		inherit := ""
		if rootTS == prevRoot {
			inherit = prevAuthor
		}
		end := nextListitemEnd(elems, i)
		m := parseMessageItem(elems, i, end, replyTS, chID, rootTS, inherit, true)
		if m.Author != "" {
			prevAuthor = m.Author
		} else {
			prevAuthor = ""
		}
		prevRoot = rootTS
		out.Threads = append(out.Threads, ThreadActivity{
			ChannelID:   chID,
			ChannelName: channelNames[chID],
			ThreadID:    rootTS,
			Message:     m,
			New:         newSection,
		})
	}
	return out
}

func parseSearchResults(elems []uia.Element, query, effective, channelFilter string) SearchResults {
	out := SearchResults{Query: query, Effective: effective, ChannelFilter: channelFilter, Results: []SearchResultItem{}}
	li := -1
	for i, e := range elems {
		if e.Type == "list" && strings.HasPrefix(e.Name, "Message results") {
			li = i
			out.ListTitle = e.Name
			break
		}
	}
	if li >= 0 {
		for i := 0; i < li; i++ {
			if elems[i].Type == "text" {
				if m := reResultsCount.FindStringSubmatch(strings.TrimSpace(elems[i].Name)); len(m) == 2 {
					out.Total, _ = strconv.Atoi(m[1])
				}
			}
		}
	}
	if out.Query == "" {
		for _, e := range elems {
			if e.Type == "button" && strings.Contains(e.ClassName, "p-top_nav__search") && strings.HasPrefix(e.Name, "Search: ") {
				out.Query = strings.TrimSpace(strings.TrimPrefix(e.Name, "Search: "))
				break
			}
		}
	}
	if out.Effective == "" {
		out.Effective = out.Query
	}
	if li < 0 {
		return out
	}
	for i := li + 1; i < len(elems); i++ {
		e := elems[i]
		if e.Type == "list" {
			break
		}
		if e.Type != "listitem" {
			continue
		}
		end := nextListitemEnd(elems, i)
		item := SearchResultItem{Index: len(out.Results) + 1}
		senderIdx := findSenderIndex(elems, i, end)
		if senderIdx >= 0 {
			item.Author = strings.TrimSpace(elems[senderIdx].Name)
		}
		tsIdx := findTimestampIndex(elems, i, end)
		if tsIdx >= 0 {
			item.Time = cleanTimestamp(elems[tsIdx].Name)
		}
		// Metadata between sender and timestamp: "Thread in", channel name, etc.
		var meta []string
		for j := i + 1; j < end && (tsIdx < 0 || j < tsIdx); j++ {
			ce := elems[j]
			if ce.Type != "text" || j == senderIdx {
				continue
			}
			t := strings.TrimSpace(ce.Name)
			if t == "" {
				continue
			}
			if t == "APP" || t == "BOT" || t == "WORKFLOW" {
				continue
			}
			meta = append(meta, t)
		}
		item.Context = strings.Join(meta, " ")
		for k, t := range meta {
			if t == "Thread in" {
				item.InThread = true
				if k+1 < len(meta) {
					item.Channel = meta[k+1]
				}
				break
			}
		}
		bodyStart := i + 1
		if tsIdx >= 0 {
			bodyStart = tsIdx + 1
		} else if senderIdx >= 0 {
			bodyStart = senderIdx + 1
		}
		item.Text, item.Truncated = buildMessageBody(elems, bodyStart, end)
		if !item.Truncated {
			for j := i + 1; j < end; j++ {
				if elems[j].Type == "button" && strings.Contains(elems[j].ClassName, "c-search__expand") {
					item.Truncated = true
					break
				}
			}
		}
		out.Results = append(out.Results, item)
	}
	return out
}

func parseView(snap uia.Snapshot, sidebar *Sidebar) View {
	elems := snap.Elements
	out := View{HWND: uint64(snap.HWND)}
	if len(elems) > 0 {
		out.WindowTitle = elems[0].Name
		out.Tab = ""
	}
	if sidebar != nil {
		out.Workspace = sidebar.Workspace
		out.Workspaces = sidebar.Workspaces
	} else {
		out.Workspace, out.Workspaces = parseWorkspaces(elems)
	}
	for _, e := range elems {
		if e.Type == "tabitem" && strings.Contains(e.ClassName, "p-tab_rail__button") &&
			(strings.Contains(e.ClassName, "p-tab_rail__button--active") || hasClassToken(e.ClassName, "c-tabs__tab--active")) {
			out.Tab = e.Name
			break
		}
	}
	if findSearchModal(elems) >= 0 {
		out.View = "search"
		out.SearchQuery = modalQuery(elems)
		return out
	}

	if th, ok := parseThreadPane(elems); ok {
		out.ThreadOpen = true
		ref := th.Thread
		out.Thread = &ref
	}
	for _, e := range elems {
		if e.Type == "button" && strings.Contains(e.ClassName, "p-top_nav__search") && strings.HasPrefix(e.Name, "Search: ") {
			out.View = "search_results"
			out.SearchQuery = strings.TrimSpace(strings.TrimPrefix(e.Name, "Search: "))
			break
		}
	}
	if pv, ok := primaryViewName(elems); ok {
		if out.View == "" {
			if n, isChan := cleanChannelGroupName(pv); isChan {
				out.View = "channel"
				ref := &ChannelRef{Name: n}
				if sidebar != nil {
					if sel := selectedChannel(sidebar); sel != nil {
						ref.ID = sel.ID
						ref.Kind = sel.Kind
					}
				}
				out.Channel = ref
			} else if pv == "Threads" {
				out.View = "threads"
			} else if pv == "Home" {
				out.View = "home"
			} else if pv != "" {
				out.View = "other"
			}
		} else if out.View == "search_results" {
			// keep search_results
		}
	}
	if out.View == "" {
		if findThreadsListIndex(elems) >= 0 {
			out.View = "threads"
		} else if findChannelMessageListIndex(elems) >= 0 {
			out.View = "channel"
		} else if strings.Contains(strings.ToLower(out.WindowTitle), "search") && strings.HasSuffix(out.WindowTitle, " - Slack") {
			out.View = "search_results"
		} else {
			out.View = "other"
		}
	}
	return out
}
