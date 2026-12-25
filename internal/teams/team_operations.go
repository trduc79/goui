//go:build windows

package teams

import (
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"strings"
	"time"

	"goui/internal/uia"
	"goui/internal/w32"
)

type teamChannel struct {
	Chat  Chat
	Index int
}

func foregroundClickElement(c *Client, s uia.Snapshot, index int) error {
	previous := w32.GetForegroundWindow()
	defer func() {
		if previous != 0 && w32.RootWindow(previous) != w32.RootWindow(c.HWND) {
			_ = w32.EnsureForeground(previous, time.Second)
		}
	}()
	if err := w32.EnsureForeground(c.HWND, 3*time.Second); err != nil {
		return err
	}
	r := s.Elements[index].Rect
	return w32.MouseClick(r.X+r.Width/2, r.Y+r.Height/2, "left", false)
}

func (c *Client) clickTeamElement(s uia.Snapshot, index int, wait func() bool) error {
	mode := c.TeamMode
	switch mode {
	case SearchForeground, SearchAuto:
	default:
		mode = SearchBackground
	}
	if mode != SearchForeground {
		if err := c.clickElement(s, index); err == nil {
			deadline := time.Now().Add(5 * time.Second)
			for !wait() && time.Now().Before(deadline) {
				time.Sleep(150 * time.Millisecond)
			}
			if wait() {
				return nil
			}
		}
		if mode == SearchBackground {
			return errors.New("the background Teams click did not change the view; explicitly enable team input mode auto or foreground to allow fallback")
		}
	}
	return foregroundClickElement(c, s, index)
}

func parseTeamChannelPage(s uia.Snapshot, teamName string) ([]teamChannel, bool) {
	active := false
	for _, e := range s.Elements {
		if e.Type == "text" && strings.EqualFold(strings.TrimSpace(e.Name), teamName) {
			active = true
		}
		if e.Type == "tabitem" && strings.EqualFold(strings.TrimSpace(e.Name), "Channels") {
			active = true
		}
	}
	if !active {
		return nil, false
	}
	var names []string
	for _, e := range s.Elements {
		if e.Type != "control(50029)" || e.Offscreen || strings.HasPrefix(e.Name, "Go to channel ") {
			continue
		}
		name := strings.TrimSpace(e.Name)
		if i := strings.Index(name, " Last active:"); i >= 0 {
			name = strings.TrimSpace(name[:i])
		}
		if name == "" {
			continue
		}
		duplicate := false
		for _, prior := range names {
			if strings.EqualFold(prior, name) {
				duplicate = true
				break
			}
		}
		if !duplicate {
			names = append(names, name)
		}
	}
	var buttons []int
	for i, e := range s.Elements {
		if e.Type == "button" && strings.EqualFold(strings.TrimSpace(e.Name), "Go to channel") &&
			!e.Offscreen && !e.Disabled {
			buttons = append(buttons, i)
		}
	}
	out := make([]teamChannel, 0, len(names))
	for i, name := range names {
		action := -1
		if i < len(buttons) {
			action = buttons[i]
		}
		out = append(out, teamChannel{
			Chat:  Chat{Name: name, Kind: "channel", Team: teamName, Channel: name},
			Index: action,
		})
	}
	return out, true
}

func teamChannelEntries(s uia.Snapshot, teamName string) ([]teamChannel, error) {
	if channels, ok := parseTeamChannelPage(s, teamName); ok {
		return channels, nil
	}
	_, entries := scanSidebar(s, "")
	var out []teamChannel
	for _, entry := range entries {
		if entry.Chat.Kind == "channel" && strings.EqualFold(entry.Chat.Team, teamName) {
			out = append(out, teamChannel{Chat: entry.Chat, Index: entry.Index})
		}
	}
	return out, nil
}

func findTeamChannel(entries []teamChannel, channel string) (teamChannel, error) {
	channel = strings.TrimSpace(channel)
	if channel == "" {
		if len(entries) == 1 {
			return entries[0], nil
		}
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Chat.Name)
		}
		return teamChannel{}, fmt.Errorf("team has %d channels; pass --channel (available: %s)", len(entries), strings.Join(names, ", "))
	}
	var exact []teamChannel
	for _, entry := range entries {
		if strings.EqualFold(entry.Chat.Name, channel) || strings.EqualFold(entry.Chat.Channel, channel) {
			exact = append(exact, entry)
		}
	}
	if len(exact) == 1 {
		return exact[0], nil
	}
	var partial []teamChannel
	lower := strings.ToLower(channel)
	for _, entry := range entries {
		if strings.Contains(strings.ToLower(entry.Chat.Name), lower) {
			partial = append(partial, entry)
		}
	}
	if len(partial) == 1 {
		return partial[0], nil
	}
	return teamChannel{}, fmt.Errorf("channel %q not found or ambiguous in this team", channel)
}

