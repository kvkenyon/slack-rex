package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"os/exec"
	"strings"
	"time"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// A selection action is opt-in and separate from Slack's full-thread handoff.
// No message text goes into command arguments or a shell.
type selectionPrompt struct {
	selection     string
	input         textarea.Model
	preview, busy bool
	offset        int
	err           string
}

type selectionDone struct {
	prompt *selectionPrompt
	err    string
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
			input.Placeholder = "Ask about the selection…"
			input.SetVirtualCursor(true)
			input.SetHeight(2)
			input.Focus()
			t.action = &selectionPrompt{selection: t.selectedText(), input: input}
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
	switch msg.String() {
	case "esc", "ctrl+c":
		if p.preview {
			p.preview = false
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
			switch msg.String() {
			case "q":
				p.preview = false
			case "j", "down":
				p.offset++
			case "k", "up":
				p.offset = max(0, p.offset-1)
			}
			return nil
		}
		var cmd tea.Cmd
		p.input, cmd = p.input.Update(msg)
		return cmd
	}
	return nil
}

func (m *Model) renderSelectionPrompt(p *selectionPrompt, w int) string {
	inner := max(1, w-4)
	p.input.SetWidth(inner)
	body := "Ask about selection\n" + p.input.View()
	if p.preview {
		lines := strings.Split(ansi.Hardwrap(p.input.Value()+"\n\nSlack excerpt:\n"+p.selection, inner, true), "\n")
		height := min(len(lines), max(3, m.height/3))
		p.offset = min(p.offset, len(lines)-height)
		body = strings.Join(lines[p.offset:p.offset+height], "\n")
	}
	return m.styles.composerActive.Width(w).Render(body)
}
