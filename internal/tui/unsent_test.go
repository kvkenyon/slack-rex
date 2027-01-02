package tui

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/kvkenyon/slack-rex/internal/store"
)

func pressEsc(m *Model) { m.Update(tea.KeyPressMsg{Code: tea.KeyEscape}) }

// failSubmit presses Enter in the composer and returns the failure the user would later receive.
func failSubmit(t *testing.T, m *Model) actionResultMsg {
	t.Helper()
	_, cmd := m.submitComposer()
	if cmd == nil {
		t.Fatal("nothing was submitted")
	}
	batch, ok := cmd().(tea.BatchMsg)
	if !ok {
		t.Fatal("expected a batch")
	}
	// The model's socket doesn't exist, so the call fails like a stopped daemon.
	res, ok := batch[len(batch)-1]().(actionResultMsg)
	if !ok || res.err == nil {
		t.Fatalf("expected a failed send, got %+v", res)
	}
	return res
}

func TestStagedFilesStayWithTheirConversation(t *testing.T) {
	file := filepath.Join(t.TempDir(), "private.png")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := misdirectModel(misdirectDM)
	m.Update(tea.PasteMsg{Content: file})
	typeKeys(m, "caption")

	m.openConversation(misdirectPublic, "")
	if len(m.pendingFiles) != 0 || m.composer.Value() != "" {
		t.Fatalf("files %v and text %q followed the user to %s", m.pendingFiles, m.composer.Value(), m.activeChan.DisplayName)
	}
	m.openConversation(misdirectDM, "")
	if !reflect.DeepEqual(m.pendingFiles, []string{file}) || m.composer.Value() != "caption" {
		t.Fatalf("not restored on return: files=%v text=%q", m.pendingFiles, m.composer.Value())
	}
}

func TestLateScreenshotStaysWithItsConversation(t *testing.T) {
	m := misdirectModel(misdirectDM)
	key := m.activeKey()
	m.openConversation(misdirectPublic, "")
	m.Update(clipboardImageMsg{key: key, path: "/tmp/shot.png"})
	if len(m.pendingFiles) != 0 {
		t.Fatalf("screenshot taken in a DM was attached to %s", m.activeChan.DisplayName)
	}
	m.openConversation(misdirectDM, "")
	if len(m.pendingFiles) != 1 {
		t.Fatal("screenshot was lost")
	}
}

func TestFailedSendReturnsToItsOwnConversation(t *testing.T) {
	for name, setup := range map[string]func(*Model){
		"message": func(m *Model) {},
		"edit":    func(m *Model) { m.editingTS = "1.0" },
		"upload":  func(m *Model) { m.pendingFiles = []string{"/tmp/a.png"} },
		"thread":  func(m *Model) { m.openConversation(misdirectDM, "5.0") },
	} {
		t.Run(name, func(t *testing.T) {
			m := misdirectModel(misdirectDM)
			setup(m)
			m.composer.SetValue("private")
			editTS, files, thread := m.editingTS, m.pendingFiles, m.threadTS
			failure := failSubmit(t, m)

			m.openConversation(misdirectPublic, "")
			m.Update(failure)
			if m.composer.Value() != "" || m.editingTS != "" || len(m.pendingFiles) != 0 || m.focus == focusComposer {
				t.Fatalf("failed send landed in %s: %q edit=%q files=%v", m.activeChan.DisplayName, m.composer.Value(), m.editingTS, m.pendingFiles)
			}
			if !strings.Contains(m.errLine, "@alice") {
				t.Fatalf("error should name the conversation: %q", m.errLine)
			}
			m.openConversation(misdirectDM, thread)
			m.Update(messagesLoadedMsg{seq: m.channelSeq, channel: misdirectDM}) // history arriving must not wipe it
			if m.composer.Value() != "private" || m.editingTS != editTS || !reflect.DeepEqual(m.pendingFiles, files) {
				t.Fatalf("not restored: %q edit=%q files=%v", m.composer.Value(), m.editingTS, m.pendingFiles)
			}
		})
	}
}

