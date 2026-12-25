package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/kvkenyon/slack-rex/internal/config"
	"github.com/kvkenyon/slack-rex/internal/rpc"
	"github.com/kvkenyon/slack-rex/internal/store"
)

func TestWorkspaceSidebar(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.UnreadsOnly = false
	msg := bootstrapMsg{hasCfg: true, cfg: cfg, sections: map[string]rpc.SectionLayout{}}
	for _, team := range []string{"Alpha", "Beta"} {
		msg.status.Workspaces = append(msg.status.Workspaces, rpc.WorkspaceStatus{TeamID: "T" + team, TeamName: team})
		msg.channels = append(msg.channels, store.Channel{TeamID: "T" + team, ID: "C" + team, DisplayName: "general", Kind: "channel", Topic: team + " topic"})
		msg.sections["T"+team] = rpc.SectionLayout{Sections: []store.Section{{ID: "S1", Type: "standard", Name: "Launch", ChannelIDs: []string{"C" + team}}}}
	}
	m := NewModel(Options{SocketPath: "test"})
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m.Update(msg)
	view := func() string { return ansi.Strip(m.View().Content) }
	clickSidebarLabel(t, m, "▾ Alpha")
	if plain := view(); !strings.Contains(plain, "▾ Beta") || strings.Count(plain, "Launch") != 1 {
		t.Fatal(plain)
	}
	clickSidebarLabel(t, m, "general")
	if plain := view(); !strings.Contains(plain, "Beta topic") {
		t.Fatal(plain)
	}

	clickSidebarLabel(t, m, "▸ Alpha")
	delete(msg.sections, "TBeta")
	msg.channels = append(msg.channels, store.Channel{TeamID: "TAlpha", ID: "C3", Kind: "channel", DisplayName: "events"})
	m.Update(msg)
	clickSidebarLabel(t, m, "▾ CHANNELS")
	if plain := view(); strings.Contains(plain, "events") || strings.Count(plain, "▾ CHANNELS") != 1 || strings.Count(plain, "Launch") != 1 {
		t.Fatal(plain)
	}
	clickSidebarLabel(t, m, "general")
	if plain := view(); !strings.Contains(plain, "Alpha topic") {
		t.Fatal(plain)
	}
	clickSidebarLabel(t, m, "▾ Launch")
	clickSidebarLabel(t, m, "general")
	if plain := view(); !strings.Contains(plain, "Beta topic") {
		t.Fatal(plain)
	}
	single := NewModel(Options{SocketPath: "test", TeamID: "TAlpha"})
	single.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	single.Update(msg)
	if plain := ansi.Strip(single.View().Content); strings.Contains(plain, "▾ Alpha") || strings.Contains(plain, "▾ Beta") || !strings.Contains(plain, "Launch") {
		t.Fatal(plain)
	}
}

func clickSidebarLabel(t *testing.T, m *Model, label string) {
	t.Helper()
	for y, line := range strings.Split(ansi.Strip(m.View().Content), "\n") {
		sidebar, _, _ := strings.Cut(line, "││")
		if strings.Contains(sidebar, label) {
			m.Update(tea.MouseClickMsg{X: 4, Y: y, Button: tea.MouseLeft})
			return
		}
	}
	t.Fatalf("missing %q\n%s", label, ansi.Strip(m.View().Content))
}

func TestActiveChannelScopedToWorkspace(t *testing.T) {
	msg := navigationFixture()
	msg.channels[2].ID = "C1"
	msg.channels[2].LatestTS = "1600000000.000001"
	m := navigationModel("", msg)
	m.Update(msg)
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "▸ OLDER") || strings.Contains(view, "▸ other") {
		t.Fatal(view)
	}
}

func TestEnterpriseSidebarAlias(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.UnreadsOnly = false
	msg := bootstrapMsg{hasCfg: true, cfg: cfg}
	msg.status.Workspaces = []rpc.WorkspaceStatus{
		{TeamID: "E1", TeamName: "Example", UserID: "U1"},
		{TeamID: "T1", TeamName: "Example", UserID: "U1"},
		{TeamID: "T2", TeamName: "Other", UserID: "U2"},
	}
	msg.channels = []store.Channel{
		{TeamID: "E1", ID: "C1", Kind: "channel", DisplayName: "shared", UnreadCount: 1},
		{TeamID: "T1", ID: "C1", Kind: "channel", DisplayName: "shared", UnreadCount: 1},
		{TeamID: "T1", ID: "C2", Kind: "channel", DisplayName: "unique"},
	}
	msg.sections = map[string]rpc.SectionLayout{
		"E1": {Sections: []store.Section{{ID: "S1", Type: "standard", Name: "Projects", ChannelIDs: []string{"C1"}}}},
	}
	m := NewModel(Options{SocketPath: "test"})
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m.Update(msg)
	view := ansi.Strip(m.View().Content)
	if strings.Count(view, "▾ Example") != 1 || strings.Count(view, "▾ Projects") != 1 {
		t.Fatalf("expected one workspace and its custom section, got %s", view)
	}
	var shared, unique int
	for _, row := range m.sidebarRows {
		if row.channel == nil {
			continue
		}
		switch row.channel.ID {
		case "C1":
			shared++
		case "C2":
			unique++
		}
	}
	if shared != 1 || unique != 1 || m.unreadChannelCount() != 1 {
		t.Fatalf("shared=%d unique=%d", shared, unique)
	}
	if m.channelByID["C1"].TeamID != "E1" || m.channelByID["C2"].TeamID != "T1" {
		t.Fatal("opening a row must retain its source login")
	}
	for _, tc := range []struct {
		name   string
		change func(*bootstrapMsg)
	}{
		{"different user", func(b *bootstrapMsg) { b.status.Workspaces[0].UserID = "U3" }},
		{"two team logins", func(b *bootstrapMsg) {
			b.status.Workspaces[0].TeamID = "T3"
			b.channels[0].TeamID = "T3"
			b.sections = map[string]rpc.SectionLayout{"T3": msg.sections["E1"]}
		}},
		{"distinct custom homes", func(b *bootstrapMsg) {
			b.sections = map[string]rpc.SectionLayout{
				"E1": msg.sections["E1"],
				"T1": {Sections: []store.Section{{ID: "S2", Type: "standard", Name: "Team projects"}}},
			}
		}},
		{"different conversations", func(b *bootstrapMsg) { b.channels[0].ID = "C3" }},
		{"multiple candidates", func(b *bootstrapMsg) {
			b.status.Workspaces = append(b.status.Workspaces, rpc.WorkspaceStatus{TeamID: "T3", TeamName: "Example", UserID: "U1"})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := msg
			b.status.Workspaces = append([]rpc.WorkspaceStatus(nil), msg.status.Workspaces...)
			b.channels = append([]store.Channel(nil), msg.channels...)
			tc.change(&b)
			m := navigationModel("", b)
			m.Update(b)
			if got := strings.Count(ansi.Strip(m.View().Content), "▾ Example"); got != len(b.status.Workspaces)-1 {
				t.Fatalf("got %d workspace headers", got)
			}
		})
	}
}
