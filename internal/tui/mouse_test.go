package tui

import (
	"image"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/kvkenyon/slack-rex/internal/store"
)

func TestMouseClickingAcrossUI(t *testing.T) {
	m := NewModel(Options{SocketPath: "test"})
	m.width = 120
	m.height = 36
	m.sidebarShown = true
	m.channels = []store.Channel{
		{TeamID: "T1", ID: "D1", DisplayName: "@Alice", Kind: "dm", UnreadCount: 2},
		{TeamID: "T1", ID: "C1", DisplayName: "#eng", Kind: "channel", UnreadCount: 1},
		{TeamID: "T1", ID: "C2", DisplayName: "#quiet", Kind: "channel", UnreadCount: 0},
	}
	ch := m.channels[0]
	m.activeChan = &ch
	m.messages = []store.Message{
		{TeamID: "T1", ChannelID: "D1", TS: "1700000001.000100", AuthorName: "Alice", Text: "First message"},
		{TeamID: "T1", ChannelID: "D1", TS: "1700000500.000100", AuthorName: "Bob", Text: "Second message", ThreadTS: "1700000500.000100", ReplyCount: 2},
	}
	m.rebuildSidebarRows()
	_ = m.View() // populate exact hit-boxes

	// 1. Click "All" tab in sidebar
	if !m.unreadsOnly {
		t.Fatal("expected unreadsOnly=true initially")
	}
	m.Update(tea.MouseClickMsg{X: m.sidebarTabAll.x1 + 1, Y: m.sidebarTabAll.y1, Button: tea.MouseLeft})
	if m.unreadsOnly {
		t.Fatal("clicking All tab should set unreadsOnly=false")
	}
	_ = m.View()

	// 2. Click a channel row in sidebar (#eng)
	var engY int
	for y, idx := range m.sidebarHitY {
		m.sidebarIdx = idx
		if c := m.selectedSidebarChannel(); c != nil && c.ID == "C1" {
			engY = y
			break
		}
	}
	if engY == 0 {
		t.Fatal("did not find #eng in sidebarHitY")
	}
	m.Update(tea.MouseClickMsg{X: 4, Y: engY, Button: tea.MouseLeft})
	if m.activeChan == nil || m.activeChan.ID != "C1" {
		t.Fatalf("clicking #eng should activate C1, got %+v", m.activeChan)
	}
	// The clickable message must belong to #eng, not the DM we just left.
	m.Update(messagesLoadedMsg{seq: m.channelSeq, channel: *m.activeChan, messages: []store.Message{
		{TeamID: "T1", ChannelID: "C1", TS: "1700000003.000100", Text: "Channel message"},
	}})
	_ = m.View()

	// 3. Click composer box -> focuses composer
	m.Update(tea.MouseClickMsg{X: m.composerRect.x1 + 5, Y: m.composerRect.y1 + 1, Button: tea.MouseLeft})
	if m.focus != focusComposer {
		t.Fatalf("clicking composer should focus composer, got %v", m.focus)
	}

	// 4. Click message 0 in timeline -> focuses timeline and selects msg 0
	var msg0Y int
	for y, idx := range m.timelineHitY {
		if idx == 0 {
			msg0Y = y
			break
		}
	}
	if msg0Y == 0 {
		t.Fatal("did not find msg 0 in timelineHitY")
	}
	m.Update(tea.MouseClickMsg{X: m.timelineRect.x1 + 5, Y: msg0Y, Button: tea.MouseLeft})
	if m.focus != focusTimeline || m.msgIdx != 0 {
		t.Fatalf("expected focusTimeline & msgIdx=0, got focus=%v msgIdx=%d", m.focus, m.msgIdx)
	}

	// 5. Open Visual Emoji Picker in insert mode and click the 2nd emoji (❤️ heart)
	m.emojiForInsert = true
	m.openModal(modalReact, "Filter…")
	_ = m.View()
	if len(m.modalItemHits) < 2 {
		t.Fatalf("expected emoji picker hit boxes, got %d", len(m.modalItemHits))
	}
	hit := m.modalItemHits[1]
	m.Update(tea.MouseClickMsg{X: hit.x1 + 1, Y: hit.y1, Button: tea.MouseLeft})
	if m.modal != modalNone || !strings.Contains(m.composer.Value(), "❤️") {
		t.Fatalf("expected ❤️ inserted and modal closed; modal=%v composer=%q", m.modal, m.composer.Value())
	}

	// 6. Fullscreen Zoom preview uses View.Images and clears completely on Esc
	m.previewName = "oat-cups.jpg"
	m.previewPath = "/tmp/oat-cups.jpg"
	m.previewImg = image.NewRGBA(image.Rect(0, 0, 100, 100))
	m.previewCols = 30
	m.previewRows = 15
	m.modal = modalImagePreview
	zv := m.View()
	if len(zv.Images) != 1 || zv.Images[0].Key != "zoom:/tmp/oat-cups.jpg" {
		t.Fatalf("expected 1 zoom tea.Image in modalImagePreview, got %+v", zv.Images)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if m.modal != modalNone {
		t.Fatalf("expected Esc to close modalImagePreview, got %v", m.modal)
	}
	afterZoom := m.View()
	for _, im := range afterZoom.Images {
		if strings.HasPrefix(im.Key, "zoom:") {
			t.Fatalf("zoom image leaked after closing modal: %+v", im)
		}
	}
}

func TestViewNeverExceedsTerminalHeight(t *testing.T) {
	m := NewModel(Options{SocketPath: "test"})
	m.channels = []store.Channel{
		{TeamID: "T1", ID: "C1", DisplayName: "#eng", Kind: "channel", UnreadCount: 5},
	}
	ch := m.channels[0]
	m.activeChan = &ch
	for i := 0; i < 20; i++ {
		m.messages = append(m.messages, store.Message{
			TeamID:     "T1",
			ChannelID:  "C1",
			TS:         "1700000001.000100",
			AuthorName: "Alice",
			Text:       strings.Repeat("word ", 60),
		})
	}
	m.rebuildSidebarRows()

	for _, sz := range [][2]int{{80, 24}, {120, 36}, {200, 55}, {65, 20}} {
		m.width = sz[0]
		m.height = sz[1]
		m.sidebarShown = sz[0] >= 72
		m.threadOpen = sz[0] >= 120
		m.threadMsgs = m.messages[:3]
		m.resizeComposer()
		view := m.View()
		if !view.AltScreen || view.MouseMode != tea.MouseModeCellMotion {
			t.Fatalf("expected AltScreen + MouseModeCellMotion on tea.View")
		}
		gotLines := len(strings.Split(view.Content, "\n"))
		if gotLines > sz[1] {
			t.Fatalf("size %dx%d: View() emitted %d lines (> %d)", sz[0], sz[1], gotLines, sz[1])
		}
	}
}
