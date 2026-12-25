//go:build windows

package teams

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"goui/internal/uia"
	"goui/internal/w32"
)

var (
	teamPeopleCount  = regexp.MustCompile(`\b(\d+)\s+people\b`)
	teamChannelCount = regexp.MustCompile(`\b(\d+)\s+channels?\b`)
	teamEmailAddress = regexp.MustCompile(`[A-Z0-9._%+\-]+@[A-Z0-9.\-]+\.[A-Z]{2,}`)
)

type teamCard struct {
	Team
	CardIndex   int
	OpenIndex   int
	OptionIndex int
}

type teamPage struct {
	Filter        string
	FilterIndex   int
	FilterOptions map[string]int
	Cards         []teamCard
}

func parseTeamCard(s string) (Team, bool) {
	const open = ", Go to Manage channels"
	const options = ", More Options"
	s = strings.TrimSpace(s)
	i := strings.Index(s, open)
	if !strings.HasPrefix(s, "Team ") || i < len("Team ") {
		return Team{}, false
	}
	name := strings.TrimSpace(s[len("Team "):i])
	tail := strings.TrimSpace(strings.TrimPrefix(s[i+len(open):], " "))
	marker := " Team " + name + options
	j := strings.LastIndex(tail, marker)
	if j < 0 {
		return Team{}, false
	}
	after := strings.TrimSpace(tail[j+len(marker):])
	meta := strings.TrimSpace(tail[:j])
	t := Team{Name: name, Owned: strings.Contains(strings.ToLower(after), "owner")}
	switch {
	case strings.HasPrefix(meta, "Private "):
		t.Privacy = "private"
		meta = strings.TrimSpace(strings.TrimPrefix(meta, "Private "))
	case strings.HasPrefix(meta, "Public "):
		t.Privacy = "public"
		meta = strings.TrimSpace(strings.TrimPrefix(meta, "Public "))
	}
	if m := teamPeopleCount.FindStringSubmatch(meta); m != nil {
		t.Members, _ = strconv.Atoi(m[1])
	}
	if m := teamChannelCount.FindStringSubmatch(meta); m != nil {
		t.Channels, _ = strconv.Atoi(m[1])
	}
	meta = teamPeopleCount.ReplaceAllString(meta, "")
	meta = teamChannelCount.ReplaceAllString(meta, "")
	t.Description = strings.TrimSpace(meta)
	return t, true
}

func parseTeamPage(s uia.Snapshot) (teamPage, bool) {
	p := teamPage{FilterOptions: map[string]int{}}
	active := false
	for i, e := range s.Elements {
		if e.Offscreen || e.Disabled {
			continue
		}
		switch {
		case e.Type == "text" && strings.TrimSpace(e.Name) == "Your teams and channels":
			active = true
		case e.Type == "button" && (e.Name == "All" || e.Name == "All, Selected"):
			p.FilterOptions["all"] = i
			if strings.HasSuffix(e.Name, "Selected") {
				p.Filter, p.FilterIndex = "all", i
			}
		case e.Type == "button" && strings.HasPrefix(e.Name, "Teams you own"):
			p.FilterOptions["owned"] = i
			if strings.HasSuffix(e.Name, "Selected") {
				p.Filter, p.FilterIndex = "owned", i
			}
		}
	}
	for i, e := range s.Elements {
		if e.Offscreen || e.Disabled || e.Type != "control(50029)" {
			continue
		}
		t, ok := parseTeamCard(e.Name)
		if !ok {
			continue
		}
		card := teamCard{Team: t, CardIndex: i, OpenIndex: -1, OptionIndex: -1}
		openName := "Team " + t.Name + ", Go to Manage channels"
		optionName := "Team " + t.Name + ", More Options"
		for j, child := range s.Elements {
			if child.Offscreen || child.Disabled || child.Type != "button" {
				continue
			}
			switch child.Name {
			case openName:
				card.OpenIndex = j
			case optionName:
				card.OptionIndex = j
			}
		}
		duplicate := false
		for _, prior := range p.Cards {
			if strings.EqualFold(prior.Name, card.Name) {
				duplicate = true
				break
			}
		}
		if !duplicate {
			p.Cards = append(p.Cards, card)
		}
	}
	return p, active
}

func normalizeTeamFilter(filter string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(filter)) {
	case "", "all":
		return "all", nil
	case "owned", "owner", "teams you own":
		return "owned", nil
	default:
		return "", fmt.Errorf("team filter must be all or owned, got %q", filter)
	}
}

