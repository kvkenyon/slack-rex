package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/kvkenyon/slack-rex/internal/store"
)

func TestReactionDrawer(t *testing.T) {
	m := NewModel(Options{})
	m.width, m.height = 90, 30
	m.activeChan = &store.Channel{TeamID: "T1", ID: "C1"}
	m.userByID = map[string]store.User{"U1": {TeamID: "T1", DisplayName: "Maya"}}
	m.focus = focusThread
	m.threadOpen = true
	m.threadMsgs = []store.Message{
		{TS: "1700.1", Text: "Parent"},
		{TeamID: "T1", ChannelID: "C1", TS: "1700.2", Text: "Reply", Reactions: []store.Reaction{{Name: "rocket", Count: 3, Users: []string{"U1", "U2"}}, {Name: "eyes", Count: 1}}},
	}
	m.threadIdx = 1
	render := func() string { return ansi.Strip(m.renderThreadPane(0, 90, 30)) }
	if strings.Contains(render(), "Maya") {
		t.Fatal("drawer initially visible")
	}
	key := func(k rune) { m.Update(tea.KeyPressMsg{Code: k}) }
	key('R')
	if m.drawer != nil {
		t.Fatal("R still opens the drawer")
	}
	key('=')
	if m.modal != modalNone || m.drawer == nil {
		t.Fatal("expected an inline drawer")
	}
	view := render()
	for _, want := range []string{"Parent", "Reply", "Maya, U2, +1 more", "names unavailable"} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %s in %s", want, view)
		}
	}
	if strings.Index(view, "Maya") < strings.Index(view, "🚀 3") {
		t.Fatal("names should follow counts")
	}
	key(tea.KeyEscape)
	if strings.Contains(render(), "Maya") || !m.threadOpen || m.threadIdx != 1 {
		t.Fatal("Esc should close only the drawer")
	}
	key('=')
	key('k')
	if m.drawer != nil || m.threadIdx != 0 {
		t.Fatal("drawer intercepted navigation")
	}
	key('=')
	if m.drawer != nil || m.statusLine != "No reactions yet" {
		t.Fatal("expected empty state")
	}
}

func TestReactionDrawerPages(t *testing.T) {
	m := NewModel(Options{})
	m.focus = focusTimeline
	m.msgIdx = 0
	msg := store.Message{TS: "1700.1", Text: strings.Repeat("test\n", 12)}
	for _, id := range []string{"first", "second", "third", "fourth"} {
		msg.Reactions = append(msg.Reactions, store.Reaction{Name: "rocket", Users: []string{id}, Count: 1})
	}
	m.messages = []store.Message{msg}
	render := func(height int) string {
		return ansi.Strip(m.renderMessageList(m.messages, 0, true, "", 0, 34, 30, height, 0, nil, nil, &m.timelineScroll, false, nil, &m.timelineCache))
	}
	m.handleMessageNavKey("=")
	if view := render(5); !strings.Contains(view, "first") || !strings.Contains(view, "1/2") {
		t.Fatal(view)
	}
	m.handleMessageNavKey("pgdown")
	if view := render(5); !strings.Contains(view, "fourth") || strings.Contains(view, "first") {
		t.Fatal(view)
	}
	if view := render(24); !strings.Contains(view, "first") || !strings.Contains(view, "fourth") || strings.Contains(view, "PgUp") {
		t.Fatal(view)
	}
	m.handleMessageNavKey("=")
	if strings.Contains(render(24), "first") {
		t.Fatal("drawer remained cached")
	}
}
