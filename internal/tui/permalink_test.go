package tui

import (
	"context"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/kvkenyon/slack-rex/internal/demo"
	"github.com/kvkenyon/slack-rex/internal/store"
)

func TestCopySelectedPermalink(t *testing.T) {
	srv, err := demo.Start(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	m := NewModel(Options{SocketPath: srv.SocketPath()})
	m.activeChan = &store.Channel{ID: "C01DEPLOY", TeamID: "T01DEMO"}
	m.messages = []store.Message{{TS: "1700.1", Text: "https://example.org"}}
	m.threadMsgs = []store.Message{{TS: "1700.1", ThreadTS: "1700.1"}, {TS: "1700.2", ThreadTS: "1700.1"}}
	m.msgIdx = 0
	const root = "https://acme-eng.slack.com/archives/C01DEPLOY/p17001"
	for _, tc := range []struct {
		thread bool
		index  int
		want   string
	}{
		{false, 0, root}, {true, 0, root}, {true, 1, "https://acme-eng.slack.com/archives/C01DEPLOY/p17002?thread_ts=1700.1&cid=C01DEPLOY"},
	} {
		m.focus = focusTimeline
		if tc.thread {
			m.focus = focusThread
		}
		m.threadIdx = tc.index
		_, cmd := m.handleKey(tea.KeyPressMsg{Code: 'y', Mod: tea.ModCtrl})
		if cmd == nil {
			t.Fatal("missing permalink command")
		}
		m.threadIdx = 0
		if got := cmd(); got != permalinkMsg(tc.want) {
			t.Fatalf("got %#v, want %q", got, tc.want)
		}
	}
}
