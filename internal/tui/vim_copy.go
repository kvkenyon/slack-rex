package tui

import (
	"regexp"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/kvkenyon/slack-rex/internal/store"
	"github.com/rivo/uniseg"
)

type transcriptCopy struct {
	active *transcript
	prefix bool
	last   copyResult
	named  map[byte]copyResult
}

// Don't consume ordinary draft text or intercept Ctrl+C.
var copyBinding = regexp.MustCompile(`^(f([1-9]|1[0-2])|(alt|ctrl)\+[a-z])( [a-z])?$`)

func validCopyKey(key string) bool {
	return key == "" || (!strings.HasPrefix(key, "ctrl+c") && copyBinding.MatchString(key))
}

type copyResult struct {
	key      string
	Name     string
	Text     string
	Linewise bool
}

// Build from message bodies, not terminal cells: soft wraps, pane borders and
// timestamps must not become part of a text object or a multi-line yank.
func (m *Model) copyTranscript() *transcript {
	msgs, selected := m.messages, m.msgIdx
	thread := m.threadOpen && (m.focus == focusThread || m.focus == focusComposer || m.popoutMode || m.width-m.sidebarWidth() < 90)
	if thread {
		msgs, selected = m.threadMsgs, m.threadIdx
	}
	if m.activeChan == nil || selected < 0 || selected >= len(msgs) {
		return nil
	}
	t := &transcript{key: m.activeKey(), thread: thread, messages: append([]store.Message(nil), msgs...), selected: selected}
	t.top = m.timelineScroll
	if thread {
		t.top = m.threadScroll
	}
	for i, msg := range msgs {
		if msg.TeamID != m.activeChan.TeamID || msg.ChannelID != m.activeChan.ID ||
			(thread && msg.TS != m.threadTS && msg.ThreadTS != m.threadTS) {
			return nil
		}
		if i > 0 {
			t.cells = append(t.cells, "\n", "\n")
		}
		t.starts = append(t.starts, len(t.cells))
		if i == selected {
			t.pos = len(t.cells)
		}
		g := uniseg.NewGraphemes(extractMessageCopyText(msg, m.userByID, m.channelByID, &m.styles))
		for g.Next() {
			t.cells = append(t.cells, g.Str())
		}
	}
	if len(t.cells) == 0 {
		return nil
	}
	t.pos = min(t.pos, len(t.cells)-1)
	return t
}

func (m *Model) openTranscript() tea.Cmd {
	t := m.copyTranscript()
	if t == nil {
		return m.setStatus("No messages to copy")
	}
	m.copyMode.active = t
	m.sel = textSelection{}
	m.vim.pending = ""
	return m.setStatus("")
}

func isNamedRegister(name string) bool {
	return len(name) == 1 && (name[0] >= 'A' && name[0] <= 'Z' || name[0] >= 'a' && name[0] <= 'z')
}

func (m *Model) finishCopy(result copyResult) tea.Cmd {
	if result.key != m.activeKey() || result.Text == "" {
		return nil
	}
	if isNamedRegister(result.Name) {
		if !m.vim.enabled {
			return m.setStatus("Named registers need SLACK_REX_VIM=1. Use y to copy to the clipboard.")
		}
		if m.copyMode.named == nil {
			m.copyMode.named = make(map[byte]copyResult)
		}
		name := strings.ToLower(result.Name)
		if prev, ok := m.copyMode.named[name[0]]; ok && prev.key == result.key && result.Name != name {
			if prev.Linewise {
				prev.Text += "\n"
			}
			result.Text = prev.Text + result.Text
			result.Linewise = prev.Linewise || result.Linewise
		}
		m.copyMode.named[name[0]] = result
		return m.setStatus("Copied to register " + name)
	}
	if m.vim.enabled {
		m.copyMode.last = result
		m.vim.register, m.vim.linewise = result.Text, result.Linewise
	}
	return m.yankTextCmd(result.Text, "selection")
}
