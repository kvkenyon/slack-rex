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

func TestAllSidebarThreads(t *testing.T) {
	m := NewModel(Options{SocketPath: "test"})
	m.Update(tea.WindowSizeMsg{Width: 160, Height: 42})
	cfg := config.DefaultConfig()
	cfg.UnreadsOnly = false
	m.Update(bootstrapMsg{hasCfg: true, cfg: cfg,
		channels: []store.Channel{
			{TeamID: "T1", ID: "C1", DisplayName: "alpha", Kind: "channel"},
			{TeamID: "T2", ID: "C1", DisplayName: "beta", Kind: "channel"},
		},
		sections: map[string]rpc.SectionLayout{"T1": {Sections: []store.Section{{ID: "S1", Type: "standard", Name: "Launch", ChannelIDs: []string{"C1"}}}}, "T2": {}},
		unreadThreads: []store.UnreadThread{
			{TeamID: "T1", ChannelID: "C1", ChannelName: "alpha", ThreadTS: "1", RootText: "older", MentionCount: 1},
			{TeamID: "T1", ChannelID: "C1", ChannelName: "alpha", ThreadTS: "2", RootText: "newer", UnreadCount: 2},
			{TeamID: "T2", ChannelID: "C1", ChannelName: "beta", ThreadTS: "2", RootText: "other", UnreadCount: 1},
		},
	})
	plain := ansi.Strip(m.View().Content)
	rest := plain
	for _, label := range []string{"THREADS", "alpha · newer", "alpha · older", "Launch", "alpha", "THREADS", "beta · other", "CHANNELS", "beta"} {
		var ok bool
		_, rest, ok = strings.Cut(rest, label)
		if !ok {
			t.Fatalf("missing %q in sidebar order\n%s", label, plain)
		}
	}
	m.Update(tea.KeyPressMsg{Code: 'u', Text: "u"})
	plain = ansi.Strip(m.View().Content)
	if strings.Contains(plain, "THREADS") || !strings.Contains(plain, "MENTIONS") || !strings.Contains(plain, "UNREADS") || !strings.Contains(plain, "alpha · older") || !strings.Contains(plain, "beta · other") {
		t.Fatalf("unexpected unified feed\n%s", plain)
	}
}

func TestAllSidebarThreadActivation(t *testing.T) {
	m := NewModel(Options{SocketPath: "test"})
	m.Update(tea.WindowSizeMsg{Width: 160, Height: 42})
	cfg := config.DefaultConfig()
	cfg.UnreadsOnly = false
	parent := store.Channel{TeamID: "T1", ID: "C1", DisplayName: "alpha", Kind: "channel"}
	other := store.Channel{TeamID: "T2", ID: "C1", DisplayName: "beta", Kind: "channel"}
	m.Update(bootstrapMsg{hasCfg: true, cfg: cfg, channels: []store.Channel{parent, other},
		sections: map[string]rpc.SectionLayout{"T1": {Sections: []store.Section{{ID: "S1", Type: "standard", Name: "Launch", ChannelIDs: []string{"C1"}}}}, "T2": {}},
		drafts:   []store.Draft{{TeamID: "T1", ChannelID: "C1", ThreadTS: "2", Text: "alpha draft"}},
		unreadThreads: []store.UnreadThread{
			{TeamID: "T1", ChannelID: "C1", ChannelName: "alpha", ThreadTS: "2", RootText: "chosen", UnreadCount: 2},
			{TeamID: "T2", ChannelID: "C1", ChannelName: "beta", ThreadTS: "2", RootText: "other", UnreadCount: 1},
		},
	})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m.Update(threadLoadedMsg{channel: parent, threadTS: "2", messages: []store.Message{{TS: "3", Text: "correct reply"}}})
	m.Update(threadLoadedMsg{channel: other, threadTS: "2", messages: []store.Message{{TS: "3", Text: "wrong reply"}}})
	plain := ansi.Strip(m.View().Content)
	if strings.Contains(plain, "alpha · chosen") || strings.Contains(plain, "wrong reply") || !strings.Contains(plain, "correct reply") || !strings.Contains(plain, "alpha draft") || !strings.Contains(plain, "beta · other") || !strings.Contains(plain, "Launch") {
		t.Fatalf("unexpected thread pane or sidebar\n%s", plain)
	}
}
