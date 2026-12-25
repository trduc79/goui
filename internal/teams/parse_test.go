//go:build windows

package teams

import (
	"testing"

	"goui/internal/uia"
)

func TestParseTeamCard(t *testing.T) {
	tm, ok := parseTeamCard("Team Power Tampering & MIR manual, Go to Manage channels Private 20 people 1 channels For manual data upload Team Power Tampering & MIR manual, More Options Owner")
	if !ok {
		t.Fatal("team card not parsed")
	}
	if tm.Name != "Power Tampering & MIR manual" || tm.Privacy != "private" ||
		tm.Members != 20 || tm.Channels != 1 || !tm.Owned ||
		tm.Description != "For manual data upload" {
		t.Fatalf("team = %+v", tm)
	}
	member, ok := parseTeamCard("Team Shared Operations, Go to Manage channels Public 100 people 3 channels Operations Team Shared Operations, More Options")
	if !ok || member.Owned || member.Privacy != "public" || member.Channels != 3 {
		t.Fatalf("member team = %+v, ok=%v", member, ok)
	}
}

func TestParseTeamPageAndDeduplicate(t *testing.T) {
	label := "Team Example, Go to Manage channels Private 2 people 1 channel Example Team Example, More Options Owner"
	snap := uia.Snapshot{Elements: []uia.Element{
		{Type: "text", Name: "Your teams and channels"},
		{Type: "button", Name: "All, Selected"},
		{Type: "button", Name: "Teams you own"},
		{Type: "control(50029)", Name: label},
		{Type: "control(50029)", Name: label},
		{Type: "button", Name: "Team Example, Go to Manage channels"},
		{Type: "button", Name: "Team Example, More Options"},
	}}
	p, ok := parseTeamPage(snap)
	if !ok || p.Filter != "all" || len(p.Cards) != 1 {
		t.Fatalf("page = %+v, ok=%v", p, ok)
	}
	if p.Cards[0].OpenIndex != 5 || p.Cards[0].OptionIndex != 6 {
		t.Fatalf("card indexes = %+v", p.Cards[0])
	}
}

func TestParseTeamChannelPage(t *testing.T) {
	snap := uia.Snapshot{Elements: []uia.Element{
		{Type: "text", Name: "Power Team"},
		{Type: "tabitem", Name: "Channels"},
		{Type: "control(50029)", Name: "General Last active: yesterday General Recommended Row 1 of 2"},
		{Type: "button", Name: "Go to channel"},
		{Type: "control(50029)", Name: "Alerts Last active: today Alerts Recommended Row 2 of 2"},
		{Type: "button", Name: "Go to channel"},
	}}
	channels, ok := parseTeamChannelPage(snap, "Power Team")
	if !ok || len(channels) != 2 {
		t.Fatalf("channels=%+v active=%v", channels, ok)
	}
	if channels[0].Chat.Name != "General" || channels[0].Index != 3 ||
		channels[1].Chat.Name != "Alerts" || channels[1].Index != 5 {
		t.Fatalf("channels=%+v", channels)
	}
}

