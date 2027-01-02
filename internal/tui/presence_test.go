package tui

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/kvkenyon/slack-rex/internal/config"
	"github.com/kvkenyon/slack-rex/internal/rpc"
)

type useCounter struct{ reports atomic.Int32 }

func (c *useCounter) Call(_ context.Context, method string, _, _ any) error {
	if method == "activity" {
		c.reports.Add(1)
	}
	return nil
}

func (c *useCounter) Subscribe(context.Context) (<-chan rpc.Event, error) { return nil, nil }

func TestOnlyUserInputCountsAsUse(t *testing.T) {
	for _, tc := range []struct {
		name string
		msg  tea.Msg
		want int32
	}{
		{"key", tea.KeyPressMsg{Code: 'j', Text: "j"}, 1},
		{"click", tea.MouseClickMsg{}, 1},
		{"scroll", tea.MouseWheelMsg{}, 1},
		{"paste", tea.PasteMsg{Content: "hi"}, 1},
		{"resize", tea.WindowSizeMsg{Width: 100, Height: 30}, 0},
		{"slack event", rpc.Event{Type: "message"}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := NewModel(Options{SocketPath: "test"})
			c := &useCounter{}
			m.client = c
			for range 3 { // a burst of input is reported once
				if cmd := m.reportUseCmd(tc.msg); cmd != nil {
					cmd()
				}
			}
			if got := c.reports.Load(); got != tc.want {
				t.Fatalf("reported %d times, want %d", got, tc.want)
			}
			m.useReportedAt = m.useReportedAt.Add(-time.Minute)
			if cmd := m.reportUseCmd(tc.msg); cmd != nil {
				cmd()
			}
			if got := c.reports.Load(); got != 2*tc.want {
				t.Fatalf("reported %d times after a minute, want %d", got, 2*tc.want)
			}
		})
	}
}

func TestUpdateReportsUse(t *testing.T) {
	m := NewModel(Options{SocketPath: "test"})
	c := &useCounter{}
	m.client = c
	_, cmd := m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	var run func(tea.Cmd)
	run = func(cmd tea.Cmd) {
		if cmd == nil {
			return
		}
		if batch, ok := cmd().(tea.BatchMsg); ok {
			for _, c := range batch {
				run(c)
			}
		}
	}
	run(cmd)
	if got := c.reports.Load(); got != 1 {
		t.Fatalf("a key press reported use %d times, want 1", got)
	}
}

func TestPresenceSettingsCycle(t *testing.T) {
	m := NewModel(Options{SocketPath: "test"})
	m.client = &useCounter{}
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m.Update(tea.KeyPressMsg{Code: ',', Text: ","})
	index := func(id string) int {
		for i, it := range m.settingsItems() {
			if it.id == id {
				return i
			}
		}
		t.Fatalf("no %s setting", id)
		return -1
	}
	for _, want := range []struct{ mode, label string }{
		{config.PresenceAlways, "While the daemon runs"},
		{config.PresenceOff, "Off"},
		{config.PresenceInUse, "While using slack-rex"},
	} {
		m.activateSettingsItem(index("presence_mode"))
		if m.cfg.PresenceMode != want.mode {
			t.Fatalf("mode = %q, want %q", m.cfg.PresenceMode, want.mode)
		}
		if screen := ansi.Strip(m.View().Content); !strings.Contains(screen, "Show me as active           "+want.label) {
			t.Fatalf("%s not shown:\n%s", want.label, screen)
		}
	}
	for _, want := range []int{15, 30, 60, 5, 10} {
		m.activateSettingsItem(index("presence_idle"))
		if m.cfg.PresenceIdleM != want {
			t.Fatalf("idle = %d, want %d", m.cfg.PresenceIdleM, want)
		}
	}
}