func (c *Client) restoreTeamNavigation(state View, initialPage teamPage) {
	if initialPage.Filter != "" {
		if _, _, err := c.openTeamDirectory(); err == nil {
			_, _, _ = c.selectTeamFilter(initialPage.Filter)
		}
		return
	}
	_ = c.RestoreView(state)
}

func (c *Client) openTeam(name string) (teamCard, []teamChannel, View, teamPage, error) {
	state, err := c.PrepareInteraction()
	if err != nil {
		return teamCard{}, nil, View{}, teamPage{}, err
	}
	initial := teamPage{}
	if s, e := c.snapshot(); e == nil {
		initial, _ = parseTeamPage(s)
	}
	_, _, err = c.openTeamDirectory()
	if err != nil {
		return teamCard{}, nil, state, initial, err
	}
	_, p, err := c.selectTeamFilter("all")
	if err != nil {
		return teamCard{}, nil, state, initial, err
	}
	card, err := findTeamCard(p.Cards, name)
	if err != nil {
		return teamCard{}, nil, state, initial, err
	}
	if card.OpenIndex < 0 {
		return teamCard{}, nil, state, initial, fmt.Errorf("team %q has no Manage channels action", card.Name)
	}
	s, err := c.snapshot()
	if err != nil {
		return teamCard{}, nil, state, initial, err
	}
	if err := c.clickTeamElement(s, card.OpenIndex, func() bool {
		fresh, e := c.snapshot()
		if e != nil {
			return false
		}
		channels, _ := teamChannelEntries(fresh, card.Name)
		return len(channels) > 0
	}); err != nil {
		return teamCard{}, nil, state, initial, fmt.Errorf("open team %q: %w", card.Name, err)
	}
	w32.GiveBackForeground(c.HWND, uintptr(state.ForegroundHWND))
	deadline := time.Now().Add(10 * time.Second)
	for {
		s, err = c.snapshot()
		if err != nil {
			return teamCard{}, nil, state, initial, err
		}
		entries, _ := teamChannelEntries(s, card.Name)
		if len(entries) > 0 {
			return card, entries, state, initial, nil
		}
		if time.Now().After(deadline) {
			return teamCard{}, nil, state, initial, fmt.Errorf("team %q did not open into a channel view", card.Name)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// TeamChannels lists channels after opening one team from the directory.
func (c *Client) TeamChannels(name string) (Team, []Chat, error) {
	restoreWindow := c.keepMinimizedForAutomation()
	defer restoreWindow()
	card, entries, state, initial, err := c.openTeam(name)
	defer func() {
		if state.HWND != 0 || initial.Filter != "" {
			c.restoreTeamNavigation(state, initial)
		}
	}()
	if err != nil {
		return Team{}, nil, err
	}
	channels := make([]Chat, 0, len(entries))
	for _, entry := range entries {
		channels = append(channels, entry.Chat)
	}
	if len(channels) == 0 {
		return Team{}, nil, fmt.Errorf("team %q opened, but no channels were exposed by the Teams UI", card.Name)
	}
	return card.Team, channels, nil
}

func (c *Client) selectTeamChannel(entries []teamChannel, channel string) (uia.Snapshot, teamChannel, error) {
	s, err := c.snapshot()
	if err != nil {
		return s, teamChannel{}, err
	}
	teamName := ""
	if len(entries) > 0 {
		teamName = entries[0].Chat.Team
	}
	currentEntries, err := teamChannelEntries(s, teamName)
	if err != nil {
		return s, teamChannel{}, err
	}
	entry, err := findTeamChannel(currentEntries, channel)
	if err != nil {
		return s, teamChannel{}, err
	}
	h := parseHeader(s.Elements)
	if h == nil || !strings.EqualFold(h.Name, entry.Chat.Name) {
		if entry.Index < 0 {
			return s, entry, fmt.Errorf("channel %q has no open action", entry.Chat.Name)
		}
		if _, ok := parseTeamChannelPage(s, teamName); ok {
			err = c.clickTeamElement(s, entry.Index, func() bool {
				fresh, e := c.snapshot()
				return e == nil && parseHeader(fresh.Elements) != nil &&
					strings.EqualFold(parseHeader(fresh.Elements).Name, entry.Chat.Name)
			})
		} else {
			err = c.UIA.Select(s.Token, entry.Index)
		}
		if err != nil {
			return s, entry, fmt.Errorf("open channel %q: %w", entry.Chat.Name, err)
		}
		s, err = c.waitForConversation(entry.Chat.Name, "", 8*time.Second)
		if err != nil {
			return s, entry, err
		}
	}
	deadline := time.Now().Add(4 * time.Second)
	for {
		s, err = c.snapshot()
		if err != nil {
			return s, entry, err
		}
		msgs, _ := parseMessages(s.Elements, 1)
		if len(msgs) > 0 || time.Now().After(deadline) {
			return s, entry, nil
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// ReadTeam opens a team channel, reads it, and restores the previous view.
func (c *Client) ReadTeam(team, channel string, limit int) (TeamConversation, error) {
	restoreWindow := c.keepMinimizedForAutomation()
	defer restoreWindow()
	card, entries, state, initial, err := c.openTeam(team)
	defer func() {
		if state.HWND != 0 || initial.Filter != "" {
			c.restoreTeamNavigation(state, initial)
		}
	}()
	if err != nil {
		return TeamConversation{}, err
	}
	s, entry, err := c.selectTeamChannel(entries, channel)
	if err != nil {
		return TeamConversation{}, err
	}
	conv := ParseConversation(s.Elements, limit)
	conv.Chat.Name = entry.Chat.Name
	conv.Chat.Kind = "channel"
	return TeamConversation{Team: card.Team, Channel: entry.Chat.Name, Conversation: conv}, nil
}

// FindTeam scans the loaded history of the selected team channels.
func (c *Client) FindTeam(team, channel, text string, limit int) (TeamFindResult, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return TeamFindResult{}, errors.New("team find text is required")
	}
	out := TeamFindResult{Text: text, Hits: []TeamSearchHit{}}
	restoreWindow := c.keepMinimizedForAutomation()
	defer restoreWindow()
	card, entries, state, initial, err := c.openTeam(team)
	defer func() {
		if state.HWND != 0 || initial.Filter != "" {
			c.restoreTeamNavigation(state, initial)
		}
	}()
	if err != nil {
		return out, err
	}
	out.Team = card.Name
	if channel != "" {
		entry, err := findTeamChannel(entries, channel)
		if err != nil {
			return out, err
		}
		entries = []teamChannel{entry}
		out.Channel = entry.Chat.Name
	}
	needle := strings.ToLower(text)
	for _, entry := range entries {
		s, selected, err := c.selectTeamChannel(entries, entry.Chat.Name)
		if err != nil {
			out.Skipped = append(out.Skipped, entry.Chat.Name+": "+err.Error())
			continue
		}
		conv := ParseConversation(s.Elements, limit)
		out.Scanned++
		out.Messages += len(conv.Messages)
		for _, message := range conv.Messages {
			body := message.Text
			if message.Quote != nil {
				body += " " + message.Quote.Text
			}
			if strings.Contains(strings.ToLower(body), needle) {
				out.Hits = append(out.Hits, TeamSearchHit{
					Team: card.Name, Channel: selected.Chat.Name, Message: message,
				})
			}
		}
	}
	return out, nil
}

func composeEdit(s uia.Snapshot) int {
	for i, e := range s.Elements {
		if e.Type == "edit" && strings.HasPrefix(e.AutomationID, "new-message-") && !e.Disabled {
			return i
		}
	}
	return -1
}

func sendButton(s uia.Snapshot) int {
	for i, e := range s.Elements {
		if e.Type == "button" && !e.Offscreen && !e.Disabled &&
			(strings.EqualFold(strings.TrimSpace(e.Name), "Send") ||
				strings.HasPrefix(strings.ToLower(strings.TrimSpace(e.Name)), "send ")) {
			return i
		}
	}
	return -1
}

func postInChannelButton(s uia.Snapshot) int {
	for i, e := range s.Elements {
		if e.Type == "button" && !e.Offscreen && !e.Disabled &&
			strings.EqualFold(strings.TrimSpace(e.Name), "Post in channel") {
			return i
		}
	}
	return -1
}

// WriteTeam previews or posts a channel message. Confirm must be explicitly true.
func (c *Client) WriteTeam(team, channel, text string, confirm bool) (TeamWriteResult, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return TeamWriteResult{}, errors.New("team message text is required")
	}
	dir, err := c.Teams("owned")
	if err != nil {
		return TeamWriteResult{}, err
	}
	card, err := findTeamCardFromPublic(dir.Teams, team)
	if err != nil {
		return TeamWriteResult{}, err
	}
	res := TeamWriteResult{Team: card.Name, Channel: channel, Preview: text}
	if !confirm {
		res.Action = "needs_confirmation"
		return res, nil
	}
	restoreWindow := c.keepMinimizedForAutomation()
	defer restoreWindow()
	opened, entries, state, initial, err := c.openTeam(card.Name)
	defer func() {
		if state.HWND != 0 || initial.Filter != "" {
			c.restoreTeamNavigation(state, initial)
		}
	}()
	if err != nil {
		return TeamWriteResult{}, err
	}
	s, entry, err := c.selectTeamChannel(entries, channel)
	if err != nil {
		return TeamWriteResult{}, err
	}
	res.Channel = entry.Chat.Name
	edit := composeEdit(s)
	if edit < 0 {
		start := postInChannelButton(s)
		if start < 0 {
			return res, fmt.Errorf("team %q channel %q has no writable composer", opened.Name, entry.Chat.Name)
		}
		if err := c.clickTeamElement(s, start, func() bool {
			fresh, e := c.snapshot()
			return e == nil && composeEdit(fresh) >= 0
		}); err != nil {
			return res, fmt.Errorf("open channel composer: %w", err)
		}
		deadline := time.Now().Add(5 * time.Second)
		for edit < 0 && time.Now().Before(deadline) {
			time.Sleep(250 * time.Millisecond)
			if s, err = c.snapshot(); err == nil {
				edit = composeEdit(s)
			}
		}
	}
	if edit < 0 {
		return res, fmt.Errorf("team %q channel %q has no writable composer", opened.Name, entry.Chat.Name)
	}
	if err := c.UIA.SetValue(s.Token, edit, text); err != nil {
		return res, fmt.Errorf("type team message: %w", err)
	}
	time.Sleep(300 * time.Millisecond)
	s, err = c.snapshot()
	if err != nil {
		return res, err
	}
	send := sendButton(s)
	if send < 0 {
		return res, errors.New("Teams did not enable the channel Send button")
	}
	sent := false
	if err := c.clickTeamElement(s, send, func() bool {
		fresh, e := c.snapshot()
		if e != nil {
			return false
		}
		if i := composeEdit(fresh); i >= 0 {
			v, _ := c.UIA.Value(fresh.Token, i)
			sent = v == ""
		}
		return sent
	}); err != nil {
		return res, fmt.Errorf("send team message: %w", err)
	}
	if sent {
		res.Action, res.Sent = "sent", true
		return res, nil
	}
	return res, errors.New("Teams did not confirm that the channel message was sent")
}

func findTeamCardFromPublic(cards []Team, name string) (Team, error) {
	internal := make([]teamCard, 0, len(cards))
	for _, t := range cards {
		internal = append(internal, teamCard{Team: t})
	}
	card, err := findTeamCard(internal, name)
	return card.Team, err
}

// EmailTeam resolves an owned team's email address. Confirmation opens a mailto
// draft in the configured mail client; it never sends the email automatically.
func (c *Client) EmailTeam(name, subject, body string, confirm bool) (TeamEmailResult, error) {
	dir, err := c.Teams("owned")
	if err != nil {
		return TeamEmailResult{}, err
	}
	team, err := findTeamCardFromPublic(dir.Teams, name)
	if err != nil {
		return TeamEmailResult{}, err
	}
	res := TeamEmailResult{Team: team.Name, Subject: subject, Body: body}
	restoreWindow := c.keepMinimizedForAutomation()
	defer restoreWindow()
	state, err := c.PrepareInteraction()
	if err != nil {
		return res, err
	}
	initial := teamPage{}
	if s, e := c.snapshot(); e == nil {
		initial, _ = parseTeamPage(s)
	}
	defer c.restoreTeamNavigation(state, initial)
	_, p, err := c.selectTeamFilter("owned")
	if err != nil {
		return res, err
	}
	card, err := findTeamCard(p.Cards, team.Name)
	if err != nil {
		return res, err
	}
	if card.OptionIndex < 0 {
		return res, errors.New("team More Options is unavailable")
	}
	s, err := c.snapshot()
	if err != nil {
		return res, err
	}
	findEmailAction := func(snapshot uia.Snapshot) int {
		for i, e := range snapshot.Elements {
			name := strings.ToLower(strings.TrimSpace(e.Name))
			if (e.Type == "menuitem" || e.Type == "button" || strings.Contains(e.Type, "control")) &&
				(strings.Contains(name, "get email address") || strings.Contains(name, "email address")) {
				return i
			}
		}
		return -1
	}
	if err := c.clickTeamElement(s, card.OptionIndex, func() bool {
		fresh, e := c.snapshot()
		return e == nil && findEmailAction(fresh) >= 0
	}); err != nil {
		return res, fmt.Errorf("open team options: %w", err)
	}
	time.Sleep(500 * time.Millisecond)
	s, err = c.snapshot()
	if err != nil {
		return res, err
	}
	getEmail := findEmailAction(s)
	render := c.renderWindow()
	if getEmail < 0 {
		if render != 0 {
			_ = w32.SendKeyBackground(render, w32.VK_ESCAPE, false)
		}
		return res, errors.New("team email is unavailable or disabled for this team")
	}
	_ = c.clickTeamElement(s, getEmail, func() bool {
		fresh, e := c.snapshot()
		return e == nil && teamEmailInElements(fresh) != ""
	})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(250 * time.Millisecond)
		s, err = c.snapshot()
		if err == nil {
			if res.Email = teamEmailInElements(s); res.Email != "" {
				break
			}
		}
	}
	if render != 0 {
		_ = w32.SendKeyBackground(render, w32.VK_ESCAPE, false)
	}
	if res.Email == "" {
		return res, errors.New("Teams did not expose the team email address")
	}
	if !confirm {
		res.Action = "needs_confirmation"
		res.Preview = "open an email draft to " + res.Email
		return res, nil
	}
	u := "mailto:" + res.Email + "?subject=" + url.QueryEscape(subject) + "&body=" + url.QueryEscape(body)
	if err := exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", u).Start(); err != nil {
		return res, fmt.Errorf("open email draft: %w", err)
	}
	res.Action = "draft_opened"
	res.Preview = "the configured mail client opened a draft; send it there after review"
	return res, nil
}

func createDialog(s uia.Snapshot) bool {
	for _, e := range s.Elements {
		if e.Type == "text" && strings.EqualFold(strings.TrimSpace(e.Name), "Create a team") {
			return true
		}
	}
	return false
}

func namedEdit(s uia.Snapshot, name string) int {
	for i, e := range s.Elements {
		if e.Type == "edit" && strings.EqualFold(strings.TrimSpace(e.Name), name) &&
			!e.Disabled {
			return i
		}
	}
	return -1
}

func namedButton(s uia.Snapshot, name string) int {
	for i, e := range s.Elements {
		if e.Type == "button" && strings.EqualFold(strings.TrimSpace(e.Name), name) &&
			!e.Offscreen && !e.Disabled {
			return i
		}
	}
	return -1
}

func addMembersDialog(s uia.Snapshot, teamName string) bool {
	want := "Add members to " + teamName
	for _, e := range s.Elements {
		if e.Type == "text" && strings.EqualFold(strings.TrimSpace(e.Name), want) {
			return true
		}
	}
	return false
}

// CreateTeam previews or creates a team from the Teams and channels page.
// The current tenant flow supports a private team from scratch.
func (c *Client) CreateTeam(name, description, firstChannel, privacy string, confirm bool) (TeamCreateResult, error) {
	name = strings.TrimSpace(name)
	description = strings.TrimSpace(description)
	firstChannel = strings.TrimSpace(firstChannel)
	privacy = strings.ToLower(strings.TrimSpace(privacy))
	if privacy == "" {
		privacy = "private"
	}
	res := TeamCreateResult{Name: name, Description: description, Channel: firstChannel, Privacy: privacy}
	if name == "" {
		res.Required = append(res.Required, "name")
	}
	if firstChannel == "" {
		res.Required = append(res.Required, "first_channel")
	}
	if privacy != "private" {
		return res, fmt.Errorf("create team privacy %q is not supported by the current Teams dialog; use private", privacy)
	}
	if !confirm {
		res.Action = "needs_confirmation"
		return res, nil
	}
	if len(res.Required) > 0 {
		return res, fmt.Errorf("missing required create-team fields: %s", strings.Join(res.Required, ", "))
	}
	restoreWindow := c.keepMinimizedForAutomation()
	defer restoreWindow()
	state, err := c.PrepareInteraction()
	if err != nil {
		return res, err
	}
	initial := teamPage{}
	if s, e := c.snapshot(); e == nil {
		initial, _ = parseTeamPage(s)
	}
	defer c.restoreTeamNavigation(state, initial)
	s, _, err := c.openTeamDirectory()
	if err != nil {
		return res, err
	}
	create := namedButton(s, "Create team")
	if create < 0 {
		return res, errors.New("Create team is unavailable for this signed-in account")
	}
	if err := c.clickTeamElement(s, create, func() bool {
		fresh, e := c.snapshot()
		return e == nil && createDialog(fresh)
	}); err != nil {
		return res, fmt.Errorf("open Create team dialog: %w", err)
	}
	s, err = c.snapshot()
	if err != nil {
		return res, err
	}
	nameEdit, descriptionEdit, channelEdit := namedEdit(s, "Team name"), namedEdit(s, "Description"), namedEdit(s, "First channel name")
	if nameEdit < 0 || descriptionEdit < 0 || channelEdit < 0 {
		return res, errors.New("Create team dialog does not expose the expected Team name, Description and First channel name fields")
	}
	if err := c.UIA.SetValue(s.Token, nameEdit, name); err != nil {
		return res, fmt.Errorf("set team name: %w", err)
	}
	if err := c.UIA.SetValue(s.Token, descriptionEdit, description); err != nil {
		return res, fmt.Errorf("set team description: %w", err)
	}
	if err := c.UIA.SetValue(s.Token, channelEdit, firstChannel); err != nil {
		return res, fmt.Errorf("set first channel name: %w", err)
	}
	time.Sleep(300 * time.Millisecond)
	s, err = c.snapshot()
	if err != nil {
		return res, err
	}
	create = namedButton(s, "Create")
	if create < 0 {
		return res, errors.New("Create team form is incomplete or the Create button is unavailable")
	}
	if err := c.clickTeamElement(s, create, func() bool {
		fresh, e := c.snapshot()
		return e == nil && (!createDialog(fresh) || addMembersDialog(fresh, name))
	}); err != nil {
		return res, fmt.Errorf("create team %q: %w", name, err)
	}
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(300 * time.Millisecond)
		s, err = c.snapshot()
		if err != nil {
			continue
		}
		if !addMembersDialog(s, name) {
			if !createDialog(s) {
				break
			}
			continue
		}
		skip := namedButton(s, "Skip")
		if skip < 0 {
			return res, errors.New("new team reached Add members, but Skip is unavailable")
		}
		if err := c.clickTeamElement(s, skip, func() bool {
			fresh, e := c.snapshot()
			return e == nil && !addMembersDialog(fresh, name)
		}); err != nil {
			return res, fmt.Errorf("skip adding members to team %q: %w", name, err)
		}
		break
	}
	deadline = time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(500 * time.Millisecond)
		_, p, err := c.openTeamDirectory()
		if err != nil {
			continue
		}
		_, p, err = c.selectTeamFilter("owned")
		if err != nil {
			continue
		}
		for _, card := range p.Cards {
			if strings.EqualFold(card.Name, name) {
				_, channels, _, _, channelsErr := c.openTeam(name)
				if channelsErr != nil {
					return res, fmt.Errorf("team %q was created, but its first channel could not be verified: %w", name, channelsErr)
				}
				found := false
				for _, ch := range channels {
					if strings.EqualFold(ch.Chat.Name, firstChannel) {
						found = true
						break
					}
				}
				if !found {
					return res, fmt.Errorf("team %q was created, but first channel %q is unavailable", name, firstChannel)
				}
				res.Action, res.Created = "created", true
				return res, nil
			}
		}
	}
	return res, errors.New("Teams closed the create dialog, but the new team did not appear in Teams you own")
}
