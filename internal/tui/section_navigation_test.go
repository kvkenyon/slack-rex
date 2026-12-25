package tui

import (
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/kvkenyon/slack-rex/internal/config"
	"github.com/kvkenyon/slack-rex/internal/rpc"
	"github.com/kvkenyon/slack-rex/internal/store"
)

func navigationFixture() bootstrapMsg {
	cfg := config.DefaultConfig()
	cfg.UnreadsOnly = false
	msg := bootstrapMsg{hasCfg: true, cfg: cfg, channels: []store.Channel{
		{TeamID: "TA", ID: "C1", DisplayName: "general", Kind: "channel", UnreadCount: 4, MentionCount: 2},
		{TeamID: "TA", ID: "C2", DisplayName: "quiet", Kind: "channel", UnreadCount: 9, IsMuted: true},
		{TeamID: "TB", ID: "C3", DisplayName: "other", Kind: "channel", Topic: "other topic"},
	}, sections: map[string]rpc.SectionLayout{"TA": {Sections: []store.Section{
		{ID: "S1", Type: "standard", Name: "Launch", ChannelIDs: []string{"C1", "C2"}},
		{ID: "S2", Type: "standard", Name: "Empty"},
	}}}}
	return msg
}

func navigationModel(path string, msg bootstrapMsg) *Model {
	m := NewModel(Options{SocketPath: "test", CollapsePath: path})
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m.Update(msg)
	return m
}

func TestNavigateEmptyHeader(t *testing.T) {
	m := navigationModel("", navigationFixture())
	m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "▸ Empty") || strings.Contains(view, "other topic") {
		t.Fatal(view)
	}
	m.Update(tea.KeyPressMsg{Code: 'z', Text: "z"})
	clickSidebarLabel(t, m, "▾ Empty")
}

func TestCollapsedActivity(t *testing.T) {
	msg := navigationFixture()
	msg.sections["TA"].Sections[0].ShowMuted = true
	msg.channels = append(msg.channels, store.Channel{TeamID: "TA", ID: "C4", Kind: "channel", DisplayName: "extra", UnreadCount: 3, MentionCount: 1})
	m := navigationModel("", msg)
	clickSidebarLabel(t, m, "▾ Launch")
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "▸ Launch 4 @2") {
		t.Fatal(view)
	}
	clickSidebarLabel(t, m, "▾ TA")
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "▸ TA 7 @3") {
		t.Fatal(view)
	}
}

func TestRememberCollapse(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sidebar.json")
	msg := navigationFixture()
	m := navigationModel(path, msg)
	clickSidebarLabel(t, m, "▾ Launch")
	clickSidebarLabel(t, m, "▾ TA")
	msg.sections["TA"].Sections[0].Name = "Renamed"
	m = navigationModel(path, msg)
	clickSidebarLabel(t, m, "▸ TA")
	clickSidebarLabel(t, m, "▸ Renamed")
	m = navigationModel(path, msg)
	clickSidebarLabel(t, m, "▾ Renamed")
}

func TestRevealNavigation(t *testing.T) {
	m := navigationModel("", navigationFixture())
	for _, via := range []string{"history", "agent"} {
		clickSidebarLabel(t, m, "▾ Launch")
		clickSidebarLabel(t, m, "▾ TA")
		clickSidebarLabel(t, m, "other")
		if via == "history" {
			m.Update(tea.KeyPressMsg{Code: 'b', Text: "b"})
		} else {
			m.Update(daemonEventMsg{ev: rpc.Event{Type: "navigate", TeamID: "TA", ChannelID: "C1"}})
		}
		if view := ansi.Strip(m.View().Content); !strings.Contains(view, "▾ Launch") || !strings.Contains(view, "▸ general") {
			t.Fatalf("%s: %s", via, view)
		}
	}
}

func TestAgentRevealsDestinationAfterWorkspaceSwitch(t *testing.T) {
	msg := navigationFixture()
	msg.status.Workspaces = []rpc.WorkspaceStatus{{TeamID: "TA", TeamName: "Alpha"}, {TeamID: "TB", TeamName: "Beta"}}
	m := navigationModel("", msg)
	clickSidebarLabel(t, m, "▾ Launch")
	m.Update(tea.KeyPressMsg{Code: 'w', Text: "w"})
	m.Update(msg)
	clickSidebarLabel(t, m, "▸ Launch")
	clickSidebarLabel(t, m, "▾ Launch")
	m.Update(tea.KeyPressMsg{Code: 'w', Text: "w"})
	m.Update(msg)
	m.Update(daemonEventMsg{ev: rpc.Event{Type: "navigate", TeamID: "TA", ChannelID: "C1"}})
	msg.teamID = "TA"
	m.Update(msg)
	clickSidebarLabel(t, m, "▾ Launch")
}

func TestAgentScrollsToDestination(t *testing.T) {
	msg := navigationFixture()
	for i := 0; i < 40; i++ {
		msg.sections["TA"] = rpc.SectionLayout{Sections: append(msg.sections["TA"].Sections, store.Section{Type: "standard", Name: "Padding", ID: string(rune('a' + i))})}
	}
	m := navigationModel("", msg)
	if view := ansi.Strip(m.View().Content); strings.Contains(view, "other") {
		t.Fatal(view)
	}
	m.Update(daemonEventMsg{ev: rpc.Event{Type: "navigate", TeamID: "TB", ChannelID: "C3"}})
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "▸ other") {
		t.Fatal(view)
	}
}

func TestAgentRevealsHiddenInAll(t *testing.T) {
	for _, muted := range []bool{true, false} {
		msg := navigationFixture()
		msg.cfg.UnreadsOnly = true
		msg.channels[1].IsMuted = muted
		if !muted {
			msg.channels[1].UnreadCount = 0
		}
		m := navigationModel("", msg)
		if strings.Contains(ansi.Strip(m.View().Content), "▾ Launch") {
			t.Fatal("startup left Unreads Only")
		}
		m.Update(daemonEventMsg{ev: rpc.Event{Type: "navigate", TeamID: "TA", ChannelID: "C2"}})
		want := "▸ quiet"
		if muted {
			want = "🔇quiet"
		}
		if view := ansi.Strip(m.View().Content); !strings.Contains(view, "▾ Launch") || !strings.Contains(view, want) {
			t.Fatal(view)
		}
	}
}

func TestHistoryRevealsReadChannelFromUnreadsOnly(t *testing.T) {
	msg := navigationFixture()
	m := navigationModel("", msg)
	clickSidebarLabel(t, m, "other")
	clickSidebarLabel(t, m, "general")
	m.Update(tea.KeyPressMsg{Code: 'u', Text: "u"})
	if view := ansi.Strip(m.View().Content); strings.Contains(view, "▾ Launch") {
		t.Fatal(view)
	}
	m.Update(tea.KeyPressMsg{Code: 'b', Text: "b"})
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "▾ Launch") || !strings.Contains(view, "▸ other") {
		t.Fatal(view)
	}
}
