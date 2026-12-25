package tui

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/kvkenyon/slack-rex/internal/rpc"
	"github.com/kvkenyon/slack-rex/internal/sectionorder"
	"github.com/kvkenyon/slack-rex/internal/store"
)

func sectionLabel(text string) string {
	return strings.Join(strings.Fields(sanitizeTerminalText(text)), " ")
}

type sectionEditor struct {
	team, workspace string
	section         store.Section
	field           rune
	saving          bool
	problem         string
	preview         []store.Section
	originalOrder   []string
}

func (m *Model) openSectionEditor(key string) tea.Cmd {
	if m.sectionEditor.saving {
		return m.setError("Section save in progress")
	}
	if m.unreadsOnly {
		return m.setError("Switch to All to edit sections")
	}
	e := sectionEditor{team: m.activeTeam}
	team, customID := parseSidebarKey(key)
	if team != "" {
		e.team = team
	}
	if e.team == "" && len(m.sections) == 1 {
		for team := range m.sections {
			e.team = team
		}
	}
	if e.team == "" {
		return m.setError("Select a workspace to edit sections")
	}
	e.workspace = sectionLabel(e.team)
	for _, ws := range m.workspaces {
		if ws.TeamID == e.team && ws.TeamName != "" {
			e.workspace = sectionLabel(ws.TeamName) + " (" + e.workspace + ")"
		}
	}
	layout := m.sections[e.team]

	if customID != "" {
		for _, s := range layout.Sections {
			if s.ID == customID && s.Type == "standard" {
				e.section = s
			}
		}
	}
	m.sectionEditor = e
	m.modal = modalSectionEditor
	return nil
}

func (e sectionEditor) position(sections []store.Section) int {
	return slices.IndexFunc(sections, func(s store.Section) bool {
		return e.section.ID != "" && s.ID == e.section.ID && s.Type == "standard"
	})
}

func sectionIDs(sections []store.Section) []string {
	ids := make([]string, len(sections))
	for i, s := range sections {
		ids[i] = s.ID
	}
	return ids
}

func (e sectionEditor) moveOrder(before []store.Section, key string) []store.Section {
	sections := before
	if e.preview != nil {
		sections = e.preview
	}
	from := e.position(sections)
	to := from - 1
	if key == "j" {
		to = from + 1
	}
	if from < 0 || to < 0 || to >= len(sections) {
		return nil
	}
	ordered := slices.Clone(sections)
	ordered[from], ordered[to] = ordered[to], ordered[from]
	if _, err := sectionorder.Plan(before, ordered); err != nil {
		return nil
	}
	return ordered
}

type preferenceOption struct {
	key   rune
	value string
}

func (e sectionEditor) options() []preferenceOption {
	switch e.field {
	case 's':
		return []preferenceOption{{'a', "alphabetical"}, {'r', "recent"}, {'p', "priority"}}
	case 'f':
		return []preferenceOption{{'a', "all"}, {'c', "active"}, {'u', "unread"}, {'m', "mentions"}}
	}
	return nil
}

func (m *Model) sectionEditorKey(msg tea.KeyPressMsg) tea.Cmd {
	e := &m.sectionEditor
	if !m.sections[e.team].Editable {
		return nil
	}
	if e.field == 0 {
		sections := m.sections[e.team].Sections
		key := msg.String()
		if e.preview != nil {
			if !slices.Equal(e.originalOrder, sectionIDs(sections)) {
				e.problem = "Section order changed. Cancel and reopen the menu."
				return nil
			}
			switch key {
			case "enter":
				order := sectionIDs(e.preview)
				if slices.Equal(order, e.originalOrder) {
					m.modal = modalNone
					return nil
				}
				return m.submitSectionEdit(rpc.SectionEditParams{
					TeamID: e.team, Action: "reorder", Order: order, ExpectedOrder: e.originalOrder,
				})
			case "k", "j":
			default:
				return nil
			}
		}
		switch key {
		case "d", "s", "f":
			if e.section.ID == "" {
				return nil
			}
		case "k", "j":
			if next := e.moveOrder(sections, key); next != nil {
				if e.preview == nil {
					e.originalOrder = sectionIDs(sections)
				}
				e.preview = next
				e.problem = ""
			}
			return nil
		case "r", "e":
			if e.section.ID == "" {
				return nil
			}
			if msg.String() == "r" {
				m.openModal(modalSectionEditor, "Section name")
				m.modalInput.SetValue(sanitizeTerminalText(e.section.Name))
			} else {
				m.openModal(modalSectionEditor, "Emoji name")
				m.modalInput.SetValue(sectionLabel(e.section.Emoji))
			}
		case "n":
			m.openModal(modalSectionEditor, "Section name")
		default:
			return nil
		}
		e.field = msg.Code
		return nil
	}
	if options := e.options(); options != nil {
		for _, opt := range options {
			if msg.String() != string(opt.key) {
				continue
			}
			p := rpc.SectionEditParams{TeamID: e.team, Action: "preferences", SectionID: e.section.ID}
			if e.field == 's' {
				p.Sort = opt.value
			} else {
				p.Filter = opt.value
			}
			return m.submitSectionEdit(p)
		}
		return nil
	}
	if e.field == 'd' {
		if msg.String() != "y" {
			return nil
		}
		count := len(e.section.ChannelIDs)
		return m.submitSectionEdit(rpc.SectionEditParams{
			TeamID: e.team, Action: "delete", SectionID: e.section.ID, ConfirmCount: &count,
		})
	}
	if msg.String() == "enter" {
		value := strings.TrimSpace(m.modalInput.Value())
		if e.field == 'e' {
			emoji := strings.Trim(value, ":")
			if emoji == "" && (e.section.Emoji == "" || value != "") {
				e.problem = "Emoji name required"
				return nil
			}
			if strings.ContainsAny(emoji, " :\t\n") {
				e.problem = "Enter a single emoji name"
				return nil
			}
			return m.submitSectionEdit(rpc.SectionEditParams{TeamID: e.team, Action: "update", SectionID: e.section.ID, Emoji: &emoji})
		}
		if value == "" {
			e.problem = "Name required"
			return nil
		}
		p := rpc.SectionEditParams{TeamID: e.team, Action: "create", Name: value}
		if e.field == 'r' {
			p.Action = "update"
			p.SectionID = e.section.ID
		}
		return m.submitSectionEdit(p)
	}
	var cmd tea.Cmd
	m.modalInput, cmd = m.modalInput.Update(msg)
	return cmd
}

