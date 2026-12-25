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

func TestAllSidebarHomes(t *testing.T) {
	m := NewModel(Options{SocketPath: "test"})
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	cfg := config.DefaultConfig()
	cfg.UnreadsOnly = false
	m.Update(bootstrapMsg{hasCfg: true, cfg: cfg,
		channels: []store.Channel{
			{TeamID: "T1", ID: "C0", DisplayName: "general", Kind: "channel"},
			{TeamID: "T1", ID: "C1", DisplayName: "release", Kind: "channel", UnreadCount: 7, MentionCount: 2, IsStarred: true},
			{TeamID: "T1", ID: "D1", DisplayName: "Alice", Kind: "dm"},
			{TeamID: "T1", ID: "G1", DisplayName: "Group", Kind: "mpim"},
			{TeamID: "T1", ID: "D2", DisplayName: "Robot", Kind: "dm", DMUserID: "USLACKBOT"},
			{TeamID: "T1", ID: "C2", DisplayName: "favorite", Kind: "channel"},
		},
		sections: map[string]rpc.SectionLayout{"T1": {Sections: []store.Section{
			{ID: "S0", Type: "channels"},
			{ID: "S1", Type: "standard", Name: "Launch", Emoji: "rocket", ChannelIDs: []string{"C1", "D1", "G1", "D2"}},
			{ID: "S2", Type: "stars", ChannelIDs: []string{"C2"}},
			{ID: "S3", Type: "standard", Name: "Empty"},
		}}},
		drafts: []store.Draft{{TeamID: "T1", ChannelID: "C1", Text: "pending"}},
	})
	plain := ansi.Strip(m.View().Content)
	rest := plain
	for _, label := range []string{"CHANNELS", "🚀 Launch", "release", "7 @2 ✎", "Alice", "Group", "Robot", "STARRED", "favorite", "Empty"} {
		var ok bool
		_, rest, ok = strings.Cut(rest, label)
		if !ok || strings.Count(plain, label) != 1 {
			t.Fatalf("expected %q once in sidebar order\n%s", label, plain)
		}
	}
}

func TestSectionModeToggle(t *testing.T) {
	m := NewModel(Options{SocketPath: "test"})
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m.Update(bootstrapMsg{hasCfg: true, cfg: config.DefaultConfig(),
		channels: []store.Channel{{TeamID: "T1", ID: "C1", Kind: "channel", DisplayName: "events", UnreadCount: 4, MentionCount: 1}},
		sections: map[string]rpc.SectionLayout{"T1": {Sections: []store.Section{{ID: "S1", Type: "standard", Name: "Community", ChannelIDs: []string{"C1"}}}}},
	})
	for _, wantAll := range []bool{false, true, false} {
		plain := ansi.Strip(m.View().Content)
		if strings.Contains(plain, "Community") != wantAll || strings.Contains(plain, "MENTIONS") == wantAll || strings.Contains(plain, "4 @1") != wantAll {
			t.Fatalf("All=%t, unexpected sidebar:\n%s", wantAll, plain)
		}
		m.Update(tea.KeyPressMsg{Code: 'u', Text: "u"})
	}
}
