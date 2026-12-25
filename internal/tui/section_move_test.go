package tui

import (
	"encoding/json"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/kvkenyon/slack-rex/internal/rpc"
	"github.com/kvkenyon/slack-rex/internal/store"
)

func moveFixture() bootstrapMsg {
	msg := navigationFixture()
	layout := msg.sections["TA"]
	layout.Editable = true
	layout.Sections = append(layout.Sections, store.Section{Type: "stars", ID: "SA"})
	msg.sections["TA"] = layout
	msg.sections["TB"] = rpc.SectionLayout{Editable: true, Sections: []store.Section{{Type: "standard", ID: "SB", Name: "Foreign"}}}
	return msg
}

func TestMovePickerCancel(t *testing.T) {
	m := navigationModel("", moveFixture())
	before := ansi.Strip(m.View().Content)
	m.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
	view := ansi.Strip(m.View().Content)
	for _, want := range []string{"Move general", "Workspace TA", "Empty", "Starred", "Channels"} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q\n%s", want, view)
		}
	}
	if strings.Contains(view, "Custom · Foreign") {
		t.Fatal(view)
	}
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if cmd != nil || ansi.Strip(m.View().Content) != before {
		t.Fatal("cancel changed sidebar")
	}
}

func TestMoveConversation(t *testing.T) {
	layout := moveFixture().sections["TA"]
	layout.Sections[0].ChannelIDs = []string{"C2"}
	layout.Sections[1].ChannelIDs = []string{"C1"}
	raw, _ := json.Marshal(layout)
	m, calls := sectionModel(rpc.Response{OK: true, Result: raw})
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	msg := moveFixture()
	msg.unreadThreads = []store.UnreadThread{{TeamID: "TA", ChannelID: "C1", ChannelName: "general", ThreadTS: "2", RootText: "chosen", UnreadCount: 1}}
	msg.drafts = []store.Draft{{TeamID: "TA", ChannelID: "C1", ThreadTS: "2", Text: "pending draft"}}
	m.Update(msg)
	clickSidebarLabel(t, m, "general · chosen")
	m.Update(threadLoadedMsg{channel: msg.channels[0], threadTS: "2", messages: []store.Message{{TS: "3", Text: "visible reply"}}})
	clickSidebarLabel(t, m, "▾ Empty")
	m.Update(tea.KeyPressMsg{Code: 'k', Text: "k"})

	m.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("move request missing")
	}
	m.Update(cmd())
	select {
	case req := <-calls:
		var p rpc.SectionEditParams
		if json.Unmarshal(req.Params, &p) != nil || req.Method != "section_edit" || p.TeamID != "TA" || p.Action != "move" || p.SectionID != "S2" || strings.Join(p.ChannelIDs, ",") != "C1" {
			t.Fatal(req.Method, p)
		}
	default:
		t.Fatal("no RPC")
	}
	for i := 0; i < 2; i++ {
		view := ansi.Strip(m.View().Content)
		if !strings.Contains(view, "pending draft") || !strings.Contains(view, "visible reply") || !strings.Contains(view, "▾ Empty") || strings.Count(view, "• general") != 1 {
			t.Fatal(view)
		}
		refreshed := moveFixture()
		refreshed.sections["TA"] = layout
		m.Update(refreshed)
	}
}

func TestMoveRejectsDestinationNowOnlyInAnotherWorkspace(t *testing.T) {
	msg := moveFixture()
	m := navigationModel("", msg)
	clickSidebarLabel(t, m, "other")
	click := func(label string, button tea.MouseButton) {
		t.Helper()
		for y, line := range strings.Split(ansi.Strip(m.View().Content), "\n") {
			if x := strings.Index(line, label); x >= 0 {
				m.Update(tea.MouseClickMsg{Button: button, X: ansi.StringWidth(line[:x]), Y: y})
				return
			}
		}
		t.Fatalf("missing %q", label)
	}
	click("general", tea.MouseRight)
	layout := msg.sections["TA"]
	removed := layout.Sections[1]
	layout.Sections = layout.Sections[:1]
	msg.sections["TA"] = layout
	msg.sections["TB"] = rpc.SectionLayout{Editable: true, Sections: []store.Section{removed}}
	m.Update(msg)
	click("Custom · Empty", tea.MouseLeft)
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "Destination unavailable") || !strings.Contains(view, "other topic") {
		t.Fatal(view)
	}
}

func TestMoveFromCombinedLogin(t *testing.T) {
	msg := moveFixture()
	msg.status.Workspaces = []rpc.WorkspaceStatus{{TeamID: "E1", TeamName: "Test", UserID: "U"}, {TeamID: "T1", TeamName: "Test", UserID: "U"}}
	msg.channels = []store.Channel{{TeamID: "E1", ID: "C1", DisplayName: "shared"}, {TeamID: "T1", ID: "C1", DisplayName: "shared"}, {TeamID: "T1", ID: "C2", DisplayName: "unique"}}
	layout := rpc.SectionLayout{Sections: []store.Section{{ID: "S", Type: "standard", Name: "Projects"}}}
	msg.sections = map[string]rpc.SectionLayout{"E1": layout}
	after := rpc.SectionLayout{Sections: []store.Section{{ID: "S", Type: "standard", Name: "Projects", ChannelIDs: []string{"C2"}}}}
	raw, _ := json.Marshal(after)
	m, calls := sectionModel(rpc.Response{OK: true, Result: raw})
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m.Update(msg)
	for i, r := range m.sidebarRows {
		if r.channel != nil && r.channel.ID == "C2" {
			m.focusSidebarRow(i)
			break
		}
	}
	m.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
	if m.modal != modalMove || len(calls) != 0 {
		t.Fatal("expected local picker")
	}
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("missing move")
	}
	m.Update(cmd())
	var p rpc.SectionEditParams
	if len(calls) != 1 || json.Unmarshal((<-calls).Params, &p) != nil || p.TeamID != "E1" || p.SourceTeamID != "T1" || p.SectionID != "S" || len(p.ChannelIDs) != 1 || p.ChannelIDs[0] != "C2" {
		t.Fatal(p)
	}
	if len(m.sections["E1"].Sections[0].ChannelIDs) != 1 || m.moved == nil || m.moved.TeamID != "T1" {
		t.Fatal("lost source login or layout")
	}
}
