package tui

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/kvkenyon/slack-rex/internal/store"
)

func TestCopyChordWhileComposing(t *testing.T) {
	m := misdirectModel(misdirectDM)
	m.vim.enabled = true
	m.copyKey = "ctrl+g y"
	t.Setenv("TMPDIR", t.TempDir())
	m.messages = []store.Message{misdirectMsg("D1", "1.0", "alice")}
	m.setFocus(focusComposer)
	typeKeys(m, "in progress")
	m.Update(tea.KeyPressMsg{Code: 'g', Mod: tea.ModCtrl})
	if !strings.Contains(m.View().Content, "y copy") {
		t.Fatal("no copy chord hint")
	}
	_, cmd := m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	if cmd == nil || m.composer.Value() != "in progress" || m.focus != focusComposer {
		t.Fatal("copy mode must preserve the focused draft")
	}
}

func TestCopyPrefixExpiresWithoutEatingText(t *testing.T) {
	m := misdirectModel(misdirectDM)
	m.copyKey = "alt+g v"
	m.setFocus(focusComposer)
	m.Update(tea.KeyPressMsg{Code: 'g', Mod: tea.ModAlt})
	m.Update(clearStatusMsg{seq: m.statusSeq})
	typeKeys(m, "v")
	if m.composer.Value() != "v" {
		t.Fatal("expired prefix consumed ordinary typing")
	}
}

func TestCopyPrefixCancellation(t *testing.T) {
	for _, cancel := range []string{"escape", "mismatch", "quit dialog"} {
		t.Run(cancel, func(t *testing.T) {
			m := misdirectModel(misdirectDM)
			m.copyKey = "ctrl+g y"
			m.setFocus(focusComposer)
			m.Update(tea.KeyPressMsg{Code: 'g', Mod: tea.ModCtrl})
			want := "y"
			switch cancel {
			case "escape":
				pressEsc(m)
			case "mismatch":
				typeKeys(m, "n")
				want = "ny"
			case "quit dialog":
				m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
				pressEsc(m)
			}
			typeKeys(m, "y")
			if m.focus != focusComposer || m.composer.Value() != want {
				t.Fatalf("expected draft %q, got %q", want, m.composer.Value())
			}
		})
	}
}

func TestCopyUnboundByDefault(t *testing.T) {
	m := misdirectModel(misdirectDM)
	m.vim.enabled = true
	m.setFocus(focusComposer)
	m.Update(tea.KeyPressMsg{Code: 'g', Mod: tea.ModCtrl})
	typeKeys(m, "y")
	if m.composer.Value() != "y" || m.copyMode.prefix {
		t.Fatal("unconfigured copy mode intercepted typing")
	}
}

func TestSingleCopyBindingSurvivesNavigation(t *testing.T) {
	m := misdirectModel(misdirectDM)
	m.copyKey = "f6"
	m.openConversation(misdirectPublic, "")
	m.statusLine = ""
	if !strings.Contains(m.footerText(), "f6") {
		t.Fatal("missing configured shortcut")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyF6})
	if m.statusLine != "No messages to copy" {
		t.Fatal("single-key copy binding did not open transcript")
	}
}

func TestCopySnapshotUsesThreadAndLogicalLines(t *testing.T) {
	m := misdirectModel(misdirectDM)
	m.openConversation(misdirectDM, "1.0")
	m.messages = []store.Message{misdirectMsg("D1", "2.0", "outside")}
	m.threadMsgs = []store.Message{misdirectMsg("D1", "1.0", "parent"), misdirectMsg("D1", "1.1", "reply")}
	m.threadMsgs[0].Text = "First\nSecond"
	m.threadMsgs[1].ThreadTS = "1.0"
	m.threadMsgs[1].Text = strings.Repeat("long ", 50) + "reply"
	m.threadIdx = 1
	m.setFocus(focusComposer)
	text, row := m.copyTranscript()
	if row != 4 || text != "First\nSecond\n\n"+m.threadMsgs[1].Text {
		t.Fatalf("row=%d transcript=%q", row, text)
	}
	m.threadMsgs[1].TeamID = "T2"
	if text, _ := m.copyTranscript(); text != "" {
		t.Fatal("stale workspace snapshot")
	}
}

