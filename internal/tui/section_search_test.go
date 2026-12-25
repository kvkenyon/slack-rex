package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/kvkenyon/slack-rex/internal/store"
)

func searchSidebar(m *Model, query string) {
	for _, ch := range "/" + query {
		m.Update(tea.KeyPressMsg{Code: ch, Text: string(ch)})
	}
}

func TestSearchSectionAndCancel(t *testing.T) {
	m := navigationModel("", navigationFixture())
	clickSidebarLabel(t, m, "▾ Launch")
	clickSidebarLabel(t, m, "▾ TA")
	searchSidebar(m, "lnch")
	if v := ansi.Strip(m.View().Content); !strings.Contains(v, "▾ TA") || !strings.Contains(v, "▾ Launch") || !strings.Contains(v, "quiet") || strings.Contains(v, "Empty") || strings.Contains(v, "▾ TB") {
		t.Fatal(v)
	}
	clickSidebarLabel(t, m, "▾ Launch")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	clickSidebarLabel(t, m, "▸ TA")
	clickSidebarLabel(t, m, "▸ Launch")
	searchSidebar(m, "empty")
	if v := ansi.Strip(m.View().Content); !strings.Contains(v, "▾ Empty") || strings.Contains(v, "Launch") {
		t.Fatal(v)
	}
}

func TestSearchRevealsMutedFilteredConversation(t *testing.T) {
	msg := navigationFixture()
	msg.channels[1].LatestTS = "1600000000.000001"
	msg.channels[1].MentionCount = 9
	layout := msg.sections["TA"]
	layout.Sections[0].Filter = "active"
	for i := 0; i < 40; i++ {
		layout.Sections = append([]store.Section{{Type: "standard", ID: string(rune('a' + i)), Name: "Padding"}}, layout.Sections...)
	}
	msg.sections["TA"] = layout
	m := navigationModel("", msg)
	clickSidebarLabel(t, m, "▾ Launch")
	searchSidebar(m, "quiet")
	if v := ansi.Strip(m.View().Content); !strings.Contains(v, "▾ Launch") || strings.Contains(v, "Padding") || strings.Contains(v, "▾ TB") {
		t.Fatal(v)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if v := ansi.Strip(m.View().Content); !strings.Contains(v, "🔇quiet") || !strings.Contains(v, "quiet 🔇 muted") || !strings.Contains(v, "Padding") || strings.Contains(v, "@9") {
		t.Fatal(v)
	}
}
