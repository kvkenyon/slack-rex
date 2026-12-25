package tui

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/kvkenyon/slack-rex/internal/rpc"
	"github.com/kvkenyon/slack-rex/internal/store"
)

func editorKey(m *Model, key rune) tea.Cmd {
	msg := tea.KeyPressMsg{Code: key}
	if key >= 'a' && key <= 'z' {
		msg.Text = string(key)
	}
	_, cmd := m.Update(msg)
	return cmd
}

func editorFixture() bootstrapMsg {
	msg := navigationFixture()
	layout := msg.sections["TA"]
	layout.Editable = true
	msg.sections["TA"] = layout
	msg.status.Workspaces = []rpc.WorkspaceStatus{{TeamID: "TA", TeamName: "Alpha"}}
	return msg
}

func TestSectionEditorCancel(t *testing.T) {
	m := navigationModel("", editorFixture())
	editorKey(m, 'j')
	editorKey(m, 's')
	if v := ansi.Strip(m.View().Content); !strings.Contains(v, "Alpha (TA)") || !strings.Contains(v, "Rename") {
		t.Fatal(v)
	}
	editorKey(m, 'n')
	editorKey(m, tea.KeyEnter)
	if v := ansi.Strip(m.View().Content); !strings.Contains(v, "Name required") {
		t.Fatal(v)
	}
	editorKey(m, tea.KeyEsc)
	clickSidebarLabel(t, m, "▾ Empty")
}

type sectionRPC struct {
	*rpc.Client
	calls   chan rpc.Request
	replies []rpc.Response
}

func (c *sectionRPC) Call(_ context.Context, method string, params, dst any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	if len(c.replies) == 0 {
		panic("unexpected RPC: " + method)
	}
	c.calls <- rpc.Request{Method: method, Params: raw}
	reply := c.replies[0]
	c.replies = c.replies[1:]
	if !reply.OK {
		return errors.New(reply.Error)
	}
	return json.Unmarshal(reply.Result, dst)
}

func sectionModel(replies ...rpc.Response) (*Model, <-chan rpc.Request) {
	m := NewModel(Options{SocketPath: "test"})
	calls := make(chan rpc.Request, len(replies))
	m.client = &sectionRPC{calls: calls, replies: replies}
	return m, calls
}

func editorRPC(t *testing.T, layout rpc.SectionLayout, problem string) (*Model, <-chan rpc.Request) {
	t.Helper()
	result, _ := json.Marshal(layout)
	m, requests := sectionModel(rpc.Response{OK: problem == "", Error: problem, Result: result})
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m.Update(editorFixture())
	return m, requests
}

func TestSectionEditorCreate(t *testing.T) {
	layout := editorFixture().sections["TA"]
	layout.Sections = append(layout.Sections, store.Section{ID: "S3", Type: "standard", Name: "Work"})
	m, requests := editorRPC(t, layout, "")
	editorKey(m, 's')
	editorKey(m, 'n')
	m.Update(tea.PasteMsg{Content: "Work"})
	cmd := editorKey(m, tea.KeyEnter)
	if cmd == nil {
		t.Fatal(ansi.Strip(m.View().Content))
	}
	m.Update(cmd())
	clickSidebarLabel(t, m, "▾ Work")
	req := <-requests
	if req.Method != "section_edit" || string(req.Params) != `{"team_id":"TA","action":"create","name":"Work"}` {
		t.Fatal(req.Method, string(req.Params))
	}
}

func editorClick(t *testing.T, m *Model, label string, button tea.MouseButton) tea.Cmd {
	t.Helper()
	view := ansi.Strip(m.View().Content)
	for y, line := range strings.Split(view, "\n") {
		if i := strings.Index(line, label); i >= 0 {
			_, cmd := m.Update(tea.MouseClickMsg{X: ansi.StringWidth(line[:i]) + 1, Y: y, Button: button})
			return cmd
		}
	}
	t.Fatalf("missing %s in %s", label, view)
	return nil
}

