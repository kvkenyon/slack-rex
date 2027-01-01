package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"os/exec"
	"strings"
	"time"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// A selection action is opt-in and separate from Slack's full-thread handoff.
// No message text goes into command arguments or a shell.
type selectionPrompt struct {
	selection     string
	input         textarea.Model
	vim           vimComposer
	preview, busy bool
	offset        int
	err           string
}

type selectionDone struct {
	prompt *selectionPrompt
	err    string
}

// An asynchronous clipboard result belongs to the question that requested it,
// even if the user closes the dialog before the clipboard responds.
type selectionPaste struct {
	prompt *selectionPrompt
	msg    tea.Msg
}

func (p *selectionPrompt) paste(msg tea.Msg) {
	if p.preview || p.busy {
		return
	}
	if p.vim.normal {
		p.vim.remember(snapshotOf(&p.input))
		p.vim.visual, p.vim.pending = false, ""
	}
	p.input, _ = p.input.Update(msg)
}

func (m *Model) actionKey(t *transcript, key string) bool {
	if m.copyAction == "" {
		return false
	}
	if key == "space" {
		key = " "
	}
	for _, binding := range m.copyActionKeys {
		binding = strings.Replace(binding, "space+", " ", 1)
		if !strings.HasPrefix(binding, t.pending+key) {
			continue
		}
		t.pending += key
		if t.pending == binding {
			t.pending = ""
			input := textarea.New()
			input.ShowLineNumbers = false
			input.Prompt = ""
			input.Placeholder = "Write a question…"
			input.SetVirtualCursor(true)
			input.EndOfBufferCharacter = ' '
			input.CharLimit = 8000
			input.Focus()
			t.action = &selectionPrompt{
				selection: t.selectedText(), input: input,
				vim: vimComposer{enabled: m.vim.enabled},
			}
		}
		return true
	}
	return false
}

func (m *Model) promptKey(msg tea.KeyPressMsg) tea.Cmd {
	t := m.copyMode.active
	p := t.action
	if p.busy {
		return nil
	}
	p.err = ""
	key := msg.String()
	switch key {
	case "esc", "ctrl+c":
		if p.preview {
			p.preview = false
		} else if key == "esc" && p.vim.enabled && p.vim.edit(&p.input, key) {
			p.input, _ = p.input.Update(tea.KeyPressMsg{})
		} else {
			t.action = nil
		}
	case "ctrl+p":
		p.preview = !p.preview
		p.offset = 0
	case "ctrl+y", "ctrl+s":
		if strings.TrimSpace(p.input.Value()) == "" {
			p.err = "Enter a question first"
			return nil
		}
		if len(p.selection) > 128*1024 || strings.TrimSpace(p.selection) == "" {
			p.err = "Select text up to 128 KiB"
			return nil
		}
		data, _ := json.Marshal(map[string]string{"selection": p.selection, "question": p.input.Value()})
		p.busy = true
		parent, program := m.ctx, m.copyAction
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
			defer cancel()
			cmd := exec.CommandContext(ctx, program)
			cmd.Stdin = bytes.NewReader(data)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			done := selectionDone{prompt: p}
			if err := cmd.Run(); err != nil {
				done.err = sanitizeTerminalText(strings.TrimSpace(stderr.String()))
				if done.err == "" {
					done.err = "Selection action: " + err.Error()
				}
			}
			return done
		}
	default:
		if p.preview {
			switch key {
			case "q":
				p.preview = false
			case "j", "down":
				p.offset++
			case "k", "up":
				p.offset = max(0, p.offset-1)
			}
			return nil
		}
		if p.vim.enabled {
			if key == "q" && p.vim.normal && !p.vim.visual && p.vim.pending == "" {
				t.action = nil
				return nil
			}
			if p.vim.edit(&p.input, key) {
				p.input, _ = p.input.Update(tea.KeyPressMsg{})
				return nil
			}
		}
		if key == "ctrl+v" {
			return func() tea.Msg { return selectionPaste{p, textarea.Paste()} }
		}
		var cmd tea.Cmd
		p.input, cmd = p.input.Update(msg)
		return cmd
	}
	return nil
}

// Draw above the existing Slack frame so opening, previewing and cancelling a
// question never resize the message list or change its scroll position.
func (m *Model) overlaySelectionPrompt(frame string, t *transcript) string {
	p := t.action
	w := max(1, min(102, m.width-2))
	// Prefer the bottom edge, but keep the selected row in view on short
	// screens by using the larger gap above or below it.
	above, below := t.cursorY-1, m.height-t.cursorY-2
	h := min(11, max(5, above, below), max(1, m.height-1))
	x, y := (m.width-w)/2, m.height-h-1
	if below < h && above >= h {
		y = 1
	}
	inner := max(1, w-4)
	title := "Ask about selection"
	if m.activeChan != nil {
		title += " · " + sanitizeTerminalText(m.activeChan.DisplayName)
	}
	var body string
	if p.preview {
		lines := strings.Split(ansi.Hardwrap(p.input.Value()+"\n\nSlack excerpt:\n"+p.selection, inner, true), "\n")
		height := max(1, h-3)
		p.offset = min(p.offset, max(0, len(lines)-height))
		body = strings.Join(lines[p.offset:min(len(lines), p.offset+height)], "\n")
	} else {
		p.input.SetWidth(inner)
		p.input.SetHeight(max(1, h-4))
		excerpt := strings.Join(strings.Fields(p.selection), " ")
		body = m.styles.subtle.Render(ansi.Truncate("│ "+excerpt, inner, "…")) + "\n" + p.input.View()
	}
	header := m.styles.header.Render(ansi.Truncate(title, inner, "…"))
	box := m.styles.composerActive.Width(w).Height(h).MaxWidth(w).MaxHeight(h).Render(header + "\n" + body)
	// Terminal images are emitted separately from the text frame.
	bounds := image.Rect(x, y, x+w, y+h)
	visible := m.frameImages[:0]
	for _, img := range m.frameImages {
		if !bounds.Overlaps(image.Rect(img.X, img.Y, img.X+img.Width, img.Y+img.Height)) {
			visible = append(visible, img)
		}
	}
	m.frameImages = visible
	return lipgloss.NewCompositor(lipgloss.NewLayer(frame), lipgloss.NewLayer(box).X(x).Y(y).Z(1)).Render()
}
