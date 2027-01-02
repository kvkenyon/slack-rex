package tui

import (
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/kvkenyon/slack-rex/internal/rex"
	"github.com/kvkenyon/slack-rex/internal/rpc"
	"github.com/kvkenyon/slack-rex/internal/store"
)

func TestScrollAndComposerIntegrity(t *testing.T) {
	m := NewModel(Options{SocketPath: "test"})
	m.Update(tea.WindowSizeMsg{Width: 220, Height: 60})
	m.channels = []store.Channel{
		{TeamID: "T1", ID: "C1", DisplayName: "#general", Kind: "channel", UnreadCount: 1},
		{TeamID: "T1", ID: "C2", DisplayName: "#engineering", Kind: "channel", UnreadCount: 2, LastRead: "1797526800.000000"},
	}
	ch := m.channels[1]
	m.activeChan = &ch

	imgBlock := json.RawMessage(`{"type":"image","image_url":"https://example.com/demo.gif","alt_text":"ship it","title":{"type":"plain_text","text":"ship it"}}`)
	richStrike := json.RawMessage(`{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"🖼️ strikethrough ❤️ ⚠️ ","style":{"strike":true}},{"type":"link","url":"https://example.com/pr/42","text":"🖼️ emoji link ❤️"}]},{"type":"rich_text_preformatted","elements":[{"type":"text","text":"build failed: unexpected status from POST request to registry.example.com/token: 429 Too Many Requests: rate limit exceeded for current IP address"}]}]}`)
	linearBlock := json.RawMessage(`{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"attachment_mention","url":"https://linear.app/acme/issue/ENG-101","text":"ENG-101: Launch v2 renderer","product_name":"Linear"},{"type":"text","text":"\nReady for review!"}]}]}`)

	msgs := []store.Message{
		{TS: "1797520001.000100", AuthorName: "Alice", Text: "Old message with ~🖼️ strike~ and <https://example.com|⚠️ warning link>"},
		{TS: "1797526733.268899", AuthorName: "Bob", Blocks: []json.RawMessage{imgBlock}, Reactions: []store.Reaction{{Name: "heart", Count: 1}}},
		{TS: "1797526750.000100", AuthorName: "Carol", Blocks: []json.RawMessage{richStrike}, ReplyCount: 9, ThreadTS: "1797526750.000100"},
		{TS: "1797526780.000100", AuthorName: "Dave", Blocks: []json.RawMessage{linearBlock}},
		{TS: "1797526900.000100", AuthorName: "Eve", Text: "First unread message after divider :rolling_on_the_floor_laughing:"},
		{
			TS:         "1797526950.000100",
			AuthorName: "Eve",
			Text:       "Screenshot of the new layout:",
			Files: []store.FileAttachment{
				{ID: "F1", Name: "screenshot.jpg", Mimetype: "image/jpeg", Filetype: "jpg"},
			},
		},
	}
	for i := 0; i < 30; i++ {
		msgs = append(msgs, store.Message{
			TS:         fmt.Sprintf("1797527%03d.000100", i),
			AuthorName: "CI Bot",
			Text:       "Scroll test message with emoji ❤️ 🖼️ ⚠️ and long token " + strings.Repeat("x", 90),
		})
	}

	m.messages = msgs
	m.msgIdx = len(msgs) - 1
	m.focus = focusTimeline
	m.rebuildSidebarRows()

	dummyImg := image.NewRGBA(image.Rect(0, 0, 200, 160))
	m.inlineImages["F1"] = &inlineImageState{
		key:  "F1",
		img:  dummyImg,
		cols: 20,
		rows: 12,
	}

	verify := func(step string) {
		v := m.View()
		lines := strings.Split(v.Content, "\n")
		if len(lines) != m.height {
			t.Fatalf("%s: len(lines)=%d want %d", step, len(lines), m.height)
		}
		plain := ansi.Strip(v.Content)
		if !strings.Contains(plain, "Message #") {
			t.Fatalf("%s: COMPOSER DISAPPEARED! last 6 lines:\n%s", step, strings.Join(lines[len(lines)-6:], "\n"))
		}
		if c := strings.Count(plain, "New Messages"); c > 1 {
			t.Fatalf("%s: New Messages count=%d", step, c)
		}
		if c := strings.Count(plain, "UNREAD CHANNELS"); c > 1 {
			t.Fatalf("%s: UNREAD CHANNELS count=%d", step, c)
		}
		for li, l := range lines {
			aw := ansi.StringWidth(l)
			pw := ansi.StringWidth(ansi.Strip(l))
			if aw != pw {
				t.Fatalf("%s line %d: grapheme split aw=%d pw=%d raw=%q", step, li, aw, pw, l)
			}
			if aw > m.width {
				t.Fatalf("%s line %d: width %d > %d", step, li, aw, m.width)
			}
		}
		for _, im := range v.Images {
			if im.Clip == nil || im.Clip.Empty() {
				t.Fatalf("%s: inline image missing viewport Clip: %+v", step, im)
			}
		}
	}

	verify("initial")
	// Press 'i' -> insert mode, then 'Esc' -> timeline mode, then mouse wheel up/down.
	m.Update(tea.KeyPressMsg{Code: 'i', Text: "i"})
	verify("after-i")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	verify("after-esc")
	for i := 0; i < 40; i++ {
		m.Update(tea.MouseWheelMsg{X: 100, Y: 30, Button: tea.MouseWheelUp})
		verify("wheel-up")
	}
	for i := 0; i < 40; i++ {
		m.Update(tea.MouseWheelMsg{X: 100, Y: 30, Button: tea.MouseWheelDown})
		verify("wheel-down")
	}
	// Regression: scrolling down past bottom while an older message is selected must NEVER bounce back up!
	m.msgIdx = 2
	m.timelineManualScroll = false
	m.timelineScroll = 0
	_ = m.View()
	prevScroll := 0
	for i := 0; i < 60; i++ {
		m.Update(tea.MouseWheelMsg{X: 100, Y: 30, Button: tea.MouseWheelDown})
		_ = m.View()
		cur := m.timelineScroll
		if cur < 0 {
			cur = m.timelineMaxScroll
		}
		if cur < prevScroll {
			t.Fatalf("scroll wheel bounced backwards at tick %d: cur=%d < prev=%d (max=%d)", i, cur, prevScroll, m.timelineMaxScroll)
		}
		prevScroll = cur
	}
	if m.timelineScroll != -1 {
		t.Fatalf("expected scroll pinned at bottom (-1), got %d", m.timelineScroll)
	}

	for i := 0; i < len(msgs); i++ {
		m.Update(tea.KeyPressMsg{Code: 'k', Text: "k"})
		verify("key-k")
	}
	for i := 0; i < len(msgs); i++ {
		m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
		verify("key-j")
	}
}