func TestCreateTeamPreviewRequiresFirstChannel(t *testing.T) {
	c := &Client{}
	res, err := c.CreateTeam("Automation", "test", "", "private", false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Action != "needs_confirmation" || len(res.Required) != 1 || res.Required[0] != "first_channel" {
		t.Fatalf("preview = %+v", res)
	}
	res, err = c.CreateTeam("Automation", "test", "Alerts", "private", false)
	if err != nil || res.Action != "needs_confirmation" || res.Channel != "Alerts" || len(res.Required) != 0 {
		t.Fatalf("complete preview = %+v, err=%v", res, err)
	}
}

func TestParseRailRow(t *testing.T) {
	tests := []struct {
		in       string
		ok       bool
		name     string
		kind     string
		team     string
		unread   bool
		pinned   bool
		presence string
	}{
		{in: "Chat Example Person Away", ok: true, name: "Example Person", kind: "chat", presence: "Away"},
		{in: "Chat Example Person (You)", ok: true, name: "Example Person (You)", kind: "chat"},
		{in: "Group chat Example Office Has pinned messages", ok: true, name: "Example Office", kind: "group", pinned: true},
		{in: "Meeting chat Weekly huddle", ok: true, name: "Weekly huddle", kind: "meeting"},
		{in: "Teams and channels Example Team Unread Channel General and Events", ok: true,
			name: "General and Events", kind: "channel", team: "Example Team", unread: true},
		{in: "Teams and channels Example Team Private Channel Trade Union Members", ok: true,
			name: "Trade Union Members", kind: "channel", team: "Example Team"},
		{in: "Teams and channels Unread Team Example AWS Training and Certification Global Has context menu", ok: true,
			name: "Example AWS Training and Certification Global", kind: "team", team: "Example AWS Training and Certification Global", unread: true},
		{in: "Teams and channels Example Team Unread Has context menu", ok: true,
			name: "Example Team", kind: "team", team: "Example Team", unread: true},
		{in: "See all channels", ok: false},
		{in: "Join communities", ok: false},
	}
	for _, tt := range tests {
		ch, ok := parseRailRow(tt.in)
		if ok != tt.ok {
			t.Fatalf("%q: ok = %v, want %v", tt.in, ok, tt.ok)
		}
		if !ok {
			continue
		}
		if ch.Name != tt.name || ch.Kind != tt.kind || ch.Team != tt.team ||
			ch.Unread != tt.unread || ch.Pinned != tt.pinned || ch.Presence != tt.presence {
			t.Errorf("%q: got %+v, want name=%q kind=%q team=%q unread=%v pinned=%v presence=%q",
				tt.in, ch, tt.name, tt.kind, tt.team, tt.unread, tt.pinned, tt.presence)
		}
	}
}

func TestSplitQuote(t *testing.T) {
	text, q := splitQuote("Begin quote, Quyen Duong, 2026-12-04 11:09, trong bánh, End quote coi phim")
	if q == nil || q.Author != "Quyen Duong" || q.Time != "2026-12-04 11:09" || q.Text != "trong bánh" {
		t.Fatalf("leading quote: got %+v text=%q", q, text)
	}
	if text != "coi phim" {
		t.Fatalf("leading quote text = %q", text)
	}
	text, q = splitQuote("trả lời đây Begin quote, Display Name, 2026-12-15 12:17, 📄, End quote")
	if q == nil || q.Author != "Display Name" || q.Text != "📄" {
		t.Fatalf("trailing quote: got %+v text=%q", q, text)
	}
	if text != "trả lời đây" {
		t.Fatalf("trailing quote text = %q", text)
	}
	if text, q := splitQuote("no quote"); q != nil || text != "no quote" {
		t.Fatalf("plain text changed: %q %+v", text, q)
	}
}

func TestParseReactionButton(t *testing.T) {
	tests := []struct {
		in    string
		n     int
		emoji string
	}{
		{"1 Laugh reaction.", 1, "Laugh"},
		{"2 Laugh reactions.", 2, "Laugh"},
		{"18 OK reactions with no, light and dark skin tones.", 18, "OK"},
		{"More reactions", 0, ""},
	}
	for _, tt := range tests {
		n, emoji := parseReactionButton(tt.in)
		if n != tt.n || emoji != tt.emoji {
			t.Errorf("%q: got %d %q, want %d %q", tt.in, n, emoji, tt.n, tt.emoji)
		}
	}
}

func TestParseHeaderAndView(t *testing.T) {
	elems := []uia.Element{
		{Type: "window", Name: "Chat | Alice | Org | a@b.c | Microsoft Teams"},
		{Type: "group", AutomationID: "chat-header-19:abc@thread.v2"},
		{Type: "button", Name: "Profile picture"},
		{Type: "text", Name: "Alice"},
		{Type: "group", Name: "Message List"},
		{Type: "edit", Name: "Type a message", AutomationID: "new-message-guid"},
	}
	snap := uia.Snapshot{Token: 1, HWND: 42, Elements: elems}
	h := parseHeader(elems)
	if h == nil || h.Name != "Alice" || h.Kind != "chat" || h.ThreadID != "19:abc@thread.v2" {
		t.Fatalf("header = %+v", h)
	}
	v := parseView(snap, &Sidebar{})
	if v.App != "chat" || v.View != "conversation" || !v.Compose {
		t.Fatalf("view = %+v", v)
	}
}

func TestParseChannelHeaderFromWindowTitle(t *testing.T) {
	elems := []uia.Element{{
		Type: "window", Name: "Chat | Data Platform | General | Microsoft Teams",
	}}
	h := parseHeader(elems)
	if h == nil || h.Name != "General" || h.Team != "Data Platform" || h.Kind != "channel" {
		t.Fatalf("header = %+v", h)
	}
}

func TestParseChannelHeaderIgnoredOnTeamDirectory(t *testing.T) {
	elems := []uia.Element{
		{Type: "window", Name: "Chat | Data Platform | General | Microsoft Teams"},
		{Type: "text", Name: "Your teams and channels"},
	}
	if h := parseHeader(elems); h != nil {
		t.Fatalf("directory parsed as conversation: %+v", h)
	}
	elems = []uia.Element{
		{Type: "window", Name: "Chat | Data Platform | General | Microsoft Teams"},
		{Type: "toolbar", Name: "Channel list toolbar"},
	}
	if h := parseHeader(elems); h != nil {
		t.Fatalf("channel list parsed as conversation: %+v", h)
	}
}

func TestParseChannelControlMessage(t *testing.T) {
	elems := []uia.Element{{
		Type: "group", Name: "Alice left the team.", AutomationID: "message-body-123",
	}}
	msgs, total := parseMessages(elems, 0)
	if total != 1 || len(msgs) != 1 || msgs[0].Text != "Alice left the team." {
		t.Fatalf("messages=%+v total=%d", msgs, total)
	}
}

func TestParseMessages(t *testing.T) {
	elems := []uia.Element{
		{Type: "window", Name: "w"},
		{Type: "group", Name: "Message List"},
		// Message 1: text with a leading quote and reactions.
		{Type: "text", Name: "hidden summary by Quyen Duong"},
		{Type: "text", Name: "Quyen Duong"},
		{Type: "text", Name: "Monday, December 15, 2026 9:00.", AutomationID: "timestamp-1001", ClassName: "fui-ChatMessage__timestamp"},
		{Type: "text", Name: "12-15 09:00"},
		{Type: "group", Name: "", AutomationID: "message-body-1001"},
		{Type: "button", Name: "More message options"},
		{Type: "group", Name: "Begin quote, Bob, 2026-12-14 10:00, earlier, End quote hi there", AutomationID: "content-1001"},
		{Type: "toolbar", Name: "Reaction summary"},
		{Type: "button", Name: "2 Laugh reactions."},
		{Type: "button", Name: "More reactions"},
		// Message 2: author omitted (inherits), mention, no content group.
		{Type: "text", Name: "Monday, December 15, 2026 9:05.", AutomationID: "timestamp-1002", ClassName: "fui-ChatMessage__timestamp"},
		{Type: "text", Name: "12-15 09:05"},
		{Type: "group", Name: "", AutomationID: "message-body-1002"},
		{Type: "button", Name: "Mentioned Alice"},
	}
	msgs, total := parseMessages(elems, 0)
	if total != 2 || len(msgs) != 2 {
		t.Fatalf("total=%d len=%d", total, len(msgs))
	}
	m := msgs[0]
	if m.ID != "1001" || m.Author != "Quyen Duong" || m.Timestamp != "12-15 09:00" ||
		m.Text != "hi there" || m.Quote == nil || m.Quote.Author != "Bob" ||
		len(m.Reactions) != 1 || m.Reactions[0].Count != 2 || m.Reactions[0].Emoji != "Laugh" {
		t.Fatalf("message 1 = %+v", m)
	}
	if msgs[1].Author != "Quyen Duong" {
		t.Fatalf("message 2 should inherit author, got %q", msgs[1].Author)
	}
	if len(msgs[1].Mentions) != 1 || msgs[1].Mentions[0] != "Alice" {
		t.Fatalf("message 2 mentions = %v", msgs[1].Mentions)
	}
	limited, total := parseMessages(elems, 1)
	if total != 2 || len(limited) != 1 || limited[0].ID != "1002" {
		t.Fatalf("limit: total=%d msgs=%+v", total, limited)
	}
}

func TestScanSidebar(t *testing.T) {
	snap := uia.Snapshot{Token: 1, HWND: 7, Elements: []uia.Element{
		{Type: "window", Name: "Chat | Alice | Microsoft Teams"},
		{Type: "tree", Name: "Teams"},
		{Type: "treeitem", Name: "Quick views"},
		{Type: "treeitem", Name: "Mentions", AutomationID: "menur1"},
		{Type: "treeitem", Name: "Chats"},
		{Type: "treeitem", Name: "Chat Alice Available", AutomationID: "menur2"},
		{Type: "treeitem", Name: "Group chat Project Unread", AutomationID: "menur3"},
		{Type: "treeitem", Name: "Teams and channels"},
		{Type: "treeitem", Name: "Teams and channels Team Core Channel General", AutomationID: "menur4"},
		{Type: "toolbar", Name: "Jump to"},
		{Type: "button", Name: "should not parse"},
	}}
	sb, entries := scanSidebar(snap, "Alice")
	if len(sb.Sections) != 3 {
		t.Fatalf("sections = %v", sb.Sections)
	}
	if len(sb.Chats) != 3 || len(entries) != 3 {
		t.Fatalf("chats = %+v entries = %+v", sb.Chats, entries)
	}
	if !sb.Chats[0].Selected || sb.Chats[0].Presence != "Available" {
		t.Fatalf("first chat = %+v", sb.Chats[0])
	}
	if !sb.Chats[1].Unread || sb.Chats[1].Section != "Chats" {
		t.Fatalf("second chat = %+v", sb.Chats[1])
	}
}
