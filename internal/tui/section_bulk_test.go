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

func selectBulk(t *testing.T, m *Model) {
	t.Helper()
	m.Update(tea.KeyPressMsg{Code: 'X', Text: "X"})
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "[x] general") || !strings.Contains(view, "[ ] quiet") || strings.Contains(view, "[ ] other") {
		t.Fatal(view)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m.Update(tea.KeyPressMsg{Code: tea.KeySpace})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	view = ansi.Strip(m.View().Content)
	if !strings.Contains(view, "Move 2 conversations") || !strings.Contains(view, "Workspace TA") || strings.Contains(view, "Custom · Foreign") {
		t.Fatal(view)
	}
}

func TestBulkCancel(t *testing.T) {
	m := navigationModel("", moveFixture())
	before := ansi.Strip(m.View().Content)
	selectBulk(t, m)
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if cmd != nil || ansi.Strip(m.View().Content) != before {
		t.Fatal("cancel changed sidebar")
	}
}

func TestBulkRejectsForeignSelectionAfterRefresh(t *testing.T) {
	msg := moveFixture()
	m := navigationModel("", msg)
	selectBulk(t, m)
	msg.channels[1].TeamID = "TB"
	m.Update(msg)
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "Selection unavailable") {
		t.Fatal(view)
	}
}

func TestBulkPartialMove(t *testing.T) {
	after := moveFixture().sections["TA"]
	after.Sections[0].ChannelIDs = []string{"C2"}
	after.Sections[1].ChannelIDs = []string{"C1"}
	raw, _ := json.Marshal(map[string]rpc.SectionLayout{"TA": after})
	m, calls := sectionModel(rpc.Response{Error: "move unconfirmed for C2"}, rpc.Response{OK: true, Result: raw})
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	msg := moveFixture()
	msg.drafts = []store.Draft{{TeamID: "TA", ChannelID: "C1", Text: "pending draft"}}
	m.Update(msg)
	selectBulk(t, m)
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("missing move")
	}
	m.Update(cmd())
	if len(calls) != 2 {
		t.Fatalf("expected one move then one refresh, got %d requests", len(calls))
	}
	edit, read := <-calls, <-calls
	var params rpc.SectionEditParams
	if edit.Method != "section_edit" || json.Unmarshal(edit.Params, &params) != nil || params.TeamID != "TA" || params.SectionID != "S2" || strings.Join(params.ChannelIDs, ",") != "C1,C2" || read.Method != "sections" {
		t.Fatal(edit.Method, params, read.Method)
	}
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "move unconfirmed for C2") || !strings.Contains(view, "pending draft") || !strings.Contains(view, "▾ Empty") || strings.Index(view, "▸ general") < strings.Index(view, "▾ Empty") {
		t.Fatal(view)
	}
}