func TestRenderIntegrityAcrossSizes(t *testing.T) {
	m := NewModel(Options{SocketPath: "test"})
	m.sidebarShown = true
	m.unreadsOnly = false
	m.channels = []store.Channel{
		{TeamID: "T1", ID: "C1", DisplayName: "#engineering", Kind: "channel", UnreadCount: 3, LastRead: "1797526800.000000"},
		{TeamID: "T1", ID: "C2", DisplayName: "#very-long-muted-channel-name-test", Kind: "channel", IsMuted: true, UnreadCount: 5},
		{TeamID: "T1", ID: "D1", DisplayName: "@Alex 🔋", Kind: "dm", UnreadCount: 1},
	}
	ch := m.channels[0]
	m.activeChan = &ch
	m.rebuildSidebarRows()

	imgBlock := json.RawMessage(`{"type":"image","image_url":"https://example.com/meme.gif","alt_text":"works on my machine","title":{"type":"plain_text","text":"works on my machine"}}`)
	msgs := []store.Message{
		{TS: "1797520001.000100", AuthorName: "Alice", Text: "Old message with ~🖼️ strike~ and <https://example.com|⚠️ warning link>"},
		{TS: "1797526733.268899", AuthorName: "Bob", Blocks: []json.RawMessage{imgBlock}, Reactions: []store.Reaction{{Name: "heart", Count: 1}}},
		{TS: "1797526900.000100", AuthorName: "Carol", Text: "Unread message :rocket:"},
		{
			TS:         "1797526950.000100",
			AuthorName: "Carol",
			Text:       "Attached demo image:",
			Files: []store.FileAttachment{
				{ID: "F1", Name: "demo.png", Mimetype: "image/png", Filetype: "png"},
			},
		},
	}
	for i := 0; i < 12; i++ {
		msgs = append(msgs, store.Message{
			TS:         fmt.Sprintf("1797527%03d.000100", i),
			AuthorName: "Bot",
			Text:       "Message with emoji ❤️ 🖼️ ⚠️ and long token " + strings.Repeat("x", 90),
		})
	}
	m.messages = msgs
	m.inlineImages["F1"] = &inlineImageState{
		key:  "F1",
		img:  image.NewRGBA(image.Rect(0, 0, 200, 120)),
		cols: 20,
		rows: 8,
	}
	m.focus = focusTimeline

	for _, dims := range [][2]int{{240, 70}, {120, 36}, {80, 24}} {
		m.width = dims[0]
		m.height = dims[1]
		m.timelineScroll = -1
		m.timelineManualScroll = false
		order := make([]int, 0, len(msgs)*2)
		for i := len(msgs) - 1; i >= 0; i-- {
			order = append(order, i)
		}
		for i := 0; i < len(msgs); i++ {
			order = append(order, i)
		}
		for _, idx := range order {
			m.msgIdx = idx
			v := m.View()
			lines := strings.Split(v.Content, "\n")
			if len(lines) != m.height {
				t.Fatalf("%dx%d idx=%d: len(lines)=%d, want %d", m.width, m.height, idx, len(lines), m.height)
			}
			strippedAll := ansi.Strip(v.Content)
			if !strings.Contains(strippedAll, "Message #") {
				t.Fatalf("%dx%d idx=%d: composer missing!", m.width, m.height, idx)
			}
			if c := strings.Count(strippedAll, "New Messages"); c > 1 {
				t.Fatalf("%dx%d idx=%d: New Messages appeared %d times", m.width, m.height, idx, c)
			}
			if c := strings.Count(strippedAll, "UNREAD CHANNELS"); c > 1 {
				t.Fatalf("%dx%d idx=%d: UNREAD CHANNELS appeared %d times", m.width, m.height, idx, c)
			}
			for li, l := range lines {
				ansiW := ansi.StringWidth(l)
				plainW := ansi.StringWidth(ansi.Strip(l))
				if ansiW != plainW {
					t.Fatalf("%dx%d idx=%d line=%d: ANSI grapheme split detected! ansiW=%d plainW=%d raw=%q",
						m.width, m.height, idx, li, ansiW, plainW, l)
				}
				if ansiW > m.width {
					t.Fatalf("%dx%d idx=%d line=%d: width=%d > m.width=%d stripped=%q",
						m.width, m.height, idx, li, ansiW, m.width, ansi.Strip(l))
				}
				if li > 0 && li < m.height-2 {
					st := ansi.Strip(l)
					if !strings.HasSuffix(st, "│") {
						t.Fatalf("%dx%d idx=%d line=%d: missing right border! width=%d tail=%q",
							m.width, m.height, idx, li, ansiW, st[max(0, len(st)-20):])
					}
				}
			}
		}
	}
}

func TestTerminalWidthsAndTruncation(t *testing.T) {
	st := defaultStyles()
	hl := rex.Hyperlink("https://example.com/demo.gif", st.renderLink("🖼️ works on my machine", false))
	if w1, w2 := ansi.StringWidth(hl), ansi.StringWidth(ansi.Strip(hl)); w1 != w2 {
		t.Fatalf("renderLink split grapheme cluster: ansiW=%d plainW=%d raw=%q", w1, w2, hl)
	}
	sk := st.renderStrike("🖼️ strike ❤️ ⚠️")
	if w1, w2 := ansi.StringWidth(sk), ansi.StringWidth(ansi.Strip(sk)); w1 != w2 {
		t.Fatalf("renderStrike split grapheme cluster: ansiW=%d plainW=%d raw=%q", w1, w2, sk)
	}
}

func TestSenderAvatarDecodingAndPlacement(t *testing.T) {
	// Write a rectangular 60x40 opaque PNG and verify PrepareAvatarImage center-crops to 40x40 with rounded corners.
	src := image.NewNRGBA(image.Rect(0, 0, 60, 40))
	for y := 0; y < 40; y++ {
		for x := 0; x < 60; x++ {
			src.SetNRGBA(x, y, color.NRGBA{R: 80, G: 140, B: 220, A: 255})
		}
	}
	avPath := filepath.Join(t.TempDir(), "avatar.png")
	f, err := os.Create(avPath)
	if err != nil {
		t.Fatalf("create avatar.png: %v", err)
	}
	if err := png.Encode(f, src); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	_ = f.Close()

	avImg, err := PrepareAvatarImage(avPath)
	if err != nil {
		t.Fatalf("PrepareAvatarImage: %v", err)
	}
	if b := avImg.Bounds(); b.Dx() != 40 || b.Dy() != 40 {
		t.Fatalf("expected 40x40 square avatar, got %dx%d", b.Dx(), b.Dy())
	}
	if _, _, _, a := avImg.At(0, 0).RGBA(); a != 0 {
		t.Fatalf("expected rounded corner (0,0) to be transparent, got alpha=%d", a)
	}
	if _, _, _, a := avImg.At(20, 20).RGBA(); a != 0xffff {
		t.Fatalf("expected center (20,20) to be opaque, got alpha=%d", a)
	}

	// Render timeline with both a human user avatar (from userByID) and a bot/app avatar (from msg.AvatarURL).
	m := NewModel(Options{SocketPath: "test"})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	ch := store.Channel{TeamID: "T1", ID: "C1", DisplayName: "#engineering", Kind: "channel"}
	m.channels = []store.Channel{ch}
	m.activeChan = &ch
	m.userByID["U1"] = store.User{ID: "U1", DisplayName: "Alice", AvatarURL: "https://example.com/alice.png"}
	m.messages = []store.Message{
		{TS: "1797520001.000100", UserID: "U1", AuthorName: "Alice", Text: "Hello from human"},
		{TS: "1797520010.000100", UserID: "U1", AuthorName: "Alice", Text: "Grouped follow-up should NOT repeat avatar"},
		{TS: "1797520020.000100", BotID: "B1", AuthorName: "GitHub", AvatarURL: "https://example.com/github.png", Text: "PR merged"},
	}
	m.avatars["https://example.com/alice.png"] = &avatarState{img: avImg}
	m.avatars["https://example.com/github.png"] = &avatarState{img: avImg}
	m.focus = focusTimeline

	v := m.View()
	var gotKeys []string
	for _, im := range v.Images {
		if strings.HasPrefix(im.Key, "avatar:") {
			if im.Width != 2 || im.Height != 1 {
				t.Fatalf("unexpected avatar box size: %+v", im)
			}
			if im.Clip == nil || im.Clip.Empty() {
				t.Fatalf("avatar image missing Clip rect: %+v", im)
			}
			gotKeys = append(gotKeys, im.Key)
		}
	}
	if len(gotKeys) != 2 {
		t.Fatalf("expected exactly 2 avatar placements (Alice + GitHub, not grouped msg), got %v", gotKeys)
	}
	// Modal open must hide avatar overlays.
	m.modal = modalHelp
	vModal := m.View()
	if len(vModal.Images) != 0 {
		t.Fatalf("expected 0 images while modal is open, got %d", len(vModal.Images))
	}
}

