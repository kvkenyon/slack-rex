package tui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/kvkenyon/slack-rex/internal/store"
)

func TestCopyChordWhileComposing(t *testing.T) {
	m := misdirectModel(misdirectDM)
	m.vim.enabled = true
	m.copyKey = "ctrl+g y"
	m.messages = []store.Message{misdirectMsg("D1", "1.0", "alice")}
	m.setFocus(focusComposer)
	typeKeys(m, "in progress")
	m.Update(tea.KeyPressMsg{Code: 'g', Mod: tea.ModCtrl})
	if !strings.Contains(m.View().Content, "y copy") {
		t.Fatal("no copy chord hint")
	}
	m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	typeKeys(m, "viw")
	frame := m.View().Content
	if strings.Contains(ansi.Strip(frame), "Enter send") {
		t.Fatal("the paused composer still advertises sending")
	}
	for _, want := range []string{"VISUAL", "alice", "in progress", "text from alice"} {
		if !strings.Contains(ansi.Strip(frame), want) {
			t.Fatalf("missing %q in Slack frame:\n%s", want, frame)
		}
	}
	if !strings.Contains(frame, "\x1b[7m") {
		t.Fatal("missing inline selection highlight")
	}
	typeKeys(m, "y")
	if m.vim.register != "text" || m.composer.Value() != "in progress" || m.focus != focusComposer {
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
	snapshot := m.copyTranscript()
	if snapshot.pos != len("First\nSecond\n\n") || strings.Join(snapshot.cells, "") != "First\nSecond\n\n"+m.threadMsgs[1].Text {
		t.Fatal("wrong transcript or start position")
	}
	m.threadMsgs[1].TeamID = "T2"
	if m.copyTranscript() != nil {
		t.Fatal("stale workspace snapshot")
	}
}

func TestCopyRegisters(t *testing.T) {
	m := misdirectModel(misdirectDM)
	m.copyKey = "f6"
	m.vim.enabled = true
	deliver := func(name, text string) {
		m.finishCopy(copyResult{key: m.activeKey(), Name: name, Text: text})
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
	m.finishCopy(copyResult{key: old, Text: "late"})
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
	m.finishCopy(copyResult{key: m.activeKey(), Text: "private"})
	m.finishCopy(copyResult{key: m.activeKey(), Text: "private", Name: "a"})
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

func TestInlineTranscriptYanks(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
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
		{"vlloy", "per", ""},
		{"Gvi[y", "nested", ""},
		{"Vjy", "perf(copy): fix\nnext line", ""},
		{"ggjkyy", "before", ""},
	} {
		t.Run(tc.keys, func(t *testing.T) {
			m := misdirectModel(misdirectDM)
			m.vim.enabled = true
			m.copyKey = "f6"
			m.messages = []store.Message{misdirectMsg("D1", "1.0", "Jo"), misdirectMsg("D1", "2.0", "Alex")}
			m.messages[0].Text = "before"
			m.messages[1].Text = "perf(copy): fix\nnext line\n\n| alpha | βeta |\n\n[nested]"
			m.msgIdx = 1
			m.Update(tea.KeyPressMsg{Code: tea.KeyF6})
			typeKeys(m, tc.keys)
			got := m.copyMode.last
			if tc.name != "" {
				got = m.copyMode.named[tc.name[0]]
			}
			if got.Text != tc.text || got.Name != tc.name {
				t.Fatalf("got %+v", got)
			}
		})
	}
}

func TestInlineCopyThreadKeepsLogicalTextOnResize(t *testing.T) {
	m := misdirectModel(misdirectDM)
	m.vim.enabled = true
	m.copyKey = "f6"
	m.openConversation(misdirectDM, "1.0")
	m.messages = []store.Message{misdirectMsg("D1", "2.0", "timeline")}
	m.threadMsgs = []store.Message{misdirectMsg("D1", "1.0", "parent")}
	body := strings.Repeat("water ", 22) + "final 👩‍💻"
	m.threadMsgs[0].Text = body
	m.Update(tea.KeyPressMsg{Code: tea.KeyF6})
	typeKeys(m, "V")
	before := ansi.Strip(m.View().Content)
	if !strings.Contains(before, "timeline") || !strings.Contains(before, "parent") || !strings.Contains(before, "VISUAL LINE") {
		t.Fatal("selection hid the conversation or thread")
	}
	m.threadMsgs[0].Text = "replacement"
	m.Update(tea.WindowSizeMsg{Width: 68, Height: 23})
	view := m.View().Content
	if !strings.Contains(ansi.Strip(view), "final") || strings.Contains(view, "replacement") || strings.Count(view, "\x1b[7m") < 2 {
		t.Fatal("the selected text changed or lost its highlight during resize")
	}
	typeKeys(m, "y")
	if m.vim.register != body {
		t.Fatalf("copied %q", m.vim.register)
	}
}

func TestInlineBlockAndSearch(t *testing.T) {
	m := misdirectModel(misdirectDM)
	m.vim.enabled = true
	m.copyKey = "f6"
	m.messages = []store.Message{misdirectMsg("D1", "1.0", "author")}
	m.messages[0].Text = "a界cd\nb界ef\nfind 👩‍💻 now"
	m.Update(tea.KeyPressMsg{Code: tea.KeyF6})
	typeKeys(m, "l")
	m.Update(tea.KeyPressMsg{Code: 'v', Mod: tea.ModCtrl})
	typeKeys(m, "jly")
	if m.vim.register != "界c\n界e" {
		t.Fatalf("block %q", m.vim.register)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyF6})
	typeKeys(m, "/find")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	typeKeys(m, "wvy")
	if m.vim.register != "👩‍💻" {
		t.Fatalf("grapheme %q", m.vim.register)
	}
}

func TestSelectionActionIsExplicitAndIsolated(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "result")
	t.Setenv("SELECTION_OUT", out)
	m := misdirectModel(misdirectDM)
	m.copyKey = "f6"
	m.copyActionKeys = []string{"zA", "space+zA"}
	m.copyAction = filepath.Join(dir, "fixture action")
	if err := os.WriteFile(m.copyAction, []byte("#!/bin/sh\n[ \"$#\" = 0 ] && cat > \"$SELECTION_OUT\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	m.messages = []store.Message{misdirectMsg("D1", "1.0", "Jo")}
	m.messages[0].Text = "private (public) extra"
	m.setFocus(focusComposer)
	typeKeys(m, "draft")
	m.Update(tea.KeyPressMsg{Code: tea.KeyF6})
	typeKeys(m, "vi( zA")
	m.Update(tea.PasteMsg{Content: "Why?"})
	m.Update(tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
	frame := ansi.Strip(m.View().Content)
	if !strings.Contains(frame, "PREVIEW") || !strings.Contains(frame, "Why?") {
		t.Fatal("missing preview")
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatal("preview launched action")
	}
	typeKeys(m, "q")
	_, cmd := m.Update(tea.KeyPressMsg{Code: 'y', Mod: tea.ModCtrl})
	if cmd == nil {
		t.Fatal("missing action")
	}
	m.Update(cmd())
	data, err := os.ReadFile(out)
	var got map[string]string
	if err != nil || json.Unmarshal(data, &got) != nil || len(got) != 2 || got["selection"] != "public" || got["question"] != "Why?" {
		t.Fatalf("wrong payload %q: %v", data, err)
	}
	if m.copyMode.active != nil || m.composer.Value() != "draft" || m.copyMode.last.Text != "" {
		t.Fatal("changed draft or register")
	}
}

func TestQuestionModalVimEditingIsIndependent(t *testing.T) {
	m := misdirectModel(misdirectDM)
	m.vim.enabled = true
	m.copyKey, m.copyAction, m.copyActionKeys = "f6", "unused", []string{"gA", "space+ga"}
	m.messages = []store.Message{misdirectMsg("D1", "1.0", "Jo")}
	m.setFocus(focusComposer)
	typeKeys(m, "untouched draft")
	pressEsc(m)
	typeKeys(m, "yy")
	m.Update(tea.KeyPressMsg{Code: tea.KeyF6})
	typeKeys(m, "viw ga")
	check := func(mode, text string) {
		t.Helper()
		frame := ansi.Strip(m.View().Content)
		if !strings.Contains(frame, mode) || !strings.Contains(frame, "text from Jo") || !strings.Contains(frame, "Ask about selection") {
			t.Fatalf("missing %s dialog over the conversation:\n%s", mode, frame)
		}
		if p := m.copyMode.active.action; p == nil || p.input.Value() != text {
			t.Fatalf("wanted question %q", text)
		}
	}
	typeKeys(m, "Was it Friday")
	pressEsc(m)
	check("NORMAL", "Was it Friday")
	typeKeys(m, "ciwMonday")
	check("INSERT", "Was it Monday")
	pressEsc(m)
	typeKeys(m, "0vll")
	check("VISUAL", "Was it Monday")
	typeKeys(m, "cIs")
	pressEsc(m)
	typeKeys(m, "u")
	check("NORMAL", "Was it Monday")
	m.Update(tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
	typeKeys(m, "q")
	check("NORMAL", "Was it Monday")
	typeKeys(m, "q")
	if tcopy := m.copyMode.active; tcopy == nil || tcopy.action != nil || tcopy.selectedText() != "text" {
		t.Fatal("cancel did not restore the Visual selection")
	}
	if m.composer.Value() != "untouched draft" || m.vim.register != "untouched draft" || !m.vim.normal {
		t.Fatal("question editing changed the Slack draft or its register")
	}
}

func TestQuestionModalKeepsTimelineLayout(t *testing.T) {
	m := misdirectModel(misdirectDM)
	m.copyKey, m.copyAction, m.copyActionKeys = "f6", "unused", []string{"gA"}
	m.messages = []store.Message{misdirectMsg("D1", "1.0", "Jo")}
	m.Update(tea.KeyPressMsg{Code: tea.KeyF6})
	typeKeys(m, "viw")
	m.View()
	rect := m.composerRect
	typeKeys(m, "gAq")
	m.View()
	if m.composerRect != rect || m.copyMode.active.action.input.Value() != "q" {
		t.Fatal("opening the prompt reflowed Slack or intercepted normal typing")
	}
	pressEsc(m)
	if m.copyMode.active.action != nil {
		t.Fatal("plain editing needs one Escape")
	}
}

func TestQuestionModalLeavesSelectedRowVisibleAfterResize(t *testing.T) {
	m := misdirectModel(misdirectDM)
	m.copyKey, m.copyAction, m.copyActionKeys = "f6", "unused", []string{"gA"}
	m.messages = []store.Message{misdirectMsg("D1", "1.0", "Jo")}
	m.Update(tea.KeyPressMsg{Code: tea.KeyF6})
	typeKeys(m, "viwgAWhy?")
	m.Update(tea.WindowSizeMsg{Width: 62, Height: 16})
	frame := ansi.Strip(m.View().Content)
	if !strings.Contains(frame, "text from Jo") || !strings.Contains(frame, "Why?") {
		t.Fatalf("prompt obscured the selected message:\n%s", frame)
	}
}

func TestQuestionPreviewNeedsExplicitSubmit(t *testing.T) {
	m := misdirectModel(misdirectDM)
	m.copyKey, m.copyAction, m.copyActionKeys = "f6", "unused", []string{"gA"}
	m.vim.enabled = true
	m.messages = []store.Message{misdirectMsg("D1", "1.0", "Jo")}
	m.Update(tea.KeyPressMsg{Code: tea.KeyF6})
	typeKeys(m, "viwgAFirst")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	typeKeys(m, "second")
	m.Update(tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
	typeKeys(m, "s")
	p := m.copyMode.active.action
	if p.busy || !p.preview || p.input.Value() != "First\nsecond" {
		t.Fatal("typing in preview submitted or changed the question")
	}
	pressEsc(m)
	pressEsc(m)
	typeKeys(m, "kciwNew")
	if p.input.Value() != "New\nsecond" {
		t.Fatalf("multiline edit: %q", p.input.Value())
	}
}

func TestClosedQuestionIgnoresDelayedPaste(t *testing.T) {
	m := misdirectModel(misdirectDM)
	m.copyKey, m.copyAction, m.copyActionKeys = "f6", "unused", []string{"gA"}
	m.messages = []store.Message{misdirectMsg("D1", "1.0", "Jo")}
	m.setFocus(focusComposer)
	typeKeys(m, "draft")
	m.Update(tea.KeyPressMsg{Code: tea.KeyF6})
	typeKeys(m, "viwgA")
	old := m.copyMode.active.action
	pressEsc(m)
	typeKeys(m, "gAnew")
	late := selectionPaste{old, tea.PasteMsg{Content: "late"}}
	m.Update(late)
	if m.copyMode.active.action.input.Value() != "new" {
		t.Fatal("late paste reached new question")
	}
	pressEsc(m)
	typeKeys(m, "q")
	m.Update(late)
	if m.composer.Value() != "draft" {
		t.Fatal("late paste reached Slack draft")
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
