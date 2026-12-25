package tui

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/kvkenyon/slack-rex/internal/rpc"
	"github.com/kvkenyon/slack-rex/internal/store"
)

type moveDestination struct{ id, label string }
type movePicker struct {
	layoutTeam string
	channel    store.Channel
	selecting  bool
	selected   []string
	workspace  string
	choices    []moveDestination
	index      int
}

func (m *Model) moveLayoutTeam(team string) string {
	if primary := m.sidebarAliases[team]; primary != "" {
		return primary
	}
	return team
}

func (m *Model) openMove(ch *store.Channel, bulk bool) tea.Cmd {
	if ch == nil {
		return nil
	}
	team := m.moveLayoutTeam(ch.TeamID)
	if _, ok := m.sections[team]; !ok {
		return m.setStatus("No section layout available for this workspace")
	}
	picker := movePicker{layoutTeam: team, channel: *ch, workspace: team, selected: []string{ch.ID}, selecting: bulk}
	for _, ws := range m.workspaces {
		if ws.TeamID == team && ws.TeamName != "" {
			picker.workspace = ws.TeamName + " (" + team + ")"
		}
	}
	if !bulk {
		m.move = picker
		return m.chooseDestination()
	}
	picker.choices = []moveDestination{{ch.ID, ch.DisplayName}}
	for _, c := range m.channels {
		if c.TeamID == ch.TeamID && c.ID != ch.ID {
			picker.choices = append(picker.choices, moveDestination{c.ID, c.DisplayName})
		}
	}
	m.move = picker
	m.modal = modalMove
	return nil
}

func (p *movePicker) toggle(i int) {
	p.index = i
	id := p.choices[i].id
	if j := slices.Index(p.selected, id); j >= 0 {
		p.selected = slices.Delete(p.selected, j, j+1)
	} else {
		p.selected = append(p.selected, id)
	}
}

func (m *Model) chooseDestination() tea.Cmd {
	picker := m.move
	if len(picker.selected) == 0 {
		return nil
	}
	picker.selecting = false
	picker.index = 0
	picker.choices = nil
	ch := picker.channel
	if picker.selected[0] != ch.ID {
		for _, c := range m.channels {
			if c.TeamID == ch.TeamID && c.ID == picker.selected[0] {
				ch = c
				picker.channel = c
				break
			}
		}
	}
	layout := m.sections[picker.layoutTeam]

	assigned := false
	for _, s := range layout.Sections {
		if s.Type != "standard" && s.Type != "stars" {
			continue
		}
		count := 0
		for _, id := range picker.selected {
			if slices.Contains(s.ChannelIDs, id) {
				count++
				assigned = true
			}
		}
		if count == len(picker.selected) {
			continue
		}
		label := "Custom · " + s.Name
		if s.Type == "stars" {
			label = "Starred"
		}
		picker.choices = append(picker.choices, moveDestination{s.ID, label})
	}
	if assigned {
		label := "Channels"
		switch {
		case len(picker.selected) > 1:
			label = "Default homes"
		case m.isAppDM(ch):
			label = "Apps"
		case ch.Kind == "dm" || ch.Kind == "mpim":
			label = "Direct messages"
		}
		picker.choices = append(picker.choices, moveDestination{"", label})
	}
	if len(picker.choices) == 0 {
		m.modal = modalNone
		return m.setStatus("No other sections available")
	}
	m.move = picker
	m.modal = modalMove
	return nil
}

func (m *Model) renderMove() (string, []clickRect) {
	p := m.move
	width := max(1, min(64, m.width-8))
	line := func(s string) string {
		return ansi.Truncate(sectionLabel(s), width, "…")
	}
	title := "Move " + p.channel.DisplayName
	hint := "↑/↓ or wheel · Enter or click to move · Esc to cancel"
	if p.selecting {
		title = fmt.Sprintf("Select conversations (%d selected)", len(p.selected))
		hint = "Space or click to toggle · Enter to continue · Esc to cancel"
	} else if len(p.selected) > 1 {
		title = fmt.Sprintf("Move %d conversations", len(p.selected))
	}
	lines := []string{m.styles.header.Render(line(title)), line("Workspace " + p.workspace), ""}
	var hits []clickRect
	n := max(1, m.height-10)
	start := max(0, p.index-n+1)
	for i := start; i < min(start+n, len(p.choices)); i++ {
		label := p.choices[i].label
		if p.selecting {
			if slices.Contains(p.selected, p.choices[i].id) {
				label = "[x] " + label
			} else {
				label = "[ ] " + label
			}
		}
		label = line(label)
		if i == p.index {
			label = m.styles.itemActive.Render("▸ " + label)
		} else {
			label = "  " + label
		}
		y := len(lines)
		hits = append(hits, clickRect{x1: 0, y1: y, x2: width + 2, y2: y + 1, idx: i})
		lines = append(lines, label)
	}
	lines = append(lines, "", line(hint))
	return strings.Join(lines, "\n"), hits
}

