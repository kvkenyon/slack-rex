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

func TestAdjacentSectionPreferences(t *testing.T) {
	m := NewModel(Options{SocketPath: "test"})
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	cfg := config.DefaultConfig()
	cfg.UnreadsOnly = false
	m.Update(bootstrapMsg{hasCfg: true, cfg: cfg, channels: []store.Channel{
		{TeamID: "T1", ID: "C1", DisplayName: "zebra", LatestTS: "1600000001.000001"},
		{TeamID: "T1", ID: "C2", DisplayName: "apple", LatestTS: "1600000000.000001"},
		{TeamID: "T1", ID: "C3", DisplayName: "birch", LatestTS: "1600000000.000001", UnreadCount: 2},
		{TeamID: "T1", ID: "C4", DisplayName: "cedar", LatestTS: "1600000001.000001", MentionCount: 1},
		{TeamID: "T1", ID: "C5", DisplayName: "oak"},
	}, sections: map[string]rpc.SectionLayout{"T1": {Sections: []store.Section{
		{Type: "standard", ID: "S1", Name: "Animals", Sort: "alphabetical", Filter: "all", ChannelIDs: []string{"C1", "C2"}},
		{Type: "standard", ID: "S2", Name: "Trees", Sort: "recent", Filter: "unread", ChannelIDs: []string{"C3", "C4", "C5"}},
	}}}})
	plain := ansi.Strip(m.View().Content)
	rest := plain
	for _, label := range []string{"Animals", "apple", "zebra", "Trees", "cedar", "birch"} {
		var ok bool
		_, rest, ok = strings.Cut(rest, label)
		if !ok {
			t.Fatalf("missing or misplaced %q\n%s", label, plain)
		}
	}
	if strings.Contains(plain, "oak") || strings.Contains(plain, "OLDER") {
		t.Fatalf("read or misplaced member\n%s", plain)
	}
}

func TestInactiveSectionMembersKeepTheirHome(t *testing.T) {
	m := NewModel(Options{SocketPath: "test"})
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	cfg := config.DefaultConfig()
	cfg.UnreadsOnly = false
	m.Update(bootstrapMsg{hasCfg: true, cfg: cfg, channels: []store.Channel{
		{TeamID: "T1", ID: "C0", DisplayName: "general"},
		{TeamID: "T1", ID: "C1", DisplayName: "inactive", LatestTS: "1600000000.000001"},
		{TeamID: "T1", ID: "C2", DisplayName: "archive", LatestTS: "1600000000.000001"},
	}, sections: map[string]rpc.SectionLayout{"T1": {Sections: []store.Section{
		{Type: "standard", ID: "S1", Name: "Focus", Filter: "active", ChannelIDs: []string{"C1"}},
		{Type: "standard", ID: "S2", Name: "Saved", ChannelIDs: []string{"C2"}},
	}}}})
	plain := ansi.Strip(m.View().Content)
	if !strings.Contains(plain, "Focus") || !strings.Contains(plain, "archive") || strings.Contains(plain, "inactive") || strings.Contains(plain, "OLDER") {
		t.Fatalf("unexpected activity filtering\n%s", plain)
	}
}

func TestMutedSectionVisibilityPreservesMute(t *testing.T) {
	m := NewModel(Options{SocketPath: "test"})
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	cfg := config.DefaultConfig()
	cfg.UnreadsOnly = false
	m.Update(bootstrapMsg{hasCfg: true, cfg: cfg, channels: []store.Channel{
		{TeamID: "T1", ID: "C1", DisplayName: "quiet", IsMuted: true, MentionCount: 9},
		{TeamID: "T1", ID: "C2", DisplayName: "hidden", IsMuted: true, MentionCount: 9},
	}, sections: map[string]rpc.SectionLayout{"T1": {Sections: []store.Section{
		{Type: "standard", ID: "S1", Name: "Focus", ShowMuted: true, ChannelIDs: []string{"C1"}},
		{Type: "standard", ID: "S2", Name: "Saved", ChannelIDs: []string{"C2"}},
	}}}})
	plain := ansi.Strip(m.View().Content)
	if !strings.Contains(plain, "quiet") || !strings.Contains(plain, "Saved") || strings.Contains(plain, "hidden") || strings.Contains(plain, "@9") {
		t.Fatalf("unexpected muted rows\n%s", plain)
	}
	m.Update(tea.KeyPressMsg{Code: 'u', Text: "u"})
	if plain := ansi.Strip(m.View().Content); strings.Contains(plain, "MENTIONS") {
		t.Fatalf("muted member in mentions\n%s", plain)
	}
}

