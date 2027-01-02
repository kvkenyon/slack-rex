package tui

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/kvkenyon/slack-rex/internal/rpc"
	"github.com/kvkenyon/slack-rex/internal/store"
)

type previewClient struct {
	*rpc.Client
	cacheErr error
}

func (c previewClient) Call(_ context.Context, method string, params, dst any) error {
	p := params.(rpc.MessagesParams)
	if p.TeamID != "T1" || p.Channel != "C1" {
		return errors.New("wrong destination")
	}
	switch method {
	case "cached_messages":
		if c.cacheErr != nil {
			return c.cacheErr
		}
		*dst.(*[]store.Message) = []store.Message{misdirectMsg("C1", "1.0", "cached")}
	case "messages":
		if !p.Refresh {
			return errors.New("first visit lost its refresh")
		}
		*dst.(*rpc.MessagesResult) = rpc.MessagesResult{Channel: misdirectPublic}
	default:
		return errors.New("unexpected method")
	}
	return nil
}

func switchToPublic(t *testing.T, m *Model) tea.BatchMsg {
	t.Helper()
	m.openConversation(misdirectPublic, "")
	cmds, ok := m.loadMessagesCmd("T1", "C1", false)().(tea.BatchMsg)
	if !ok || len(cmds) != 2 {
		t.Fatal("expected independent cache and history requests")
	}
	return cmds
}

func TestChannelPreviewBeforeHistory(t *testing.T) {
	m := misdirectModel(misdirectDM)
	m.client = previewClient{}
	m.messages = []store.Message{misdirectMsg("D1", "1.0", "private")}
	m.timelineScroll, m.timelineManualScroll = 10, true
	cmds := switchToPublic(t, m)
	if m.timelineManualScroll || m.timelineScroll != -1 {
		t.Fatal("inherited the previous channel's scroll position")
	}
	if len(m.messages) != 0 || !strings.Contains(m.View().Content, "Loading messages") {
		t.Fatal("old timeline still visible under new channel heading")
	}
	// Run the preview while the normal history response is withheld.
	m.Update(cmds[0]())
	if len(m.messages) != 1 || m.messages[0].ChannelID != "C1" || !strings.Contains(m.View().Content, "refreshing") {
		t.Fatal("missing cached timeline")
	}
	m.setFocus(focusComposer)
	typeKeys(m, "unfinished")
	m.Update(cmds[1]())
	if len(m.messages) != 0 || m.errLine != "" || m.composer.Value() != "unfinished" {
		t.Fatal("authoritative empty history must clear preview and preserve typing")
	}
}

func TestLatePreviewDoesNotResurrectDeletedMessages(t *testing.T) {
	m := misdirectModel(misdirectDM)
	m.client = previewClient{}
	cmds := switchToPublic(t, m)
	m.Update(cmds[1]())
	m.Update(cmds[0]())
	if len(m.messages) != 0 {
		t.Fatal("late preview replaced newer history")
	}
}

func TestLatePreviewAfterRoundTrip(t *testing.T) {
	m := misdirectModel(misdirectDM)
	m.client = previewClient{}
	cmds := switchToPublic(t, m)
	other := misdirectPublic
	other.TeamID = "T2"
	m.openConversation(other, "")
	m.openConversation(misdirectPublic, "")
	m.Update(cmds[0]())
	if len(m.messages) != 0 {
		t.Fatal("previous visit populated the new timeline")
	}
	m.Update(cmds[1]())
	if !strings.Contains(m.View().Content, "Loading messages") {
		t.Fatal("previous visit's history ended the new visit")
	}
}

func TestChannelPreviewWithOlderDaemon(t *testing.T) {
	m := misdirectModel(misdirectDM)
	m.client = previewClient{cacheErr: errors.New("unknown RPC")}
	cmds := switchToPublic(t, m)
	m.Update(cmds[0]())
	m.Update(cmds[1]())
	if m.errLine != "" || strings.Contains(m.View().Content, "Loading messages") {
		t.Fatal("unsupported preview should fall back to normal history")
	}
}

func TestOlderPageDuringChannelPreview(t *testing.T) {
	m := misdirectModel(misdirectDM)
	h := &historyRPC{msgs: channelHistory(200)}
	m.client = h
	first := switchToPublic(t, m)
	m.Update(first[0]())
	m.View()
	late := pageLoad(t, press(m, 'g'))

	// The same channel and page boundary recur after switching away and back.
	m.openConversation(misdirectDM, "")
	second := switchToPublic(t, m)
	m.Update(second[0]())
	m.View()
	load := press(m, 'g')
	if load == nil {
		t.Fatal("previous visit blocked paging from the new preview")
	}
	m.View()
	m.Update(late)
	requireContiguous(t, m, h, 140)
	m.Update(pageLoad(t, load))
	m.View()
	// The initial history request must preserve the page we just loaded.
	m.Update(second[1]())
	requireContiguous(t, m, h, 40)
}
