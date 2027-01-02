package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/kvkenyon/slack-rex/internal/store"
)

// These tests guard one invariant: nothing asynchronous may change where a message being
// typed will be sent, or which message a pending action applies to.

var (
	misdirectPublic = store.Channel{TeamID: "T1", ID: "C1", DisplayName: "#public", Kind: "channel"}
	misdirectDM     = store.Channel{TeamID: "T1", ID: "D1", DisplayName: "@alice", Kind: "dm"}
)

func misdirectModel(active store.Channel) *Model {
	m := NewModel(Options{SocketPath: "test"})
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m.channels = []store.Channel{misdirectPublic, misdirectDM}
	m.channelByID = map[string]store.Channel{"C1": misdirectPublic, "D1": misdirectDM}
	m.activeChan = &active
	return m
}

func typeKeys(m *Model, s string) {
	for _, r := range s {
		m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

func misdirectMsg(channel, ts, author string) store.Message {
	return store.Message{TeamID: "T1", ChannelID: channel, TS: ts, AuthorName: author, Text: "text from " + author}
}

func TestLateChannelLoadDoesNotRedirectComposer(t *testing.T) {
	m := misdirectModel(misdirectDM)
	m.Update(messagesLoadedMsg{channel: misdirectDM, messages: []store.Message{misdirectMsg("D1", "1.0", "alice")}})
	m.setFocus(focusComposer)
	typeKeys(m, "private note")

	m.Update(messagesLoadedMsg{channel: misdirectPublic, messages: []store.Message{misdirectMsg("C1", "2.0", "bob")}})
	if m.activeChan.ID != "D1" || m.messages[0].ChannelID != "D1" {
		t.Fatalf("late load moved the user to %s", m.activeChan.ID)
	}
	// The same channel ID in another workspace (Slack Connect) is a different destination.
	other := misdirectDM
	other.TeamID = "T2"
	m.Update(messagesLoadedMsg{channel: other})
	if m.activeChan.TeamID != "T1" {
		t.Fatalf("late load moved the user to workspace %s", m.activeChan.TeamID)
	}
	m.Update(messagesLoadedMsg{channel: misdirectPublic, err: tea.ErrInterrupted})
	if m.errLine != "" {
		t.Fatalf("stale failure should be ignored, got %q", m.errLine)
	}
	if got := m.composer.Value(); got != "private note" {
		t.Fatalf("composer = %q", got)
	}
}

func TestLateThreadLoadDoesNotRedirectComposer(t *testing.T) {
	m := misdirectModel(misdirectDM)
	m.setFocus(focusComposer)
	typeKeys(m, "hello")
	m.Update(threadLoadedMsg{channel: misdirectPublic, threadTS: "1.0"})
	m.Update(threadLoadedMsg{channel: misdirectDM, threadTS: "1.0"}) // thread closed before it loaded
	if m.threadOpen || m.threadTS != "" {
		t.Fatalf("late thread load reopened thread %q", m.threadTS)
	}
}

func TestSwitchingChannelReplacesComposerImmediately(t *testing.T) {
	m := misdirectModel(misdirectDM)
	m.draftsByKey = map[string]store.Draft{"T1/C1/": {TeamID: "T1", ChannelID: "C1", Text: "public draft"}}
	m.setFocus(focusComposer)
	typeKeys(m, "private note")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m.openConversation(misdirectPublic, "")
	m.setFocus(focusComposer) // user starts composing before history arrives
	if got := m.composer.Value(); got != "public draft" {
		t.Fatalf("composer carried %q into the new channel", got)
	}
}

func TestStaleTimelineIsNotActionable(t *testing.T) {
	m := misdirectModel(misdirectDM)
	m.Update(messagesLoadedMsg{channel: misdirectDM, messages: []store.Message{misdirectMsg("D1", "1.0", "alice")}})
	m.openConversation(misdirectPublic, "") // C1's history hasn't arrived yet.
	if sel := m.selectedMessage(); sel != nil {
		t.Fatalf("message from %s selectable in C1", sel.ChannelID)
	}
	m.Update(tea.KeyPressMsg{Code: 't', Text: "t"})
	if m.threadOpen {
		t.Fatal("opened a thread from the previous channel")
	}
}

func TestDeleteAndReactKeepTheirTarget(t *testing.T) {
	m := misdirectModel(misdirectDM)
	mine := misdirectMsg("D1", "1.0", "me")
	m.Update(messagesLoadedMsg{channel: misdirectDM, messages: []store.Message{mine}})
	m.setFocus(focusTimeline)
	typeKeys(m, "d")
	m.Update(messagesLoadedMsg{channel: misdirectDM, messages: []store.Message{mine, misdirectMsg("D1", "2.0", "alice")}})
	if m.selectedMessage().TS != "2.0" {
		t.Fatal("test setup: selection should follow the newest message")
	}
	if m.modal != modalConfirmDelete || m.deleteTarget == nil || m.deleteTarget.ts != "1.0" {
		t.Fatalf("delete target = %+v", m.deleteTarget)
	}
	if out := m.renderModal(); !strings.Contains(out, "text from me") {
		t.Fatalf("confirmation should show the message being deleted:\n%s", out)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})

	typeKeys(m, "+")
	m.Update(messagesLoadedMsg{channel: misdirectDM, messages: []store.Message{mine, misdirectMsg("D1", "2.0", "alice"), misdirectMsg("D1", "3.0", "alice")}})
	if m.reactTarget == nil || m.reactTarget.ts != "2.0" {
		t.Fatalf("react target = %+v", m.reactTarget)
	}
}

func TestTriageReplyKeepsRecipient(t *testing.T) {
	pub := store.TriageItem{TeamID: "T1", ChannelID: "C1", ChannelName: "#public"}
	dm := store.TriageItem{TeamID: "T1", ChannelID: "D1", ChannelName: "@alice"}
	for name, next := range map[string][]store.TriageItem{
		"others left": {pub},
		"queue empty": {},
	} {
		t.Run(name, func(t *testing.T) {
			m := misdirectModel(misdirectPublic)
			m.draftsByKey = map[string]store.Draft{"T1/C1/": {Text: "public draft"}}
			m.triageMode = true
			m.Update(triageLoadedMsg{items: []store.TriageItem{pub, dm}})
			m.selectTriageIndex(1)
			typeKeys(m, "r")
			typeKeys(m, "private reply")

			m.Update(triageLoadedMsg{items: next}) // the DM was read on another device
			m.Update(messagesLoadedMsg{channel: misdirectPublic, messages: []store.Message{misdirectMsg("C1", "1.0", "bob")}})
			it := m.selectedTriageItem()
			if !m.triageReplyFocus || it == nil || it.ChannelID != "D1" {
				t.Fatalf("reply retargeted to %+v", it)
			}
			if got := m.composer.Value(); got != "private reply" {
				t.Fatalf("composer = %q", got)
			}
		})
	}
}

func TestLeavingTriageDropsItsDraft(t *testing.T) {
	m := misdirectModel(misdirectPublic)
	m.triageMode = true
	m.Update(triageLoadedMsg{items: []store.TriageItem{{TeamID: "T1", ChannelID: "D1", DraftText: "private draft"}}})
	m.exitTriageMode()
	if got := m.composer.Value(); got != "" {
		t.Fatalf("triage draft %q left in the composer for %s", got, m.activeChan.DisplayName)
	}
}