func TestSectionEditorRename(t *testing.T) {
	layout := editorFixture().sections["TA"]
	layout.Sections[0].Name = "Release"
	m, requests := editorRPC(t, layout, "")
	editorClick(t, m, "▾ Launch", tea.MouseRight)
	editorClick(t, m, "Rename", tea.MouseLeft)
	m.Update(tea.KeyPressMsg{Mod: tea.ModCtrl, Code: 'u'})
	m.Update(tea.PasteMsg{Content: "Release"})
	cmd := editorClick(t, m, "Save", tea.MouseLeft)
	if cmd == nil {
		t.Fatal(ansi.Strip(m.View().Content))
	}
	m.Update(cmd())
	clickSidebarLabel(t, m, "▾ Release")
	if v := ansi.Strip(m.View().Content); !strings.Contains(v, "▸ Release 4 @2") {
		t.Fatal(v)
	}
	req := <-requests
	if string(req.Params) != `{"team_id":"TA","action":"update","section_id":"S1","name":"Release"}` {
		t.Fatal(string(req.Params))
	}
}

func TestSectionEditorEmoji(t *testing.T) {
	for _, problem := range []string{"", "edit rejected"} {
		layout := editorFixture().sections["TA"]
		layout.Sections[0].Emoji = "rocket"
		m, requests := editorRPC(t, layout, problem)
		editorKey(m, 's')
		editorKey(m, 'e')
		editorKey(m, tea.KeyEnter)
		if v := ansi.Strip(m.View().Content); !strings.Contains(v, "Emoji name required") {
			t.Fatal(v)
		}
		m.Update(tea.PasteMsg{Content: ":rocket:"})
		cmd := editorKey(m, tea.KeyEnter)
		if cmd == nil {
			t.Fatal(ansi.Strip(m.View().Content))
		}
		if editorKey(m, tea.KeyEnter) != nil {
			t.Fatal("submitted twice")
		}
		m.Update(cmd())
		v := ansi.Strip(m.View().Content)
		if problem == "" && !strings.Contains(v, "🚀 Launch") || problem != "" && !strings.Contains(v, problem) {
			t.Fatal(v)
		}
		req := <-requests
		if string(req.Params) != `{"team_id":"TA","action":"update","section_id":"S1","emoji":"rocket"}` {
			t.Fatal(string(req.Params))
		}
	}
}

func TestSectionEditorReadOnly(t *testing.T) {
	m := navigationModel("", navigationFixture())
	editorKey(m, 's')
	editorKey(m, 'n')
	if v := ansi.Strip(m.View().Content); !strings.Contains(v, "read-only") || strings.Contains(v, "Save") {
		t.Fatal(v)
	}
}

func TestSectionEditorStarred(t *testing.T) {
	msg := editorFixture()
	msg.sections["TA"].Sections[0].Type = "stars"
	m := navigationModel("", msg)
	editorClick(t, m, "▾ STARRED", tea.MouseRight)
	editorKey(m, 'd')
	if editorKey(m, 'y') != nil || strings.Contains(ansi.Strip(m.View().Content), "Delete") {
		t.Fatal("Starred allows deletion")
	}
	editorKey(m, 'r')
	if v := ansi.Strip(m.View().Content); !strings.Contains(v, "New section") || strings.Contains(v, "Rename") {
		t.Fatal(v)
	}
}

func TestSectionEditorClearEmoji(t *testing.T) {
	msg := editorFixture()
	msg.sections["TA"].Sections[0].Emoji = "rocket"
	m, requests := editorRPC(t, editorFixture().sections["TA"], "")
	m.Update(msg)
	editorKey(m, 's')
	editorKey(m, 'e')
	m.Update(tea.KeyPressMsg{Mod: tea.ModCtrl, Code: 'u'})
	cmd := editorKey(m, tea.KeyEnter)
	if cmd == nil {
		t.Fatal("missing emoji clear request")
	}
	m.Update(cmd())
	if req := <-requests; string(req.Params) != `{"team_id":"TA","action":"update","section_id":"S1","emoji":""}` {
		t.Fatal(string(req.Params))
	}
	clickSidebarLabel(t, m, "▾ Launch")
}