func TestFailedSendRestoredWhenStillInConversation(t *testing.T) {
	m := misdirectModel(misdirectDM)
	m.composer.SetValue("hello")
	m.Update(failSubmit(t, m))
	if m.composer.Value() != "hello" || m.focus != focusComposer {
		t.Fatalf("composer = %q", m.composer.Value())
	}

	// If the user has started another message, neither is lost and they aren't mixed.
	failure := failSubmit(t, m)
	m.setFocus(focusComposer)
	typeKeys(m, "next")
	m.Update(failure)
	if m.composer.Value() != "next" {
		t.Fatalf("composer = %q", m.composer.Value())
	}
	if m.unsent[m.activeKey()].text != "hello" {
		t.Fatal("failed message was lost")
	}
}

func TestFailedTriageReplyStaysWithRecipient(t *testing.T) {
	m := misdirectModel(misdirectPublic)
	m.enterTriageMode()
	m.Update(triageLoadedMsg{items: []store.TriageItem{
		{TeamID: "T1", ChannelID: "D1", ChannelName: "@alice"}, {TeamID: "T1", ChannelID: "C1", ChannelName: "#public"},
	}})
	typeKeys(m, "r")
	typeKeys(m, "private reply")
	_, cmd := m.submitTriageReply()
	batch := cmd().(tea.BatchMsg)
	m.Update(batch[len(batch)-1]()) // fails; triage has moved on to #public
	if got := m.composer.Value(); got != "" {
		t.Fatalf("reply to @alice restored for %s: %q", m.selectedTriageItem().ChannelName, got)
	}
	m.exitTriageMode()
	if got := m.composer.Value(); got != "" {
		t.Fatalf("reply to @alice restored in #public: %q", got)
	}
	m.openConversation(misdirectDM, "")
	if got := m.composer.Value(); got != "private reply" {
		t.Fatalf("reply was lost, composer = %q", got)
	}
}

func TestClosingThreadKeepsReplyOutOfChannel(t *testing.T) {
	m := misdirectModel(misdirectPublic)
	m.openConversation(misdirectPublic, "5.0")
	m.setFocus(focusComposer)
	typeKeys(m, "thread only")
	pressEsc(m) // leave the composer
	pressEsc(m) // close the thread
	if m.threadOpen || m.composer.Value() != "" {
		t.Fatalf("threadOpen=%v, thread reply now targets the channel: %q", m.threadOpen, m.composer.Value())
	}
	m.openConversation(misdirectPublic, "5.0")
	if m.composer.Value() != "thread only" {
		t.Fatal("thread reply was lost")
	}
}

func TestEscKeepsUnsentTextThroughReload(t *testing.T) {
	m := misdirectModel(misdirectDM)
	m.setFocus(focusComposer)
	typeKeys(m, "half written")
	pressEsc(m)
	m.Update(messagesLoadedMsg{channel: misdirectDM})
	if m.composer.Value() != "half written" {
		t.Fatalf("composer = %q", m.composer.Value())
	}
}

func TestEditDoesNotTakeStagedContent(t *testing.T) {
	m := misdirectModel(misdirectDM)
	m.Update(messagesLoadedMsg{channel: misdirectDM, messages: []store.Message{misdirectMsg("D1", "1.0", "me")}})
	m.setFocus(focusComposer)
	typeKeys(m, "new message")
	m.pendingFiles = []string{"/tmp/a.png"}
	m.setFocus(focusTimeline)
	typeKeys(m, "e")
	if m.editingTS != "1.0" || len(m.pendingFiles) != 0 {
		t.Fatalf("editing=%q files=%v", m.editingTS, m.pendingFiles)
	}
	pressEsc(m) // cancel: the edit text must not become a new message
	if m.editingTS != "" || m.composer.Value() != "new message" || len(m.pendingFiles) != 1 {
		t.Fatalf("after cancel: %q files=%v", m.composer.Value(), m.pendingFiles)
	}
}

func TestUnsentMentionsStillResolveAfterSwitching(t *testing.T) {
	m := misdirectModel(misdirectDM)
	m.composer.SetValue("hi @Alice")
	m.composerWireMap = map[string]string{"@Alice": "<@U1>"}
	m.Update(actionResultMsg{err: errors.New("x"), undelivered: nil}) // unrelated failures don't touch the composer
	m.openConversation(misdirectPublic, "")
	m.openConversation(misdirectDM, "")
	if got := m.expandComposerWireTokens(m.composer.Value()); got != "hi <@U1>" {
		t.Fatalf("mention lost: %q", got)
	}
}