func TestSidebarRapidMarkReadAndMuteHidesUnreads(t *testing.T) {
	m := NewModel(Options{SocketPath: "test"})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.unreadsOnly = true
	m.channels = []store.Channel{
		{TeamID: "T1", ID: "C1", DisplayName: "#alerts", Kind: "channel", UnreadCount: 3, MentionCount: 2},
		{TeamID: "T1", ID: "C2", DisplayName: "#dev", Kind: "channel", UnreadCount: 2},
		{TeamID: "T1", ID: "C3", DisplayName: "#general", Kind: "channel", UnreadCount: 1},
	}
	active := m.channels[0]
	m.activeChan = &active
	m.focus = focusSidebar
	m.rebuildSidebarRows()

	if got := m.unreadChannelCount(); got != 3 {
		t.Fatalf("initial unreadChannelCount = %d, want 3", got)
	}

	// Muting #alerts (even with MentionCount > 0) must immediately hide it from Unreads.
	m.Update(tea.KeyPressMsg{Code: 'M', Text: "M"})
	if got := m.unreadChannelCount(); got != 2 {
		t.Fatalf("after muting #alerts, unreadChannelCount = %d, want 2", got)
	}
	if sel := m.selectedSidebarChannel(); sel == nil || sel.ID != "C2" {
		t.Fatalf("expected cursor on next unread C2, got %+v", sel)
	}

	// Pressing 'm' twice in a row without pressing Enter must mark C2 then C3 read cleanly.
	m.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
	if got := m.unreadChannelCount(); got != 1 {
		t.Fatalf("after first m, unreadChannelCount = %d, want 1", got)
	}
	m.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
	if got := m.unreadChannelCount(); got != 0 {
		t.Fatalf("after second m, unreadChannelCount = %d, want 0", got)
	}
}

func TestPopoutChannelEscClosesThread(t *testing.T) {
	// Popped-out channel (without --thread) must allow Esc to close an opened thread drawer.
	m := NewModel(Options{SocketPath: "test", Channel: "C1"})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.threadOpen = true
	m.threadTS = "1700000001.000100"
	m.focus = focusThread

	// h moves focus from thread -> timeline, and l moves focus back timeline -> thread.
	m.Update(tea.KeyPressMsg{Code: 'h', Text: "h"})
	if m.focus != focusTimeline {
		t.Fatalf("expected h to move focus to timeline, got %v", m.focus)
	}
	m.Update(tea.KeyPressMsg{Code: 'l', Text: "l"})
	if m.focus != focusThread {
		t.Fatalf("expected l to move focus back to open thread, got %v", m.focus)
	}

	m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if m.threadOpen || m.threadTS != "" || m.focus != focusTimeline {
		t.Fatalf("Esc failed to close thread in popped-out channel: open=%v ts=%q focus=%v", m.threadOpen, m.threadTS, m.focus)
	}

	// Popped-out dedicated thread (--channel + --thread) stays pinned on Esc.
	m2 := NewModel(Options{SocketPath: "test", Channel: "C1", ThreadTS: "1700000001.000100"})
	m2.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m2.focus = focusThread
	m2.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if !m2.threadOpen {
		t.Fatalf("dedicated thread popout should remain open on Esc")
	}
}

func TestNavigationBackAndForwardFromSearchJump(t *testing.T) {
	// Simulate being in a popped-out channel (#battery-chat), searching into #general,
	// then pressing 'b' (Back) and 'B' (Forward).
	m := NewModel(Options{SocketPath: "test", Channel: "C_BAT"})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	bat := store.Channel{TeamID: "T1", ID: "C_BAT", DisplayName: "#battery-chat", Kind: "channel"}
	gen := store.Channel{TeamID: "T1", ID: "C_GEN", DisplayName: "#general", Kind: "channel"}
	m.channelByID["C_BAT"] = bat
	m.channelByID["C_GEN"] = gen
	m.activeChan = &bat
	m.threadOpen = true
	m.threadTS = "1700000001.000100"
	m.focus = focusThread

	// Open search modal and jump to a hit in #general.
	m.modal = modalSearch
	m.modalInput.SetValue("deploy")
	m.searchRes = []store.Message{{TeamID: "T1", ChannelID: "C_GEN", TS: "1700000099.000100", Text: "deploy"}}
	m.searchIdx = 0
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	// Simulate messagesLoadedMsg arriving for #general.
	m.Update(messagesLoadedMsg{seq: m.channelSeq, channel: gen, messages: []store.Message{{TeamID: "T1", ChannelID: "C_GEN", TS: "1700000099.000100", Text: "deploy"}}})
	if m.activeChan == nil || m.activeChan.ID != "C_GEN" {
		t.Fatalf("expected activeChan C_GEN after search jump, got %+v", m.activeChan)
	}

	// Press 'b' to go back to #battery-chat (restoring its open thread too!).
	m.Update(tea.KeyPressMsg{Code: 'b', Text: "b"})
	if m.activeChan == nil || m.activeChan.ID != "C_BAT" || !m.threadOpen || m.threadTS != "1700000001.000100" {
		t.Fatalf("expected back to restore #battery-chat + thread, got chan=%+v threadOpen=%v ts=%q", m.activeChan, m.threadOpen, m.threadTS)
	}

	// Press 'B' to go forward back to #general.
	m.Update(tea.KeyPressMsg{Code: 'B', Text: "B"})
	if m.activeChan == nil || m.activeChan.ID != "C_GEN" {
		t.Fatalf("expected forward to return to #general, got %+v", m.activeChan)
	}
}

