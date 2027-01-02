package tui

import (
	"fmt"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/kvkenyon/slack-rex/internal/store"
)

func searchJumpModel(t *testing.T, hits []store.Message) *Model {
	t.Helper()
	m := NewModel(Options{SocketPath: "test"})
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	other := store.Channel{TeamID: "T1", ID: "C9", DisplayName: "#other", Kind: "channel"}
	m.activeChan = &other
	m.messages = []store.Message{{TeamID: "T1", ChannelID: "C9", TS: "1700000000.000001", Text: "elsewhere"}}
	m.modal = modalSearch
	m.modalInput.SetValue("needle")
	m.searchRes = hits
	return m
}

func channelHistory(n int) []store.Message {
	msgs := make([]store.Message, 0, n)
	for i := 0; i < n; i++ {
		msgs = append(msgs, store.Message{
			TeamID: "T1", ChannelID: "C1",
			TS:   fmt.Sprintf("17000%05d.000100", i),
			Text: fmt.Sprintf("message %d", i),
		})
	}
	return msgs
}

func TestSearchEnterSelectsMatchingMessage(t *testing.T) {
	history := channelHistory(80)
	hit := history[12]
	m := searchJumpModel(t, []store.Message{
		{TeamID: "T1", ChannelID: "C1", TS: history[70].TS},
		hit,
	})
	m.searchIdx = 1

	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.modal != modalNone {
		t.Fatalf("search modal should close on Enter, got %v", m.modal)
	}
	if m.pendingJump == nil || m.pendingJump.parentTS != hit.TS {
		t.Fatalf("expected pending jump to %s, got %+v", hit.TS, m.pendingJump)
	}

	m.Update(messagesLoadedMsg{seq: m.channelSeq, channel: store.Channel{TeamID: "T1", ID: "C1", Kind: "channel"}, messages: history})
	if m.msgIdx != 12 {
		t.Fatalf("expected selected message index 12 (the hit), got %d", m.msgIdx)
	}
	if m.focus != focusTimeline || m.threadOpen {
		t.Fatalf("expected timeline focus with no thread, focus=%v threadOpen=%v", m.focus, m.threadOpen)
	}
	if m.pendingJump != nil {
		t.Fatalf("pending jump should be consumed")
	}

	// The hit must actually be on screen, not scrolled away to the newest message.
	_ = m.View()
	visible := false
	for _, idx := range m.timelineHitY {
		if idx == 12 {
			visible = true
		}
	}
	if !visible {
		t.Fatalf("selected search hit is not visible in the timeline viewport")
	}

	// A live reload of the same channel (one new message) keeps the hit selected.
	reloaded := append(append([]store.Message{}, history[1:]...), store.Message{TeamID: "T1", ChannelID: "C1", TS: "1700099999.000100", Text: "new"})
	m.Update(messagesLoadedMsg{seq: m.channelSeq, channel: store.Channel{TeamID: "T1", ID: "C1", Kind: "channel"}, messages: reloaded})
	if got := m.messages[m.msgIdx].TS; got != hit.TS {
		t.Fatalf("reload moved selection off the hit: got %s want %s", got, hit.TS)
	}
}

func TestSearchEnterOnThreadReplyOpensThreadAndSelectsReply(t *testing.T) {
	history := channelHistory(30)
	parent := history[5]
	reply := store.Message{TeamID: "T1", ChannelID: "C1", TS: "1700000005.000900", ThreadTS: parent.TS, Text: "needle in reply"}
	m := searchJumpModel(t, []store.Message{reply})

	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m.Update(messagesLoadedMsg{seq: m.channelSeq, channel: store.Channel{TeamID: "T1", ID: "C1", Kind: "channel"}, messages: history})
	if m.msgIdx != 5 {
		t.Fatalf("expected thread parent (index 5) selected in timeline, got %d", m.msgIdx)
	}

	thread := []store.Message{
		parent,
		{TeamID: "T1", ChannelID: "C1", TS: "1700000005.000500", ThreadTS: parent.TS, Text: "first reply"},
		reply,
		{TeamID: "T1", ChannelID: "C1", TS: "1700000005.000999", ThreadTS: parent.TS, Text: "last reply"},
	}
	m.Update(threadLoadedMsg{channel: store.Channel{TeamID: "T1", ID: "C1"}, threadTS: parent.TS, messages: thread})
	if !m.threadOpen || m.threadTS != parent.TS {
		t.Fatalf("expected thread %s open, got open=%v ts=%s", parent.TS, m.threadOpen, m.threadTS)
	}
	if m.threadIdx != 2 {
		t.Fatalf("expected matching reply (index 2) selected in thread, got %d", m.threadIdx)
	}
	if m.focus != focusThread {
		t.Fatalf("expected thread focus so the reply is highlighted, got %v", m.focus)
	}
}
