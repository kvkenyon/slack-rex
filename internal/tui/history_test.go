package tui

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/kvkenyon/slack-rex/internal/rpc"
	"github.com/kvkenyon/slack-rex/internal/store"
)

// historyRPC serves one channel's history like the daemon does.
type historyRPC struct {
	msgs    []store.Message
	fail    error
	fetches int // pages asked for from Slack
	largest int // most messages sent in one reply
}

func (h *historyRPC) Subscribe(context.Context) (<-chan rpc.Event, error) { return nil, nil }

func (h *historyRPC) Call(_ context.Context, method string, params, dst any) error {
	raw, _ := json.Marshal(params)
	ch := store.Channel{TeamID: "T1", ID: "C1", DisplayName: "#eng", Kind: "channel"}
	var out any
	switch method {
	case "cached_messages":
		out = h.msgs[max(0, len(h.msgs)-60):]
	case "messages":
		var p rpc.MessagesParams
		_ = json.Unmarshal(raw, &p)
		page := h.msgs[max(0, len(h.msgs)-p.Limit):]
		h.largest = max(h.largest, len(page))
		out = rpc.MessagesResult{Channel: ch, Messages: page}
	case "messages_before":
		var p rpc.MessagesBeforeParams
		_ = json.Unmarshal(raw, &p)
		if !p.Cached {
			h.fetches++
			if h.fail != nil {
				return h.fail
			}
		}
		end := 0
		for end < len(h.msgs) && h.msgs[end].TS < p.Before {
			end++
		}
		start := max(0, end-p.Limit)
		h.largest = max(h.largest, end-start)
		out = rpc.MessagesBeforeResult{Channel: ch, Messages: h.msgs[start:end], HasMore: start > 0}
	default:
		return nil
	}
	raw, _ = json.Marshal(out)
	return json.Unmarshal(raw, dst)
}

// historyModel opens a channel with n messages, showing the newest ones.
func historyModel(t *testing.T, n int) (*Model, *historyRPC) {
	t.Helper()
	m := NewModel(Options{SocketPath: "test"})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	h := &historyRPC{msgs: channelHistory(n)}
	m.client = h
	m.openConversation(store.Channel{TeamID: "T1", ID: "C1", DisplayName: "#eng", Kind: "channel"}, "")
	for _, cmd := range m.loadMessagesCmd("T1", "C1", false)().(tea.BatchMsg) {
		m.Update(cmd())
	}
	m.View()
	return m, h
}

// pageLoad runs cmd and returns the page of older messages it loads.
func pageLoad(t *testing.T, cmd tea.Cmd) tea.Msg {
	t.Helper()
	pages := make(chan tea.Msg, 1)
	var run func(tea.Cmd)
	run = func(cmd tea.Cmd) {
		if cmd == nil {
			return
		}
		switch msg := cmd().(type) {
		case tea.BatchMsg:
			for _, c := range msg {
				go run(c) // status timers in the batch take seconds
			}
		case olderMessagesMsg:
			pages <- msg
		}
	}
	go run(cmd)
	select {
	case msg := <-pages:
		return msg
	case <-time.After(3 * time.Second):
		t.Fatal("no older messages were requested")
		return nil
	}
}

func press(m *Model, key rune) tea.Cmd {
	_, cmd := m.Update(tea.KeyPressMsg{Code: key, Text: string(key)})
	return cmd
}

func wheelUp(m *Model) tea.Cmd {
	_, cmd := m.handleMouseWheel(tea.MouseWheelMsg{X: 80, Y: 15, Button: tea.MouseWheelUp})
	return cmd
}

// screenRow finds the row showing text, or -1.
func screenRow(m *Model, text string) int {
	return slices.IndexFunc(strings.Split(ansi.Strip(m.View().Content), "\n"), func(l string) bool {
		return strings.HasSuffix(strings.TrimRight(l, " │┃"), text)
	})
}

func requireContiguous(t *testing.T, m *Model, h *historyRPC, first int) {
	t.Helper()
	want := h.msgs[first:]
	if !slices.EqualFunc(m.messages, want, func(a, b store.Message) bool { return a.TS == b.TS }) {
		t.Fatalf("timeline has %d messages, want the %d from message %d on", len(m.messages), len(want), first)
	}
}