func TestAutoClearStatusYankSelectionAndSettings(t *testing.T) {
	m := NewModel(Options{SocketPath: "test"})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	ch := store.Channel{TeamID: "T1", ID: "C1", DisplayName: "#engineering", Kind: "channel"}
	m.channels = []store.Channel{ch}
	m.channelByID["C1"] = ch
	m.activeChan = &ch
	m.userByID["U1"] = store.User{ID: "U1", DisplayName: "Alice"}
	m.messages = []store.Message{
		{TS: "1797520001.000100", UserID: "U1", AuthorName: "Alice", Text: "Hello <@U1> see https://example.com/pr/9"},
	}
	m.focus = focusTimeline

	// 1. Auto-clearing status toast ignores stale sequence numbers and clears on matching seq.
	_ = m.setStatus("First toast")
	seq1 := m.statusSeq
	_ = m.setStatus("Second toast")
	seq2 := m.statusSeq
	m.Update(clearStatusMsg{seq: seq1})
	if m.statusLine != "Second toast" {
		t.Fatalf("stale clearStatusMsg cleared newer toast: got %q", m.statusLine)
	}
	m.Update(clearStatusMsg{seq: seq2})
	if m.statusLine != "" {
		t.Fatalf("matching clearStatusMsg should reset statusLine, got %q", m.statusLine)
	}

	// 2. Vim yank extraction resolves mentions, links, and rich_text blocks without panicking (even with nil styles).
	richMsg := store.Message{
		TS:         "1797520002.000100",
		UserID:     "U1",
		AuthorName: "Alice",
		Text:       "Hello <@U1> see https://example.com/pr/9",
		Blocks: []json.RawMessage{
			json.RawMessage(`{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"Check "},{"type":"user","user_id":"U1"},{"type":"text","text":" "},{"type":"link","url":"https://example.com/pr/9","text":"PR #9"},{"type":"text","text":" "},{"type":"text","text":"go test","style":{"code":true}}]}]}`),
		},
		Attachments: []store.Attachment{
			{AuthorName: "GitHub", Title: "PR #9", TitleLink: "https://example.com/pr/9", Footer: "repo"},
		},
	}
	gotText := extractMessageCopyText(richMsg, m.userByID, m.channelByID, nil)
	if !strings.Contains(gotText, "@Alice") || !strings.Contains(gotText, "PR #9") {
		t.Fatalf("expected resolved @Alice and PR #9 in yanked rich_text message, got %q", gotText)
	}
	altText, altLabel := extractMessageAltCopyText(richMsg, m.userByID, m.channelByID, &m.styles)
	if altText != "https://example.com/pr/9" || altLabel != "link" {
		t.Fatalf("unexpected alt yank: text=%q label=%q", altText, altLabel)
	}

	// 3. Mouse drag selection extracts exact text and preserves highlight line widths.
	_ = m.View()
	targetY := -1
	for y, line := range m.lastScreenLines {
		if strings.Contains(ansi.Strip(line), "Hello @Alice") {
			targetY = y
			break
		}
	}
	if targetY < 0 {
		t.Fatalf("could not find rendered message line in screen buffer")
	}
	sel := textSelection{
		active: true,
		startX: m.timelineRect.x1 + 4,
		startY: targetY,
		endX:   m.timelineRect.x1 + 16,
		endY:   targetY,
		bounds: m.timelineRect,
	}
	extracted := extractSelectedText(m.lastScreenLines, sel)
	if !strings.Contains(extracted, "Hello") {
		t.Fatalf("expected drag selection to extract Hello, got %q", extracted)
	}
	highlighted := applySelectionHighlight(m.lastScreenLines, sel)
	if ansi.StringWidth(highlighted[targetY]) != ansi.StringWidth(m.lastScreenLines[targetY]) {
		t.Fatalf("selection highlight changed line width: %d vs %d", ansi.StringWidth(highlighted[targetY]), ansi.StringWidth(m.lastScreenLines[targetY]))
	}

	// 4. Settings screen opens via ',', toggles values, renders cleanly, and closes via Esc.
	m.Update(tea.KeyPressMsg{Code: ',', Text: ","})
	if m.modal != modalSettings {
		t.Fatalf("expected modalSettings on ',', got %v", m.modal)
	}
	v := m.View()
	if !strings.Contains(ansi.Strip(v.Content), "Copy on mouse drag") {
		t.Fatalf("Settings modal missing expected entries")
	}
	if !m.cfg.CopyOnSelect {
		t.Fatalf("expected CopyOnSelect default true")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.cfg.CopyOnSelect {
		t.Fatalf("expected Enter to toggle CopyOnSelect off")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if m.modal != modalNone {
		t.Fatalf("expected Esc to close Settings modal")
	}
}

func TestSidebarPresenceAppsCollapsibleAndFuzzyFilter(t *testing.T) {
	m := NewModel(Options{SocketPath: "test"})
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m.unreadsOnly = false
	m.workspaces = []rpc.WorkspaceStatus{{TeamID: "T1", TeamName: "Acme", UserID: "U_ME"}}
	m.userByID["U_ME"] = store.User{ID: "U_ME", DisplayName: "Me"}
	m.userByID["U_ON"] = store.User{ID: "U_ON", DisplayName: "Tyler"}
	m.userByID["U_OFF"] = store.User{ID: "U_OFF", DisplayName: "Ian"}
	m.userByID["U_BOT"] = store.User{ID: "U_BOT", DisplayName: "Linear", IsBot: true}
	m.presenceByUser["U_ON"] = "active"
	m.presenceByUser["U_OFF"] = "away"

	recentTS := fmt.Sprintf("%d.000100", time.Now().Add(-2*time.Hour).Unix())
	staleTS := fmt.Sprintf("%d.000100", time.Now().Add(-60*24*time.Hour).Unix())
	m.channels = []store.Channel{
		{TeamID: "T1", ID: "C1", DisplayName: "#engineering-internal", Kind: "channel", LatestTS: recentTS},
		{TeamID: "T1", ID: "C2", DisplayName: "#office-move", Kind: "private", IsPrivate: true, LatestTS: recentTS},
		{TeamID: "T1", ID: "C_OLD", DisplayName: "#ancient-project", Kind: "channel", LatestTS: staleTS},
		{TeamID: "T1", ID: "D_OFF", DisplayName: "@Ian", Kind: "dm", DMUserID: "U_OFF", LatestTS: recentTS},
		{TeamID: "T1", ID: "D_ON", DisplayName: "@Tyler", Kind: "dm", DMUserID: "U_ON", LatestTS: recentTS},
		{TeamID: "T1", ID: "D_BOT", DisplayName: "@Linear", Kind: "dm", DMUserID: "U_BOT", LatestTS: recentTS},
		{TeamID: "T1", ID: "G1", DisplayName: "Josh, Tyler", Kind: "mpim", LatestTS: recentTS},
		{TeamID: "T1", ID: "G_OLD", DisplayName: "Old, Group", Kind: "mpim"},
	}
	m.activeChan = &m.channels[0]
	m.focus = focusSidebar
	m.rebuildSidebarRows()

	v := m.View()
	plain := ansi.Strip(v.Content)
	if strings.Contains(plain, "Filter conversations") {
		t.Fatalf("filter bar should stay hidden until '/' is pressed:\n%s", plain)
	}
	if !strings.Contains(plain, "Acme") || !strings.Contains(plain, "APPS") || !strings.Contains(plain, "DIRECT MESSAGES") {
		t.Fatalf("expected organized workspace header, DIRECT MESSAGES, and APPS sections:\n%s", plain)
	}
	if strings.Contains(plain, "#ancient-project") || strings.Contains(plain, "Old, Group") {
		t.Fatalf("stale 30d+ conversations should be tucked in collapsed OLDER section by default:\n%s", plain)
	}
	if !strings.Contains(plain, "▸ OLDER (30d+) (2)") {
		t.Fatalf("expected collapsed OLDER (30d+) (2) section:\n%s", plain)
	}
	if !strings.Contains(plain, "● Tyler") || !strings.Contains(plain, "○ Ian") {
		t.Fatalf("expected online (●) and away (○) presence dots:\n%s", plain)
	}
	if !strings.Contains(plain, "● 1") {
		t.Fatalf("expected online count in DIRECT MESSAGES header:\n%s", plain)
	}
	// Online Tyler must appear before away Ian.
	if strings.Index(plain, "● Tyler") > strings.Index(plain, "○ Ian") {
		t.Fatalf("expected online user Tyler sorted ahead of away user Ian")
	}

	// Collapsing CHANNELS section hides its items and shows collapsed count.
	clickSidebarLabel(t, m, "▾ CHANNELS")
	plainCollapsed := ansi.Strip(m.View().Content)
	if !strings.Contains(plainCollapsed, "▸ CHANNELS (2)") {
		t.Fatalf("expected collapsed CHANNELS (2) header:\n%s", plainCollapsed)
	}
	clickSidebarLabel(t, m, "▸ CHANNELS")

	// Neovim-style live sidebar filter ('/' in sidebar -> fuzzy match finds even stale conversations!).
	m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	if !m.sidebarFiltering {
		t.Fatalf("expected '/' in sidebar to activate live sidebar filter")
	}
	for _, r := range "anc" {
		m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	if got := m.selectableSidebarCount(); got != 1 {
		t.Fatalf("expected 1 filtered match for 'anc', got %d", got)
	}
	if sel := m.selectedSidebarChannel(); sel == nil || sel.ID != "C_OLD" {
		t.Fatalf("expected filtered stale channel C_OLD, got %+v", sel)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if m.sidebarFiltering || m.sidebarFilter.Value() != "" {
		t.Fatalf("expected Esc to exit and clear sidebar filter")
	}
}

func TestMutedChannelsHiddenFromSidebarAndUnmutedInSettings(t *testing.T) {
	m := NewModel(Options{SocketPath: "test"})
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m.unreadsOnly = false
	recentTS := fmt.Sprintf("%d.000100", time.Now().Add(-1*time.Hour).Unix())
	m.channels = []store.Channel{
		{TeamID: "T1", ID: "C1", DisplayName: "#general", Kind: "channel", LatestTS: recentTS},
		{TeamID: "T1", ID: "C2", DisplayName: "#noisy-alerts", Kind: "channel", IsMuted: true, UnreadCount: 12, LatestTS: recentTS},
		{TeamID: "T1", ID: "C3", DisplayName: "#secret-muted", Kind: "private", IsPrivate: true, IsMuted: true, LatestTS: recentTS},
	}
	m.activeChan = &m.channels[0]
	m.rebuildSidebarRows()

	// Muted channels must be completely hidden from the sidebar (no MUTED section either).
	plain := ansi.Strip(m.View().Content)
	if strings.Contains(plain, "#noisy-alerts") || strings.Contains(plain, "secret-muted") || strings.Contains(plain, "MUTED") {
		t.Fatalf("muted channels must be hidden from sidebar:\n%s", plain)
	}
	if got := m.selectableSidebarCount(); got != 1 {
		t.Fatalf("expected only 1 visible unmuted channel in sidebar, got %d", got)
	}

	// Open Settings -> navigate to "Muted channels" -> open sub-view.
	m.Update(tea.KeyPressMsg{Code: ',', Text: ","})
	if m.modal != modalSettings {
		t.Fatalf("expected modalSettings, got %v", m.modal)
	}
	settingsPlain := ansi.Strip(m.View().Content)
	if !strings.Contains(settingsPlain, "Muted channels") || !strings.Contains(settingsPlain, "2 channels") {
		t.Fatalf("expected Settings to show 2 muted channels:\n%s", settingsPlain)
	}
	// Move down twice to "Muted channels" (index 2) and press Enter.
	m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.settingsMutedView {
		t.Fatalf("expected Enter on Muted channels to open muted list sub-view")
	}
	mutedPlain := ansi.Strip(m.View().Content)
	if !strings.Contains(mutedPlain, "#noisy-alerts") || !strings.Contains(mutedPlain, "secret-muted") || !strings.Contains(mutedPlain, "[ Unmute ]") {
		t.Fatalf("expected muted channels list in Settings:\n%s", mutedPlain)
	}

	// Press Enter to unmute the first muted channel (#noisy-alerts).
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := len(m.mutedChannelsList()); got != 1 {
		t.Fatalf("expected 1 remaining muted channel after unmute, got %d", got)
	}
	if got := m.selectableSidebarCount(); got != 2 {
		t.Fatalf("expected unmuted channel to immediately return to sidebar (count 2), got %d", got)
	}

	// Esc returns from Muted Channels sub-view back to main Settings, second Esc closes Settings.
	m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if m.modal != modalSettings || m.settingsMutedView {
		t.Fatalf("expected first Esc to return to main Settings view, got modal=%v mutedView=%v", m.modal, m.settingsMutedView)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if m.modal != modalNone {
		t.Fatalf("expected second Esc to close Settings modal")
	}
}

func TestSidebarNaturalViewportScroll(t *testing.T) {
	m := NewModel(Options{SocketPath: "test"})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 20})
	m.unreadsOnly = false
	recentTS := fmt.Sprintf("%d.000100", time.Now().Add(-1*time.Hour).Unix())
	for i := 0; i < 30; i++ {
		m.channels = append(m.channels, store.Channel{
			TeamID:      "T1",
			ID:          fmt.Sprintf("C%02d", i),
			DisplayName: fmt.Sprintf("#chan-%02d", i),
			Kind:        "channel",
			LatestTS:    recentTS,
		})
	}
	m.activeChan = &m.channels[0]
	m.focus = focusSidebar
	m.rebuildSidebarRows()
	_ = m.View()

	// Jump to bottom ('G'): viewport should scroll to the bottom.
	m.Update(tea.KeyPressMsg{Code: 'G', Text: "G"})
	_ = m.View()
	bottomScroll := m.sidebarScroll
	if bottomScroll == 0 {
		t.Fatalf("expected sidebar to scroll down when jumping to bottom")
	}

	// Move up 3 items with 'k': cursor must walk up inside the viewport without scrolling!
	for i := 0; i < 3; i++ {
		m.Update(tea.KeyPressMsg{Code: 'k', Text: "k"})
		_ = m.View()
		if m.sidebarScroll != bottomScroll {
			t.Fatalf("step %d: expected sidebarScroll to stay anchored at %d while walking up inside viewport, got %d", i+1, bottomScroll, m.sidebarScroll)
		}
	}

	// Keep walking up past the top edge of the viewport: sidebarScroll must decrease.
	for i := 0; i < m.sidebarMaxRows; i++ {
		m.Update(tea.KeyPressMsg{Code: 'k', Text: "k"})
		_ = m.View()
	}
	if m.sidebarScroll >= bottomScroll {
		t.Fatalf("expected sidebarScroll to move up once cursor passed top edge (got %d vs %d)", m.sidebarScroll, bottomScroll)
	}
}

func TestAgnosticUnreadFeedThreadsAndChannels(t *testing.T) {
	m := NewModel(Options{SocketPath: "test"})
	m.client = nil // unit test without live socket
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m.unreadsOnly = true
	m.focus = focusSidebar

	chEng := store.Channel{TeamID: "T1", ID: "C1", DisplayName: "#engineering", Kind: "channel", UnreadCount: 1, LatestTS: "1700001000.000100"}
	chOps := store.Channel{TeamID: "T1", ID: "C2", DisplayName: "#ops", Kind: "channel", LatestTS: "1700000500.000100"}
	dmAlice := store.Channel{TeamID: "T1", ID: "D1", DisplayName: "@Alice", Kind: "dm", UnreadCount: 2, LatestTS: "1700003000.000100"}
	m.channels = []store.Channel{chEng, chOps, dmAlice}
	m.channelByID = map[string]store.Channel{"C1": chEng, "C2": chOps, "D1": dmAlice}

	thMention := store.UnreadThread{
		TeamID: "T1", ChannelID: "C2", ChannelName: "#ops", ChannelKind: "channel",
		ThreadTS: "1700000100.000100", LatestReply: "1700004000.000100",
		UnreadCount: 2, MentionCount: 1, RootText: "Rollback plan for worker",
	}
	thNormal := store.UnreadThread{
		TeamID: "T1", ChannelID: "C1", ChannelName: "#engineering", ChannelKind: "channel",
		ThreadTS: "1700000200.000100", LatestReply: "1700002000.000100",
		UnreadCount: 3, RootText: "Database migration timing",
	}
	m.unreadThreads = []store.UnreadThread{thMention, thNormal}
	m.unreadThreadByKey = map[string]store.UnreadThread{
		"T1/C2/1700000100.000100": thMention,
		"T1/C1/1700000200.000100": thNormal,
	}
	m.activeChan = &chEng
	m.messages = []store.Message{
		{TeamID: "T1", ChannelID: "C1", TS: "1700000200.000100", ThreadTS: "1700000200.000100", AuthorName: "Bob", Text: "Database migration timing", ReplyCount: 4},
	}
	m.rebuildSidebarRows()

	// Total unread feed count: 2 unread channels/DMs + 2 unread threads = 4.
	if got := m.selectableSidebarCount(); got != 4 {
		t.Fatalf("expected 4 items in agnostic Unreads feed, got %d", got)
	}
	if got := m.unreadChannelCount(); got != 4 {
		t.Fatalf("expected unread badge count 4, got %d", got)
	}

	plain := ansi.Strip(m.View().Content)
	if !strings.Contains(plain, "🧵") || !strings.Contains(plain, "UNREADS") || !strings.Contains(plain, "MENTIONS") {
		t.Fatalf("expected agnostic MENTIONS + UNREADS feed with thread icon:\n%s", plain)
	}
	if !strings.Contains(plain, "● 3 new") {
		t.Fatalf("expected inline unread thread highlight on parent message in timeline:\n%s", plain)
	}

	// Row 0 is the mention thread (thMention). Pressing Enter opens C2 AND jumps straight into the thread!
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.activeChan == nil || m.activeChan.ID != "C2" {
		t.Fatalf("expected Enter on unread thread to switch to parent channel C2, got %+v", m.activeChan)
	}
	if !m.threadOpen || m.threadTS != "1700000100.000100" || m.focus != focusThread {
		t.Fatalf("expected Enter on unread thread to open & focus thread drawer, got open=%v ts=%q focus=%v", m.threadOpen, m.threadTS, m.focus)
	}
	if got := len(m.unreadThreads); got != 1 {
		t.Fatalf("expected opening unread thread to mark it read (1 remaining), got %d", got)
	}

	// Next, focus sidebar, select remaining unread thread (thNormal), and press 'm' to mark it read without opening.
	m.setFocus(focusSidebar)
	// Order in UNREADS by recency: dmAlice (3000) -> thNormal (2000) -> chEng (1000).
	m.sidebarIdx = 1
	m.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
	if got := len(m.unreadThreads); got != 0 {
		t.Fatalf("expected 'm' on unread thread in sidebar to mark it read (0 remaining), got %d", got)
	}
}

func TestTypingNoticeExpiryAndThreadDrawerHidesReplyCount(t *testing.T) {
	m := NewModel(Options{SocketPath: "test"})
	m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	ch1 := store.Channel{TeamID: "T1", ID: "C1", DisplayName: "#general", Kind: "channel"}
	ch2 := store.Channel{TeamID: "T1", ID: "C2", DisplayName: "#ops", Kind: "channel"}
	m.channels = []store.Channel{ch1, ch2}
	m.channelByID = map[string]store.Channel{"C1": ch1, "C2": ch2}
	m.userByID["U1"] = store.User{ID: "U1", DisplayName: "Alice"}
	m.activeChan = &ch1

	// Typing event shows in footer for C1.
	_, cmd := m.Update(daemonEventMsg{ev: rpc.Event{Type: "typing", TeamID: "T1", ChannelID: "C1", UserID: "U1"}})
	if cmd == nil {
		t.Fatalf("expected typing event to schedule auto-clear timer")
	}
	if !strings.Contains(m.footerText(), "Alice is typing") {
		t.Fatalf("expected footer to show typing notice, got %q", m.footerText())
	}

	// Switching to C2 immediately hides C1's typing notice.
	m.activeChan = &ch2
	if strings.Contains(m.footerText(), "Alice is typing") {
		t.Fatalf("expected switching channels to hide C1's typing notice, got %q", m.footerText())
	}

	// Back on C1, clearTypingMsg expires the notice cleanly.
	m.activeChan = &ch1
	m.Update(clearTypingMsg{seq: m.typingSeq})
	if m.typingNotice != "" || strings.Contains(m.footerText(), "Alice is typing") {
		t.Fatalf("expected clearTypingMsg to clear typing notice, got %q", m.typingNotice)
	}

	// Incoming message from typing user clears the notice immediately too.
	m.Update(daemonEventMsg{ev: rpc.Event{Type: "typing", TeamID: "T1", ChannelID: "C1", UserID: "U1"}})
	m.Update(daemonEventMsg{ev: rpc.Event{Type: "message", TeamID: "T1", ChannelID: "C1", UserID: "U1", TS: "1700005000.000100"}})
	if m.typingNotice != "" {
		t.Fatalf("expected message from typing user to clear typingNotice, got %q", m.typingNotice)
	}

	// Thread drawer must NOT render the "1 reply (press t)" hint inside the thread pane.
	parent := store.Message{
		TeamID: "T1", ChannelID: "C1", TS: "1700001000.000100", ThreadTS: "1700001000.000100",
		AuthorName: "Alice", Text: "Parent message", ReplyCount: 1,
	}
	reply := store.Message{
		TeamID: "T1", ChannelID: "C1", TS: "1700001100.000100", ThreadTS: "1700001000.000100",
		AuthorName: "Bob", Text: "Reply inside thread",
	}
	m.messages = []store.Message{parent}
	m.threadOpen = true
	m.threadTS = parent.TS
	m.threadMsgs = []store.Message{parent, reply}
	m.msgCacheRev++

	threadPane := ansi.Strip(m.renderThreadPane(80, 60, 30))
	if strings.Contains(threadPane, "press t") || strings.Contains(threadPane, "1 reply") {
		t.Fatalf("thread drawer should not show reply count / press t hint:\n%s", threadPane)
	}
	timelinePane := ansi.Strip(m.renderTimelinePane(0, 80, 30))
	if !strings.Contains(timelinePane, "1 reply") {
		t.Fatalf("main timeline should still show reply count hint:\n%s", timelinePane)
	}
}

func TestComposerAutocompleteAndWireExpansion(t *testing.T) {
	m := NewModel(Options{SocketPath: "test"})
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	chEng := store.Channel{TeamID: "T1", ID: "C1", Name: "engineering", DisplayName: "#engineering", Kind: "channel"}
	chOps := store.Channel{TeamID: "T1", ID: "C2", Name: "ops-alerts", DisplayName: "#ops-alerts", Kind: "private", IsPrivate: true}
	m.channels = []store.Channel{chEng, chOps}
	m.channelByID = map[string]store.Channel{"C1": chEng, "C2": chOps}
	m.userByID["U1"] = store.User{TeamID: "T1", ID: "U1", Name: "alice", RealName: "Alice Johnson", DisplayName: "Alice"}
	m.userByID["U2"] = store.User{TeamID: "T1", ID: "U2", Name: "bob", RealName: "Bob Smith", DisplayName: "Bob"}
	m.presenceByUser["U1"] = "active"
	m.activeChan = &chEng
	m.setFocus(focusComposer)

	// 1. Typing "Hey @al" opens Mentions autocomplete with Alice first; Tab accepts readable "@Alice " and records "<@U1>".
	for _, r := range "Hey @al" {
		m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	if !m.acActive || m.acTrigger != '@' || len(m.acItems) == 0 {
		t.Fatalf("expected active '@' autocomplete popup, got active=%v trigger=%q items=%d", m.acActive, m.acTrigger, len(m.acItems))
	}
	popup := ansi.Strip(m.renderComposer(80, false))
	if !strings.Contains(popup, "Mentions") || !strings.Contains(popup, "@Alice") {
		t.Fatalf("expected Mentions popup with @Alice:\n%s", popup)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if m.acActive {
		t.Fatalf("expected Tab to accept and close autocomplete popup")
	}
	if got := m.composer.Value(); got != "Hey @Alice " {
		t.Fatalf("expected readable composer value 'Hey @Alice ', got %q", got)
	}

	// 2. Typing "#op" opens Channels popup; Enter accepts "#ops-alerts " (without sending!) and records "<#C2|ops-alerts>".
	for _, r := range "check #op" {
		m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	if !m.acActive || m.acTrigger != '#' || len(m.acItems) == 0 {
		t.Fatalf("expected active '#' autocomplete popup")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.focus != focusComposer {
		t.Fatalf("Enter while autocomplete is open must accept suggestion, not send message")
	}
	if !strings.Contains(m.composer.Value(), "#ops-alerts ") {
		t.Fatalf("expected '#ops-alerts ' inserted, got %q", m.composer.Value())
	}

	// 3. Typing ":rock" opens Emojis popup; Enter inserts 🚀.
	for _, r := range ":rock" {
		m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	if !m.acActive || m.acTrigger != ':' || len(m.acItems) == 0 {
		t.Fatalf("expected active ':' emoji autocomplete popup")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if !strings.Contains(m.composer.Value(), "🚀") {
		t.Fatalf("expected 🚀 inserted from emoji autocomplete, got %q", m.composer.Value())
	}

	// 4. Wire expansion converts readable mentions/channels into Slack wire format on send!
	expanded := m.expandComposerWireTokens(strings.TrimSpace(m.composer.Value()))
	if !strings.Contains(expanded, "<@U1>") || !strings.Contains(expanded, "<#C2|ops-alerts>") {
		t.Fatalf("expected Slack wire tokens in expanded text, got %q", expanded)
	}

	// 5. Esc dismisses popup while keeping focus inside composer.
	for _, r := range "@b" {
		m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	if !m.acActive {
		t.Fatalf("expected '@' popup to reopen for '@b'")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if m.acActive || m.focus != focusComposer {
		t.Fatalf("expected first Esc to dismiss autocomplete while staying in composer, active=%v focus=%v", m.acActive, m.focus)
	}
}

func TestTelescopeSplitSearchModal(t *testing.T) {
	m := NewModel(Options{SocketPath: "test"})
	m.client = nil
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	ch := store.Channel{TeamID: "T1", ID: "C0AUK2YHZUG", DisplayName: "#ai-tools", Kind: "channel"}
	m.channels = []store.Channel{ch}
	m.channelByID = map[string]store.Channel{"C0AUK2YHZUG": ch}
	m.activeChan = &ch

	m.modal = modalSearch
	m.searchMode = "hybrid"
	m.searchSemanticProvider = "ollama · nomic-embed-text"
	m.searchIndexedCount = 120
	m.searchTotalCount = 120
	m.modalInput.SetValue("terminal browser")
	m.searchRes = []store.Message{
		{
			TeamID: "T1", ChannelID: "C0AUK2YHZUG", ChannelName: "#ai-tools",
			TS: "1700001000.000100", AuthorName: "Tyler Mann",
			Text:        "`terminal-browser` is a fun one too with split panes",
			MatchSource: "hybrid",
		},
	}

	plain := ansi.Strip(m.View().Content)
	if strings.Contains(plain, "C0AUK2YHZUG") {
		t.Fatalf("search pane must show resolved #ai-tools name, not raw channel ID:\n%s", plain)
	}
	if !strings.Contains(plain, "#ai-tools") || !strings.Contains(plain, "Hybrid") || !strings.Contains(plain, "Semantic") || !strings.Contains(plain, "Tyler Mann") {
		t.Fatalf("expected Telescope search pane with channel name, mode tabs, and preview:\n%s", plain)
	}
	if !strings.Contains(plain, "│") {
		t.Fatalf("expected 2-column split separator in Telescope search pane:\n%s", plain)
	}

	// Tab cycles search mode: hybrid -> local -> semantic -> remote.
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if m.activeSearchMode() != "local" {
		t.Fatalf("expected Tab to switch to local mode, got %q", m.activeSearchMode())
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if m.activeSearchMode() != "semantic" {
		t.Fatalf("expected second Tab to switch to semantic mode, got %q", m.activeSearchMode())
	}
}

func TestAgentHandoffAndLiveDraftBack(t *testing.T) {
	// 1. Composer autocomplete no longer hijacks @ai — @ only completes Slack users/broadcasts.
	if trig, _, _, ok := detectAutocompleteTrigger("@ai summarize"); ok && trig == 'A' {
		t.Fatalf("expected @ai composer hack to be completely removed")
	}

	// 2. Handoff brief includes selected message marker, links, exact draft command, and user voice samples.
	ch := store.Channel{TeamID: "T1", TeamName: "Acme", ID: "C1", DisplayName: "#engineering", Kind: "channel"}
	msgs := []store.Message{
		{TeamID: "T1", ChannelID: "C1", TS: "1700001000.000100", UserID: "U1", AuthorName: "Kevin", Text: "yeah looks good, merging now"},
		{TeamID: "T1", ChannelID: "C1", TS: "1700001005.000200", UserID: "U2", AuthorName: "Alice", Text: "Can you check https://github.com/acme/repo/pull/42 before deploy?"},
	}
	brief := buildAgentHandoffBrief(handoffInput{
		SlackBin: "/usr/local/bin/slack-rex",
		Channel:  ch,
		IsThread: true,
		ThreadTS: "1700001000.000100",
		SelTS:    "1700001005.000200",
		SelfID:   "U1",
		SelfName: "Kevin",
		Messages: msgs,
	})
	for _, want := range []string{
		"# Slack Handoff (Thread)",
		"Channel: #engineering",
		"/usr/local/bin/slack-rex draft --team T1 --thread 1700001000.000100 C1",
		"https://github.com/acme/repo/pull/42",
		"<<< SELECTED MESSAGE",
		"yeah looks good, merging now",
	} {
		if !strings.Contains(brief, want) {
			t.Fatalf("expected handoff brief to contain %q, got:\n%s", want, brief)
		}
	}

	// 3. Agent CLI argv shapes per agent.
	if got := buildAgentArgv("claude", "/bin/claude", "hi"); len(got) != 2 || got[0] != "/bin/claude" || got[1] != "hi" {
		t.Fatalf("unexpected claude argv: %+v", got)
	}
	if got := buildAgentArgv("agy", "/bin/agy", "hi"); len(got) != 3 || got[1] != "-i" || got[2] != "hi" {
		t.Fatalf("unexpected agy argv: %+v", got)
	}
	if got := buildAgentArgv("opencode", "/bin/opencode", "hi"); len(got) != 3 || got[1] != "--prompt" {
		t.Fatalf("unexpected opencode argv: %+v", got)
	}

	// 4. Live draft-back: when an agent stages a draft via `slack-rex draft`, bootstrapMsg
	// auto-populates an empty composer on the active channel without clobbering active typing.
	m := NewModel(Options{SocketPath: "test"})
	m.client = nil
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m.channels = []store.Channel{ch}
	m.channelByID = map[string]store.Channel{"C1": ch}
	m.activeChan = &ch
	m.messages = msgs

	m.Update(bootstrapMsg{
		channels: []store.Channel{ch},
		drafts: []store.Draft{
			{TeamID: "T1", ChannelID: "C1", ThreadTS: "", Text: "Checked PR #42 — LGTM, good to deploy!", Source: "agent"},
		},
	})
	if got := m.composer.Value(); got != "Checked PR #42 — LGTM, good to deploy!" {
		t.Fatalf("expected live agent draft to populate empty composer, got %q", got)
	}

	// If user is typing something else, a subsequent draft update must NOT clobber their composer.
	m.composer.SetValue("wait hold on")
	m.Update(bootstrapMsg{
		channels: []store.Channel{ch},
		drafts: []store.Draft{
			{TeamID: "T1", ChannelID: "C1", ThreadTS: "", Text: "Updated agent draft", Source: "agent"},
		},
	})
	if got := m.composer.Value(); got != "wait hold on" {
		t.Fatalf("expected non-empty composer not to be clobbered, got %q", got)
	}
}

func TestPriorityTriageAndZenMode(t *testing.T) {
	m := NewModel(Options{SocketPath: "test"})
	m.client = nil
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})

	// 1. Open Priority Triage (T) and load ranked items across P0, P1, P3.
	m.Update(tea.KeyPressMsg{Code: 'T', Text: "T"})
	if !m.triageMode {
		t.Fatalf("expected 'T' to enter Priority Triage mode")
	}
	m.Update(triageLoadedMsg{items: []store.TriageItem{
		{TeamID: "T1", ChannelID: "C1", ChannelName: "#eng", Kind: "channel", Tier: "P0", TierLabel: "URGENT", Score: 130, Reasons: []string{"@you", "question"}, UnreadCount: 1, MentionCount: 1, Preview: "Can you check this?"},
		{TeamID: "T1", ChannelID: "D1", ChannelName: "@Alice", Kind: "dm", Tier: "P1", TierLabel: "REPLY NEEDED", Score: 90, Reasons: []string{"1:1 DM"}, UnreadCount: 2, Preview: "Quick sync?"},
		{TeamID: "T1", ChannelID: "C_BOT", ChannelName: "#ci-alerts", Kind: "channel", Tier: "P3", TierLabel: "BOTS / LOW", Score: 5, Reasons: []string{"bot"}, IsBot: true, UnreadCount: 4, Preview: "Build passed"},
	}})

	rendered := ansi.Strip(m.renderTriageView(140, 38))
	for _, want := range []string{"Priority Triage", "P0 URGENT", "#eng", "P3 BOTS / LOW", "#ci-alerts"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("expected triage view to contain %q, got:\n%s", want, rendered)
		}
	}

	// 2. Pressing 'e' clears the top item and auto-advances to the next item.
	m.Update(tea.KeyPressMsg{Code: 'e', Text: "e"})
	if len(m.triageItems) != 2 || m.triageCleared != 1 || m.triageItems[0].ChannelID != "D1" {
		t.Fatalf("expected 'e' to mark done & auto-advance, items=%+v cleared=%d", m.triageItems, m.triageCleared)
	}

	// 3. Pressing 'E' sweeps all P3 / Bot items in one shot.
	m.Update(tea.KeyPressMsg{Code: 'E', Text: "E"})
	if len(m.triageItems) != 1 || m.triageSwept != 1 || m.triageItems[0].ChannelID != "D1" {
		t.Fatalf("expected 'E' to sweep bot items, items=%+v swept=%d", m.triageItems, m.triageSwept)
	}

	// 4. Pressing '1' quick-acks with 👍 and clears the last item -> Inbox Zero!
	m.Update(tea.KeyPressMsg{Code: '1', Text: "1"})
	if len(m.triageItems) != 0 || m.triageAcked != 1 {
		t.Fatalf("expected '1' quick-ack to clear last item, items=%d acked=%d", len(m.triageItems), m.triageAcked)
	}
	zeroView := ansi.Strip(m.renderTriageView(140, 38))
	if !strings.Contains(zeroView, "All caught up!") {
		t.Fatalf("expected Inbox Zero summary in triage view:\n%s", zeroView)
	}

	// 5. Zen Mode modal ('Z') + Zen state pill in footer.
	m.Update(tea.KeyPressMsg{Code: 'Z', Text: "Z"})
	if m.modal != modalZen {
		t.Fatalf("expected 'Z' to open Zen modal, got %v", m.modal)
	}
	zenModal, _ := m.renderZenModal()
	if !strings.Contains(ansi.Strip(zenModal), "Zen / Focus Mode") {
		t.Fatalf("unexpected zen modal render: %s", zenModal)
	}
	m.modal = modalNone
	m.exitTriageMode()
	m.Update(zenSetResultMsg{res: rpc.ZenResult{Active: true, Until: time.Now().Add(45 * time.Minute).Unix()}})
	if !m.zenActive {
		t.Fatalf("expected zenActive=true after zenSetResultMsg")
	}
	m.statusLine = ""
	if !strings.Contains(ansi.Strip(m.footerText()), "ZEN") {
		t.Fatalf("expected ZEN pill in footer, got %q", ansi.Strip(m.footerText()))
	}
}
