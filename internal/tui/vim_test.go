package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func vimDraft(t *testing.T, text string) *Model {
	t.Helper()
	m := misdirectModel(misdirectDM)
	m.vim.enabled = true
	m.setFocus(focusComposer)
	m.composer.SetValue(text)
	pressEsc(m)
	if m.focus != focusComposer || !strings.Contains(m.View().Content, "NORMAL") {
		t.Fatal("Escape should keep the composer focused in Normal mode")
	}
	return m
}

func TestVimEditing(t *testing.T) {
	for _, tc := range []struct{ in, keys, want string }{
		{"two words", "0wciwitems", "two items"},
		{"one two three", "0wdw", "one three"},
		{"one two", "0cwfirst", "first two"},
		{"one two", "0ellciwmore", "one more"},
		{"one two", "0eldiw", "onetwo"},
		{"one two", "0dwui!", "!one two"},
		{"a\nb", "ggwx", "a\n"},
		{"a\nb", "bx", "\nb"},
		{"one two", "bCthree", "one three"},
		{"one two", "0ex", "on two"},
		{"one\ntwo", "ggdd", "two"},
		{"one\ntwo", "dd", "one"},
		{"one\ntwo", "k0A!", "one!\ntwo"},
		{"one\ntwo", "ggjoend", "one\ntwo\nend"},
		{"one", "Ozero", "zero\none"},
		{"one", "0x", "ne"},
		{"one", "0vld", "e"},
		{"one", "vhd", "o"},
		{"one", "0vly$p", "oneon"},
		{"one", "0vlyx", "ne"},
		{"one", "vx", "on"},
		{"one", "yyp", "one\none"},
		{"a👩‍💻b", "hx", "ab"},
		{"e\u0301xy", "0x", "xy"},
		{"one", "0xu", "one"},
		{"", "ihello", "hello"},
	} {
		t.Run(tc.keys, func(t *testing.T) {
			m := vimDraft(t, tc.in)
			typeKeys(m, tc.keys)
			if got := m.composer.Value(); got != tc.want {
				t.Fatalf("after %q got %q, want %q", tc.keys, got, tc.want)
			}
		})
	}
}

func TestVimVisualEscapeKeepsCursorOnCharacter(t *testing.T) {
	m := vimDraft(t, "abc")
	typeKeys(m, "0vl")
	pressEsc(m)
	typeKeys(m, "x")
	if got := m.composer.Value(); got != "ac" {
		t.Fatalf("expected to delete the last selected character, got %q", got)
	}
}

func TestVimInsertStillSubmits(t *testing.T) {
	m := vimDraft(t, "draft")
	typeKeys(m, "A!")
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil || m.focus != focusTimeline || m.composer.Value() != "" {
		t.Fatal("Enter in Insert mode did not submit the draft")
	}
}

func TestVimOpeningALineDoesNotTruncateDraft(t *testing.T) {
	m := vimDraft(t, "12345")
	m.composer.CharLimit = 5
	typeKeys(m, "O")
	if m.composer.Value() != "12345" {
		t.Fatal("opening a line at the character limit truncated the draft")
	}
}

func TestVimPasteCanBeUndone(t *testing.T) {
	m := vimDraft(t, "one")
	m.Update(tea.PasteMsg{Content: "two"})
	typeKeys(m, "u")
	if m.composer.Value() != "one" {
		t.Fatal("undo did not restore the draft after a paste")
	}
}

func TestVimThreadEscapePreservesEditAndAttachment(t *testing.T) {
	m := misdirectModel(misdirectDM)
	m.vim.enabled = true
	m.openConversation(misdirectDM, "1.0")
	m.editingTS = "2.0"
	m.pendingFiles = []string{"diagram.png"}
	m.setFocus(focusComposer)
	typeKeys(m, "one two")
	pressEsc(m)
	typeKeys(m, "bciwthree")
	pressEsc(m)
	typeKeys(m, "u")
	if m.composer.Value() != "one two" || m.editingTS != "2.0" || len(m.pendingFiles) != 1 || m.threadTS != "1.0" {
		t.Fatal("undo in a thread must restore the text and keep the edit target and attachment")
	}
}

func TestVimNormalAndVisualCannotSend(t *testing.T) {
	m := vimDraft(t, "draft")
	for _, mode := range []string{"NORMAL", "VISUAL"} {
		if mode == "VISUAL" {
			typeKeys(m, "v")
		}
		m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		if !strings.Contains(m.View().Content, mode) || m.composer.Value() != "draft" {
			t.Fatalf("Enter should not submit in %s", mode)
		}
	}
	pressEsc(m)
	pressEsc(m)
	if m.focus != focusTimeline || m.composer.Value() != "draft" {
		t.Fatal("leaving the composer lost the draft")
	}
}

func TestVimUndoAndRegisterStayWithComposer(t *testing.T) {
	m := vimDraft(t, "private")
	typeKeys(m, "dd")
	typeKeys(m, "u")
	m.Update(tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl})
	if m.composer.Value() != "" {
		t.Fatal("redo did not delete the line")
	}
	m.openConversation(misdirectPublic, "")
	m.setFocus(focusComposer)
	if !strings.Contains(m.View().Content, "INSERT") {
		t.Fatal("new composer should start in Insert")
	}
	pressEsc(m)
	typeKeys(m, "up")
	if m.composer.Value() != "" {
		t.Fatal("register or undo leaked a private draft")
	}
}

func TestDefaultComposerEscape(t *testing.T) {
	m := misdirectModel(misdirectDM)
	m.setFocus(focusComposer)
	pressEsc(m)
	if m.focus != focusTimeline {
		t.Fatal("ordinary Escape changed")
	}
}