func TestCopyRegisters(t *testing.T) {
	m := misdirectModel(misdirectDM)
	m.copyKey = "f6"
	m.vim.enabled = true
	deliver := func(name, text string) {
		m.Update(copyResult{key: m.activeKey(), Name: name, Text: text})
	}
	deliver("", "default")
	deliver("a", "one")
	deliver("A", "two")
	m.setFocus(focusComposer)
	pressEsc(m)
	typeKeys(m, `"app`)
	if got := m.composer.Value(); got != "onetwodefault" {
		t.Fatalf("named and unnamed registers: %q", got)
	}
	old := m.activeKey()
	m.openConversation(misdirectPublic, "")
	m.Update(copyResult{key: old, Text: "late"})
	m.setFocus(focusComposer)
	pressEsc(m)
	typeKeys(m, `"app`)
	if m.composer.Value() != "" {
		t.Fatal("private register leaked across conversations")
	}
}

func TestCopyRegisterChecksDestinationOnPaste(t *testing.T) {
	m := misdirectModel(misdirectDM)
	m.copyKey = "f6"
	m.vim.enabled = true
	m.Update(copyResult{key: m.activeKey(), Text: "private"})
	m.Update(copyResult{key: m.activeKey(), Text: "private", Name: "a"})
	// A triage handoff can change the target outside openConversation.
	ch := misdirectPublic
	m.activeChan = &ch
	m.setFocus(focusComposer)
	pressEsc(m)
	typeKeys(m, `"app`)
	if m.composer.Value() != "" {
		t.Fatal("registers from the previous target must not be available")
	}
}

func TestNeovimTranscriptYanks(t *testing.T) {
	if _, err := exec.LookPath("nvim"); err != nil {
		t.Skip("requires Neovim")
	}
	for _, tc := range []struct{ keys, text, name string }{
		{"yi(", "copy", ""},
		{"vi(y", "copy", ""},
		{"y2w", "perf(", ""},
		{"yt:", "perf(copy)", ""},
		{"yip", "perf(copy): fix\nnext line", ""},
		{"2yy", "perf(copy): fix\nnext line", ""},
		{`"ayi(`, "copy", "a"},
		{"f(ya(", "(copy)", ""},
		{"jyiw", "next", ""},
		{"Gyi[", "nested", ""},
		{"3j0fβyit", "βeta", ""},
		{"3jyat", "alpha\tβeta", ""},
	} {
		t.Run(tc.keys, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "yank")
			cmd := copyEditor("before\n\nperf(copy): fix\nnext line\n\n| alpha | βeta |\n\n[nested]", 3, path)
			cmd.Args = append([]string{cmd.Args[0], "--headless"}, cmd.Args[1:]...)
			cmd.Args = append(cmd.Args, "-c", "normal "+tc.keys, "-c", "qa!")
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("nvim: %v %s", err, out)
			}
			got := readCopyResult(path, "key", nil)
			if got.err != nil || got.Text != tc.text || got.Name != tc.name {
				t.Fatalf("got %+v: %s", got, out)
			}
		})
	}
}

func TestCopyBindingValidation(t *testing.T) {
	for _, key := range []string{"", "f6", "alt+g", "ctrl+g y"} {
		if !validCopyKey(key) {
			t.Errorf("rejected %q", key)
		}
	}
	for _, key := range []string{"a", "ctrl+c", "enter", "ctrl+g y z", "ctrl+g \x1b"} {
		if validCopyKey(key) {
			t.Errorf("accepted %q", key)
		}
	}
}