func TestSectionEditorReorder(t *testing.T) {
	layout := editorFixture().sections["TA"]
	layout.Sections[0], layout.Sections[1] = layout.Sections[1], layout.Sections[0]
	m, requests := editorRPC(t, layout, "")
	editorKey(m, 's')
	if editorClick(t, m, "Move down", tea.MouseLeft) != nil {
		t.Fatal("preview sent an edit")
	}
	cmd := editorClick(t, m, "Save order", tea.MouseLeft)
	if cmd == nil {
		t.Fatal("missing reorder")
	}
	m.Update(cmd())
	view := ansi.Strip(m.View().Content)
	if strings.Index(view, "▾ Empty") < 0 || strings.Index(view, "▾ Empty") >= strings.Index(view, "▾ Launch") {
		t.Fatal(view)
	}
	if req := <-requests; string(req.Params) != `{"team_id":"TA","action":"reorder","order":["S2","S1"],"expected_order":["S1","S2"]}` {
		t.Fatal(string(req.Params))
	}
}

func TestSectionEditorPreviewSeveralMoves(t *testing.T) {
	msg := editorFixture()
	layout := msg.sections["TA"]
	layout.Sections = append(layout.Sections, store.Section{ID: "S3", Type: "standard", Name: "Projects"},
		store.Section{ID: "S4", Type: "channels"})
	msg.sections["TA"] = layout
	saved := layout
	saved.Sections = []store.Section{layout.Sections[1], layout.Sections[2], layout.Sections[0], layout.Sections[3]}
	m, requests := editorRPC(t, saved, "")
	m.Update(msg)
	editorKey(m, 's')
	for _, key := range "jjjkj" {
		if editorKey(m, key) != nil {
			t.Fatal("move should only preview")
		}
	}
	if v := ansi.Strip(m.View().Content); !strings.Contains(v, "3 of 4") || !strings.Contains(v, "Projects") {
		t.Fatal(v)
	}
	if m.sections["TA"].Sections[0].ID != "S1" {
		t.Fatal("preview mutated the synced layout")
	}
	cmd := editorKey(m, tea.KeyEnter)
	if cmd == nil || editorKey(m, tea.KeyEnter) != nil {
		t.Fatal("expected exactly one save")
	}
	m.Update(cmd())
	if req := <-requests; string(req.Params) != `{"team_id":"TA","action":"reorder","order":["S2","S3","S1","S4"],"expected_order":["S1","S2","S3","S4"]}` {
		t.Fatal(string(req.Params))
	}
}

func TestSectionEditorDiscardOrder(t *testing.T) {
	for _, key := range []rune{tea.KeyEsc, tea.KeyEnter} {
		m := navigationModel("", editorFixture())
		editorKey(m, 's')
		if editorKey(m, 'j') != nil {
			t.Fatal("premature save")
		}
		if key == tea.KeyEnter {
			editorKey(m, 'k')
		}
		if editorKey(m, key) != nil || m.modal != modalNone || m.sections["TA"].Sections[0].ID != "S1" {
			t.Fatal("expected unchanged order without a save")
		}
	}
}

func TestSectionEditorPreviewAfterRefresh(t *testing.T) {
	m := navigationModel("", editorFixture())
	editorKey(m, 's')
	editorKey(m, 'j')
	updated := editorFixture()
	layout := updated.sections["TA"]
	layout.Sections = append(layout.Sections, store.Section{ID: "S3", Type: "standard", Name: "New"})
	updated.sections["TA"] = layout
	m.Update(updated)
	if editorKey(m, tea.KeyEnter) != nil || !strings.Contains(ansi.Strip(m.View().Content), "order changed") {
		t.Fatal("stale order must not be submitted")
	}
	editorKey(m, tea.KeyEsc)
	clickSidebarLabel(t, m, "▾ New")
}