func TestGoingUpLoadsOlderMessages(t *testing.T) {
	m, h := historyModel(t, 200)
	requireContiguous(t, m, h, 140)

	load := press(m, 'g')
	m.View()
	if press(m, 'k') != nil {
		t.Fatal("started a second load while one is running")
	}
	row := screenRow(m, "message 141")
	if row < 0 {
		t.Fatal("message 141 should be on screen")
	}
	m.Update(pageLoad(t, load))
	requireContiguous(t, m, h, 40)
	if got := m.messages[m.msgIdx].Text; got != "message 140" {
		t.Fatalf("selection moved to %q", got)
	}
	if got := screenRow(m, "message 141"); got != row {
		t.Fatalf("message 141 moved from row %d to %d", row, got)
	}

	press(m, 'k')
	if got := m.messages[m.msgIdx].Text; got != "message 139" {
		t.Fatalf("k went to %q, want message 139", got)
	}

	m.Update(pageLoad(t, press(m, 'g')))
	requireContiguous(t, m, h, 0)
	press(m, 'g')
	if m.older.loadingBefore != "" || h.fetches != 2 {
		t.Fatalf("asked again after reaching the first message (%d fetches)", h.fetches)
	}
}

func TestWheelLoadsOlderMessagesOnce(t *testing.T) {
	m, h := historyModel(t, 200)
	var loads []tea.Cmd
	for m.timelineScroll != 0 {
		if cmd := wheelUp(m); cmd != nil {
			loads = append(loads, cmd)
		}
		m.View()
	}
	if len(loads) != 1 {
		t.Fatalf("scrolling to the top started %d loads, want 1", len(loads))
	}
	row := screenRow(m, "message 142")
	m.Update(pageLoad(t, loads[0]))
	if got := screenRow(m, "message 142"); row < 0 || got != row {
		t.Fatalf("message 142 moved from row %d to %d", row, got)
	}
	requireContiguous(t, m, h, 40)
}

func TestWheelLoadsOlderMessagesWhenTimelineFitsScreen(t *testing.T) {
	m, h := historyModel(t, 100)
	m.messages = m.messages[len(m.messages)-2:]
	m.msgIdx = 1
	m.msgCacheRev++
	m.View()
	m.Update(pageLoad(t, wheelUp(m)))
	requireContiguous(t, m, h, 0)
}

func TestOlderMessagesFailureCanBeRetried(t *testing.T) {
	m, h := historyModel(t, 200)
	h.fail = errors.New("offline")
	m.Update(pageLoad(t, press(m, 'g')))
	if !strings.Contains(m.errLine, "offline") {
		t.Fatalf("error not shown: %q", m.errLine)
	}
	requireContiguous(t, m, h, 140)
	h.fail = nil
	m.Update(pageLoad(t, press(m, 'g')))
	requireContiguous(t, m, h, 40)
}

func TestLateOlderPageIsIgnoredInAnotherChannel(t *testing.T) {
	m, _ := historyModel(t, 200)
	page := pageLoad(t, press(m, 'g'))
	m.openConversation(store.Channel{TeamID: "T1", ID: "C2", DisplayName: "#ops", Kind: "channel"}, "")
	other := []store.Message{{TeamID: "T1", ChannelID: "C2", TS: "1700000001.000100", Text: "ops"}}
	m.Update(messagesLoadedMsg{seq: m.channelSeq, channel: *m.activeChan, messages: other})
	m.Update(page)
	if len(m.messages) != 1 {
		t.Fatalf("another channel's page was added: %d messages", len(m.messages))
	}
}

// A live message reloads the timeline while the user reads history.
func TestReloadKeepsOlderMessages(t *testing.T) {
	m, h := historyModel(t, 1400)
	for len(m.messages) < 1260 {
		m.Update(pageLoad(t, press(m, 'g')))
		m.View()
	}
	requireContiguous(t, m, h, 140)
	sel, row := m.messages[m.msgIdx].TS, screenRow(m, "message 241")

	all := channelHistory(1401)
	h.msgs, h.largest = all, 0
	m.Update(m.loadMessagesCmd("T1", "C1", false)())
	requireContiguous(t, m, h, 140)
	if m.messages[m.msgIdx].TS != sel || row < 0 || screenRow(m, "message 241") != row {
		t.Fatal("the reload moved the user's place")
	}
	if h.largest > reloadPageSize {
		t.Fatalf("a reply held %d messages, limit %d", h.largest, reloadPageSize)
	}

	// Deleting the first message shown must not leave it behind.
	h.msgs = slices.Delete(slices.Clone(all), 140, 141)
	m.Update(m.loadMessagesCmd("T1", "C1", false)())
	requireContiguous(t, m, h, 140)

	// A page that arrives while a reload runs stays.
	reload := m.loadMessagesCmd("T1", "C1", false)()
	m.Update(pageLoad(t, press(m, 'g')))
	m.View()
	m.Update(reload)
	requireContiguous(t, m, h, 40)
}