type moveResult struct {
	layoutTeam string
	channel    store.Channel
	count      int
	refreshed  bool
	layout     rpc.SectionLayout
	err        error
}

func (p *movePicker) step(delta int) {
	p.index = max(0, min(p.index+delta, len(p.choices)-1))
}

func (m *Model) submitMove(i int) tea.Cmd {
	m.modal = modalNone
	ch := m.move.channel
	dest := m.move.choices[i]
	team := m.move.layoutTeam
	layout, ok := m.sections[team]
	if !ok || m.moveLayoutTeam(ch.TeamID) != team || (dest.id != "" && !slices.ContainsFunc(layout.Sections, func(s store.Section) bool { return s.ID == dest.id && (s.Type == "standard" || s.Type == "stars") })) {
		return m.setStatus("Destination unavailable in this workspace")
	}
	known := make(map[string]store.Channel)
	for _, c := range m.channels {
		if c.TeamID == ch.TeamID {
			known[c.ID] = c
		}
	}
	for _, id := range m.move.selected {
		if _, ok := known[id]; !ok {
			return m.setStatus("Selection unavailable in this workspace")
		}
	}
	ch = known[m.move.selected[0]]
	params := rpc.SectionEditParams{TeamID: team, Action: "move", SectionID: dest.id, ChannelIDs: slices.Clone(m.move.selected)}
	if ch.TeamID != team {
		params.SourceTeamID = ch.TeamID
	}
	client, ctx := m.client, m.ctx
	if client == nil {
		return m.setError("Section move unavailable without a daemon")
	}
	return func() tea.Msg {
		result := moveResult{layoutTeam: team, channel: ch, count: len(params.ChannelIDs)}
		result.err = client.Call(ctx, "section_edit", params, &result.layout)
		if result.err != nil && ctx.Err() == nil {
			// The daemon reconciles partial writes before replying. Read that layout once, without replaying edits.
			var layouts map[string]rpc.SectionLayout
			if client.Call(ctx, "sections", rpc.SectionsParams{TeamID: team}, &layouts) == nil {
				result.layout, result.refreshed = layouts[team]
			}
		}
		return result
	}
}

func (m *Model) finishMove(result moveResult) tea.Cmd {
	ch := result.channel
	visible := m.activeTeam == "" || m.activeTeam == result.layoutTeam
	if visible && (result.err == nil || result.refreshed) {
		if m.sections == nil {
			m.sections = make(map[string]rpc.SectionLayout)
		}
		m.sections[result.layoutTeam] = result.layout
	}
	if result.err != nil {
		if visible && result.refreshed {
			m.rebuildSidebarRows()
		}
		return m.setStatus("Move failed: " + result.err.Error())
	}
	if !visible {
		return nil
	}
	m.moved = &ch
	m.unreadsOnly = false
	m.sidebarFilter.SetValue("")
	m.sidebarFiltering = false
	m.sidebarFilter.Blur()
	find := func() int {
		return slices.IndexFunc(m.sidebarRows, func(row sidebarRow) bool {
			return row.channel != nil && row.channel.TeamID == ch.TeamID && row.channel.ID == ch.ID
		})
	}
	m.buildSidebarRows(true)
	m.expandDestination(result.layoutTeam, find())
	m.rebuildSidebarRows()
	m.focusSidebarRow(find())
	if result.count > 1 {
		return m.setStatus(fmt.Sprintf("%d conversations moved", result.count))
	}
	return m.setStatus("Conversation moved")
}