func TestSectionEditorDelete(t *testing.T) {
	for _, tc := range []struct {
		name, count, params string
		index               int
	}{
		{"Launch", "Conversations (including hidden): 2", `{"team_id":"TA","action":"delete","section_id":"S1","confirm_count":2}`, 0},
		{"Empty", "Conversations (including hidden): 0", `{"team_id":"TA","action":"delete","section_id":"S2","confirm_count":0}`, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			layout := editorFixture().sections["TA"]
			layout.Sections = append(layout.Sections[:tc.index], layout.Sections[tc.index+1:]...)
			m, requests := editorRPC(t, layout, "")
			header := "▾ " + tc.name
			editorClick(t, m, header, tea.MouseRight)
			if editorKey(m, 'd') != nil {
				t.Fatal("deleted without confirmation")
			}
			if view := ansi.Strip(m.View().Content); !strings.Contains(view, tc.count) || !strings.Contains(view, tc.name) {
				t.Fatal(view)
			}
			editorKey(m, tea.KeyEsc)
			editorClick(t, m, header, tea.MouseRight)
			editorClick(t, m, "Delete section", tea.MouseLeft)
			cmd := editorKey(m, 'y')
			if cmd == nil {
				t.Fatal("missing deletion")
			}
			m.Update(cmd())
			if req := <-requests; req.Method != "section_edit" || string(req.Params) != tc.params {
				t.Fatal(req.Method, string(req.Params))
			}
			view := ansi.Strip(m.View().Content)
			if strings.Contains(view, header) || !strings.Contains(view, "general") {
				t.Fatal(view)
			}
			if tc.index == 0 {
				clickSidebarLabel(t, m, "▾ CHANNELS")
				if !strings.Contains(ansi.Strip(m.View().Content), "▸ CHANNELS 4 @2") {
					t.Fatal("expected Launch activity in the default Channels section")
				}
			}
		})
	}
}

func TestSectionEditorPreferences(t *testing.T) {
	layout := editorFixture().sections["TA"]
	layout.Sections[0].Sort = "recent"
	m, calls := editorRPC(t, layout, "")
	editorKey(m, 's')
	editorKey(m, 's')
	cmd := editorKey(m, 'r')
	if cmd == nil {
		t.Fatal(ansi.Strip(m.View().Content))
	}
	m.Update(cmd())
	var p rpc.SectionEditParams
	if err := json.Unmarshal((<-calls).Params, &p); err != nil || p.TeamID != "TA" || p.Action != "preferences" || p.SectionID != "S1" || p.Sort != "recent" || p.Filter != "" {
		t.Fatalf("%+v", p)
	}
	editorKey(m, 's')
	if v := ansi.Strip(m.View().Content); !strings.Contains(v, "Sort (recent)") {
		t.Fatal(v)
	}
	m, calls = editorRPC(t, layout, "")
	editorKey(m, 's')
	editorClick(t, m, "Filter", tea.MouseLeft)
	cmd = editorClick(t, m, "Mentions", tea.MouseLeft)
	if cmd == nil {
		t.Fatal(ansi.Strip(m.View().Content))
	}
	m.Update(cmd())
	p = rpc.SectionEditParams{}
	if err := json.Unmarshal((<-calls).Params, &p); err != nil || p.Action != "preferences" || p.SectionID != "S1" || p.Filter != "mentions" || p.Sort != "" {
		t.Fatalf("%+v", p)
	}
}

func TestSectionEditorHidesImpossibleMove(t *testing.T) {
	msg := editorFixture()
	msg.sections["TA"].Sections[1].Type = "stars"
	m := navigationModel("", msg)
	editorKey(m, 's')
	if strings.Contains(ansi.Strip(m.View().Content), "Move down") || editorKey(m, 'j') != nil {
		t.Fatal("cannot move past final built-in")
	}
}