func TestMentionsOnlySectionPreferences(t *testing.T) {
	m := NewModel(Options{SocketPath: "test"})
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	cfg := config.DefaultConfig()
	cfg.UnreadsOnly = false
	m.Update(bootstrapMsg{hasCfg: true, cfg: cfg, channels: []store.Channel{
		{TeamID: "T1", ID: "C1", DisplayName: "ordinary", UnreadCount: 1},
		{TeamID: "T1", ID: "C2", DisplayName: "important", MentionCount: 1},
		{TeamID: "T1", ID: "C3", DisplayName: "general", UnreadCount: 1},
		{TeamID: "T1", ID: "C4", DisplayName: "alerts", MentionCount: 1},
	}, sections: map[string]rpc.SectionLayout{"T1": {Sections: []store.Section{
		{ID: "S1", Type: "standard", Name: "Focus", ChannelIDs: []string{"C1", "C2"}, Filter: "mentions"},
		{ID: "S2", Type: "channels", Filter: "mentions"},
	}}}})
	plain := ansi.Strip(m.View().Content)
	if strings.Contains(plain, "ordinary") || strings.Contains(plain, "general") || !strings.Contains(plain, "important") || !strings.Contains(plain, "alerts") {
		t.Fatalf("unexpected mentions filter\n%s", plain)
	}
}

func TestRecentAppsInheritUnreadFilter(t *testing.T) {
	msg := navigationFixture()
	msg.channels = append(msg.channels, store.Channel{TeamID: "TA", Kind: "dm", DMUserID: "USLACKBOT", ID: "D1", DisplayName: "hiddenbot"}, store.Channel{TeamID: "TA", Kind: "dm", DMUserID: "USLACK", ID: "D2", DisplayName: "visiblebot", UnreadCount: 1})
	layout := msg.sections["TA"]
	layout.Sections = append([]store.Section{{Type: "recent_apps", ID: "SA", Filter: "unread"}}, layout.Sections...)
	msg.sections["TA"] = layout
	view := ansi.Strip(navigationModel("", msg).View().Content)
	if strings.Contains(view, "hiddenbot") || !strings.Contains(view, "visiblebot") || strings.Index(view, "visiblebot") > strings.Index(view, "Launch") {
		t.Fatal(view)
	}
}

func TestSectionSortChangesOnRefresh(t *testing.T) {
	m := NewModel(Options{SocketPath: "test"})
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	cfg := config.DefaultConfig()
	cfg.UnreadsOnly = false
	for _, tc := range []struct{ sort, first, second string }{
		{"alphabetical", "apple", "zebra"},
		{"recent", "zebra", "apple"},
		{"alphabetical", "apple", "zebra"},
	} {
		m.Update(bootstrapMsg{hasCfg: true, cfg: cfg, channels: []store.Channel{
			{TeamID: "T1", ID: "C1", DisplayName: "zebra", LatestTS: "1700000001.000001"},
			{TeamID: "T1", ID: "C2", DisplayName: "apple", LatestTS: "1700000000.000001"},
		}, sections: map[string]rpc.SectionLayout{"T1": {Sections: []store.Section{
			{Type: "standard", ID: "S1", Name: "Focus", Sort: tc.sort, Filter: "all", ChannelIDs: []string{"C1", "C2"}},
		}}}})
		view := ansi.Strip(m.View().Content)
		_, rest, ok := strings.Cut(view, tc.first)
		if !ok || !strings.Contains(rest, tc.second) {
			t.Fatalf("wrong order after %s refresh\n%s", tc.sort, view)
		}
	}
}