func findTeamCard(cards []teamCard, name string) (teamCard, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return teamCard{}, errors.New("team name is required")
	}
	var exact []teamCard
	for _, card := range cards {
		if strings.EqualFold(card.Name, name) {
			exact = append(exact, card)
		}
	}
	if len(exact) == 1 {
		return exact[0], nil
	}
	if len(exact) > 1 {
		return teamCard{}, fmt.Errorf("team %q is ambiguous; pass a more specific exact name", name)
	}
	lower := strings.ToLower(name)
	var partial []teamCard
	for _, card := range cards {
		if strings.Contains(strings.ToLower(card.Name), lower) {
			partial = append(partial, card)
		}
	}
	if len(partial) == 1 {
		return partial[0], nil
	}
	if len(partial) > 1 {
		return teamCard{}, fmt.Errorf("team %q is ambiguous (%d matches); use the full name", name, len(partial))
	}
	return teamCard{}, fmt.Errorf("team %q not found in the Teams and channels directory", name)
}

func (c *Client) waitTeamPage(timeout time.Duration) (uia.Snapshot, teamPage, error) {
	deadline := time.Now().Add(timeout)
	var last uia.Snapshot
	var lastErr error
	for {
		s, err := c.snapshot()
		if err != nil {
			lastErr = err
		} else {
			last = s
			if p, ok := parseTeamPage(s); ok {
				return s, p, nil
			}
		}
		if time.Now().After(deadline) {
			if lastErr != nil && len(last.Elements) == 0 {
				return uia.Snapshot{}, teamPage{}, lastErr
			}
			return last, teamPage{}, errors.New("Teams and channels directory did not open")
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func (c *Client) selectTeamFilter(want string) (uia.Snapshot, teamPage, error) {
	want, err := normalizeTeamFilter(want)
	if err != nil {
		return uia.Snapshot{}, teamPage{}, err
	}
	s, p, err := c.waitTeamPage(5 * time.Second)
	if err != nil {
		return s, p, err
	}
	if p.Filter == want {
		return s, p, nil
	}
	idx, ok := p.FilterOptions[want]
	if !ok {
		return s, p, fmt.Errorf("Teams directory has no %q filter", want)
	}
	if err := c.clickTeamElement(s, idx, func() bool {
		fresh, e := c.snapshot()
		if e != nil {
			return false
		}
		next, ok := parseTeamPage(fresh)
		return ok && next.Filter == want
	}); err != nil {
		return s, p, fmt.Errorf("select team filter %q: %w", want, err)
	}
	deadline := time.Now().Add(8 * time.Second)
	for {
		s, p, err = c.waitTeamPage(time.Second)
		if err != nil {
			return s, p, err
		}
		if p.Filter == want {
			return s, p, nil
		}
		if time.Now().After(deadline) {
			return s, p, fmt.Errorf("team filter %q did not become selected", want)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func (c *Client) openTeamDirectory() (uia.Snapshot, teamPage, error) {
	s, err := c.snapshot()
	if err != nil {
		return s, teamPage{}, err
	}
	if p, ok := parseTeamPage(s); ok {
		return s, p, nil
	}
	s, restoreSections := c.expandSections(s)
	defer restoreSections()
	for i, e := range s.Elements {
		if e.Type == "treeitem" && strings.EqualFold(strings.TrimSpace(e.Name), "See all your teams") {
			target := i
			if err := c.clickTeamElement(s, target, func() bool {
				fresh, e := c.snapshot()
				if e != nil {
					return false
				}
				_, ok := parseTeamPage(fresh)
				return ok
			}); err != nil {
				return s, teamPage{}, fmt.Errorf("open all your teams: %w", err)
			}
			return c.waitTeamPage(8 * time.Second)
		}
	}
	return s, teamPage{}, errors.New("See all your teams is unavailable; open the Teams and channels app in Teams")
}

// Teams lists cards from the Teams and channels directory without leaving the
// user's previous conversation or filter selected.
func (c *Client) Teams(filter string) (TeamDirectory, error) {
	filter, err := normalizeTeamFilter(filter)
	if err != nil {
		return TeamDirectory{}, err
	}
	restore := c.keepMinimizedForAutomation()
	defer restore()
	state, err := c.PrepareInteraction()
	if err != nil {
		return TeamDirectory{}, err
	}
	before, snapErr := c.snapshot()
	beforePage := teamPage{}
	if snapErr == nil {
		beforePage, _ = parseTeamPage(before)
	}
	if beforePage.Filter == "" {
		defer c.RestoreView(state)
	} else {
		defer func() { _, _, _ = c.selectTeamFilter(beforePage.Filter) }()
		w32.GiveBackForeground(c.HWND, uintptr(state.ForegroundHWND))
	}
	if _, _, err := c.openTeamDirectory(); err != nil {
		return TeamDirectory{}, err
	}
	_, p, err := c.selectTeamFilter(filter)
	if err != nil {
		return TeamDirectory{}, err
	}
	out := TeamDirectory{Filter: filter, Teams: make([]Team, 0, len(p.Cards))}
	for _, card := range p.Cards {
		out.Teams = append(out.Teams, card.Team)
	}
	return out, nil
}

func teamEmailInElements(s uia.Snapshot) string {
	for _, e := range s.Elements {
		if m := teamEmailAddress.FindString(strings.ToUpper(e.Name)); m != "" {
			return strings.ToLower(m)
		}
	}
	return ""
}