func preferenceLabel(value string) string {
	if value == "" {
		return ""
	}
	return " (" + sectionLabel(value) + ")"
}

func (m *Model) renderSectionEditor() (string, []clickRect) {
	e := m.sectionEditor
	lines := []string{m.styles.header.Render("Sections · " + e.workspace)}
	var hits []clickRect
	action := func(key rune, label string) {
		y := len(lines)
		hits = append(hits, clickRect{y1: y, y2: y + 1, x2: len(label), idx: int(key)})
		lines = append(lines, label)
	}
	moveActions := func(keepRows bool) {
		for _, key := range "kj" {
			if e.moveOrder(m.sections[e.team].Sections, string(key)) != nil {
				if key == 'k' {
					action(key, "k  Move up")
				} else {
					action(key, "j  Move down")
				}
			} else if keepRows {
				// Keep the click targets stationary when a move reaches a boundary.
				lines = append(lines, "")
			}
		}
	}
	switch {
	case !m.sections[e.team].Editable:
		lines = append(lines, "Sections are read-only offline or unavailable")
	case e.preview != nil:
		pos, n := e.position(e.preview), len(e.preview)
		lines = append(lines, fmt.Sprintf("Move section · %d of %d", pos+1, n))
		size := min(n, max(1, min(5, m.height-12)))
		start := min(max(0, pos-size/2), n-size)
		for i := start; i < start+size; i++ {
			s := e.preview[i]
			name := sectionLabel(s.Name)
			if name == "" {
				name = strings.ToUpper(strings.ReplaceAll(sectionLabel(s.Type), "_", " "))
			}
			name = ansi.Truncate(name, max(8, min(54, m.width-16)), "…")
			if i == pos {
				lines = append(lines, m.styles.header.Render("› "+name))
			} else {
				lines = append(lines, "  "+name)
			}
		}
		if !e.saving {
			moveActions(true)
			action(tea.KeyEnter, "Enter  Save order")
		}
	case e.field == 0:
		action('n', "n  New section")
		if e.section.ID != "" {
			lines = append(lines, "", m.styles.header.Render(sectionLabel(e.section.Name)))
			action('r', "r  Rename")
			action('e', "e  Change emoji")
			action('s', "s  Sort"+preferenceLabel(e.section.Sort))
			action('f', "f  Filter"+preferenceLabel(e.section.Filter))
			moveActions(false)
			action('d', "d  Delete section")
		}
	case e.options() != nil:
		title := "Sort"
		if e.field == 'f' {
			title = "Filter"
		}
		lines = append(lines, title+" · "+sectionLabel(e.section.Name))
		for _, opt := range e.options() {
			action(opt.key, string(opt.key)+"  "+strings.ToUpper(opt.value[:1])+opt.value[1:])
		}
	case e.field == 'd':
		lines = append(lines, "Delete section "+sectionLabel(e.section.Name)+"?",
			fmt.Sprintf("Conversations (including hidden): %d", len(e.section.ChannelIDs)),
			"Conversations return to their default sections.")
		action('y', "y  Confirm deletion")
	default:
		label := "New section"
		if e.field == 'r' {
			label = "Rename section"
		} else if e.field == 'e' {
			label = "Change emoji"
			if e.section.Emoji != "" {
				label += " (leave blank to clear)"
			}
		}
		input := m.modalInput
		input.SetWidth(max(12, min(m.width-10, 60)))
		lines = append(lines, label, input.View())
		action(tea.KeyEnter, "Enter  Save")
	}
	if e.problem != "" {
		lines = append(lines, e.problem)
	}
	if !e.saving {
		action(tea.KeyEsc, "Esc  Cancel")
	}
	return strings.Join(lines, "\n"), hits
}

type sectionEditedMsg struct {
	team   string
	layout rpc.SectionLayout
	err    error
}

func (m *Model) submitSectionEdit(p rpc.SectionEditParams) tea.Cmd {
	if m.client == nil {
		m.sectionEditor.problem = "Section save unavailable without a daemon"
		return nil
	}
	m.sectionEditor.saving = true
	m.sectionEditor.problem = "Saving…"
	client, ctx := m.client, m.ctx
	return func() tea.Msg {
		result := sectionEditedMsg{team: p.TeamID}
		result.err = client.Call(ctx, "section_edit", p, &result.layout)
		return result
	}
}

func (m *Model) finishSectionEdit(msg sectionEditedMsg) tea.Cmd {
	m.sectionEditor.saving = false
	if m.modal != modalSectionEditor {
		if msg.err != nil {
			return m.setError(msg.err.Error())
		}
		return m.loadBootstrapCmd(m.activeTeam)
	}
	if msg.err != nil {
		m.sectionEditor.problem = sectionLabel(msg.err.Error())
		return nil
	}
	m.modal = modalNone
	m.modalInput.Blur()
	if m.sections == nil {
		m.sections = make(map[string]rpc.SectionLayout)
	}
	m.sections[msg.team] = msg.layout
	m.rebuildSidebarRows()
	return m.setStatus("Section saved")
}
