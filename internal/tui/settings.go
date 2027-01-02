package tui

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/kvkenyon/slack-rex/internal/config"
	"github.com/kvkenyon/slack-rex/internal/rpc"
	"github.com/kvkenyon/slack-rex/internal/service"
	"github.com/kvkenyon/slack-rex/internal/store"
	"github.com/kvkenyon/slack-rex/internal/version"
)

const useReportInterval = 30 * time.Second

type settingsItem struct {
	id    string
	label string
	value string
	hint  string
}

type settingsLoadedMsg struct {
	cfg config.Config
	svc service.Info
	err error
}

type settingsSavedMsg struct {
	cfg    config.Config
	status string
	err    error
}

func (m *Model) loadSettingsCmd() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, 5*time.Second)
		defer cancel()
		cfg := config.DefaultConfig()
		err := m.client.Call(ctx, "config_get", nil, &cfg)
		svc, _ := service.Status()
		return settingsLoadedMsg{cfg: cfg, svc: svc, err: err}
	}
}

func (m *Model) saveSettingsCmd(cfg config.Config, status string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, 5*time.Second)
		defer cancel()
		var saved config.Config
		if err := m.client.Call(ctx, "config_set", cfg, &saved); err != nil {
			return settingsSavedMsg{cfg: cfg, err: err}
		}
		return settingsSavedMsg{cfg: saved, status: status}
	}
}

// setChannelMuted optimistically updates a channel's mute state, rebuilds the sidebar,
// and syncs the change to the daemon via RPC.
func (m *Model) setChannelMuted(ch store.Channel, muted bool) tea.Cmd {
	verb := "Muted"
	if !muted {
		verb = "Unmuted"
	}
	for i := range m.channels {
		if m.channels[i].TeamID == ch.TeamID && m.channels[i].ID == ch.ID {
			m.channels[i].IsMuted = muted
			m.channelByID[ch.ID] = m.channels[i]
			break
		}
	}
	if m.activeChan != nil && m.activeChan.ID == ch.ID {
		m.activeChan.IsMuted = muted
	}
	m.rebuildSidebarRows()
	statusCmd := m.setStatus(verb + " " + ch.DisplayName)
	if m.client == nil {
		return statusCmd
	}
	return tea.Batch(statusCmd, func() tea.Msg {
		err := m.client.Call(m.ctx, "mute", rpc.MuteParams{TeamID: ch.TeamID, Channel: ch.ID, Muted: muted}, nil)
		return actionResultMsg{status: verb + " " + ch.DisplayName, err: err, reInbox: true}
	})
}

// mutedChannelsList returns all currently muted channels sorted alphabetically.
func (m *Model) mutedChannelsList() []store.Channel {
	var out []store.Channel
	for _, c := range m.channels {
		if c.IsMuted {
			out = append(out, c)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		return strings.ToLower(out[i].DisplayName) < strings.ToLower(out[j].DisplayName)
	})
	return out
}

func (m *Model) settingsItems() []settingsItem {
	onOff := func(b bool) string {
		if b {
			return "ON"
		}
		return "OFF"
	}
	sidebarMode := "All Channels & DMs"
	if m.cfg.UnreadsOnly {
		sidebarMode = "Unreads Only"
	}
	cloudLabel := "Disabled"
	if m.cfg.CloudSyncDir != "" {
		if d, ok := config.DetectICloudDir(); ok && m.cfg.CloudSyncDir == d {
			cloudLabel = "iCloud Drive"
		} else if d, ok := config.DetectGoogleDriveDir(); ok && m.cfg.CloudSyncDir == d {
			cloudLabel = "Google Drive"
		} else {
			cloudLabel = m.cfg.CloudSyncDir
		}
	}
	svcLabel := "not installed"
	if m.svcInfo.Installed && m.svcInfo.Running {
		svcLabel = fmt.Sprintf("%s (running, pid %d)", m.svcInfo.Manager, m.svcInfo.PID)
	} else if m.svcInfo.Installed {
		svcLabel = fmt.Sprintf("%s (stopped)", m.svcInfo.Manager)
	} else if m.svcInfo.Manager != "" {
		svcLabel = m.svcInfo.Manager + " (not installed)"
	}

	mutedCount := len(m.mutedChannelsList())
	mutedLabel := "None"
	if mutedCount == 1 {
		mutedLabel = "1 channel →"
	} else if mutedCount > 1 {
		mutedLabel = fmt.Sprintf("%d channels →", mutedCount)
	}

	embedLabel := "Auto (local Ollama only)"
	switch strings.ToLower(m.cfg.EmbedProvider) {
	case "ollama":
		embedLabel = "Ollama (local)"
	case "openai":
		embedLabel = "OpenAI API (sends msgs)"
	case "gemini":
		embedLabel = "Gemini API (sends msgs)"
	case "off":
		embedLabel = "Off"
	}

	agentLabel := "Auto (claude/agy/codex)"
	switch strings.ToLower(strings.TrimSpace(m.cfg.AgentCommand)) {
	case "claude":
		agentLabel = "Claude Code (claude)"
	case "codex":
		agentLabel = "Codex CLI (codex)"
	case "agy":
		agentLabel = "Antigravity (agy)"
	case "opencode":
		agentLabel = "OpenCode (opencode)"
	default:
		if custom := strings.TrimSpace(m.cfg.AgentCommand); custom != "" && !strings.EqualFold(custom, "auto") {
			agentLabel = custom
		}
	}

	presenceLabel := "While using slack-rex"
	switch m.cfg.PresenceMode {
	case config.PresenceAlways:
		presenceLabel = "While the daemon runs"
	case config.PresenceOff:
		presenceLabel = "Off"
	}

	items := []settingsItem{
		{id: "copy_on_select", label: "Copy on mouse drag", value: onOff(m.cfg.CopyOnSelect), hint: "Drag text to copy via OSC 52 + clipboard"},
		{id: "unreads_only", label: "Default sidebar view", value: sidebarMode, hint: "Applies now and on next launch"},
		{id: "muted_channels", label: "Muted channels", value: mutedLabel, hint: "View and unmute hidden channels"},
		{id: "embed_provider", label: "Semantic search", value: embedLabel, hint: "Auto uses local Ollama only; OpenAI/Gemini send message text externally"},
		{id: "agent_command", label: "Agent Handoff CLI (A)", value: agentLabel, hint: "Interactive agent split opened on press A (stages drafts back)"},
		{id: "desktop_notify", label: "Desktop notifications", value: onOff(m.cfg.DesktopNotifications), hint: "Native macOS/Linux alerts for DMs, @mentions & threads"},
		{id: "notify_dms", label: "Notify on DMs", value: onOff(m.cfg.NotifyDMs), hint: "Desktop & Rex alerts for direct messages"},
		{id: "notify_mentions", label: "Notify on @mentions", value: onOff(m.cfg.NotifyMentions), hint: "Rex OSC 7501 pills for mentions"},
		{id: "notify_threads", label: "Notify on threads", value: onOff(m.cfg.NotifyThreads), hint: "Thread activity alerts"},
		{id: "debounce", label: "Mark-read debounce", value: fmt.Sprintf("%ds", m.cfg.MarkReadDebounceS), hint: "Delay before syncing read cursors"},
		{id: "presence_mode", label: "Show me as active", value: presenceLabel, hint: "Zen Mode pauses this. The daemon runs even with slack-rex closed"},
		{id: "presence_idle", label: "Idle after", value: fmt.Sprintf("%d min", m.cfg.PresenceIdleMinutes()), hint: "For \"While using\". Slack then waits about 30 min to show you away"},
		{id: "auto_update", label: "Auto-update daemon", value: onOff(m.cfg.AutoUpdate), hint: "Auto-install new GitHub Releases every 6h"},
		{id: "cloud_sync", label: "Cloud DB snapshot sync", value: cloudLabel, hint: "Plaintext cache-snapshot.db (messages & drafts; no Keychain creds)"},
		{id: "cloud_push", label: "Push cloud snapshot now", value: "Run →", hint: "Save compacted cache-snapshot.db now"},
		{id: "check_update", label: "Check for updates now", value: "Run →", hint: "Check & install latest GitHub Release"},
		{id: "service_action", label: "Background OS daemon", value: svcLabel, hint: "Enter to install or restart service"},
	}
	return items
}

func (m *Model) activateSettingsItem(idx int) (tea.Model, tea.Cmd) {
	items := m.settingsItems()
	if idx < 0 || idx >= len(items) {
		return m, nil
	}
	it := items[idx]
	cfg := m.cfg

	switch it.id {
	case "muted_channels":
		m.settingsMutedView = true
		m.settingsMutedIdx = 0
		return m, nil
	case "copy_on_select":
		cfg.CopyOnSelect = !cfg.CopyOnSelect
		m.cfg = cfg
		return m, m.saveSettingsCmd(cfg, fmt.Sprintf("Copy on mouse drag: %v", cfg.CopyOnSelect))
	case "unreads_only":
		cfg.UnreadsOnly = !cfg.UnreadsOnly
		m.cfg = cfg
		m.unreadsOnly = cfg.UnreadsOnly
		m.sidebarIdx = 0
		m.rebuildSidebarRows()
		mode := "All"
		if cfg.UnreadsOnly {
			mode = "Unreads Only"
		}
		return m, m.saveSettingsCmd(cfg, "Default sidebar view: "+mode)
	case "embed_provider":
		order := []string{"auto", "ollama", "openai", "gemini", "off"}
		cur := strings.ToLower(cfg.EmbedProvider)
		if cur == "" {
			cur = "auto"
		}
		next := order[0]
		for i, v := range order {
			if v == cur {
				next = order[(i+1)%len(order)]
				break
			}
		}
		cfg.EmbedProvider = next
		m.cfg = cfg
		return m, m.saveSettingsCmd(cfg, "Semantic search provider: "+next)
	case "agent_command":
		order := []string{"auto", "claude", "codex", "agy", "opencode"}
		cur := strings.ToLower(strings.TrimSpace(cfg.AgentCommand))
		if cur == "" {
			cur = "auto"
		}
		next := order[0]
		for i, v := range order {
			if v == cur {
				next = order[(i+1)%len(order)]
				break
			}
		}
		cfg.AgentCommand = next
		m.cfg = cfg
		return m, m.saveSettingsCmd(cfg, "Agent Handoff CLI: "+next)
	case "desktop_notify":
		cfg.DesktopNotifications = !cfg.DesktopNotifications
		m.cfg = cfg
		return m, m.saveSettingsCmd(cfg, fmt.Sprintf("Desktop notifications: %v", cfg.DesktopNotifications))
	case "notify_dms":
		cfg.NotifyDMs = !cfg.NotifyDMs
		m.cfg = cfg
		return m, m.saveSettingsCmd(cfg, fmt.Sprintf("DM notifications: %v", cfg.NotifyDMs))
	case "notify_mentions":
		cfg.NotifyMentions = !cfg.NotifyMentions
		m.cfg = cfg
		return m, m.saveSettingsCmd(cfg, fmt.Sprintf("Mention notifications: %v", cfg.NotifyMentions))
	case "notify_threads":
		cfg.NotifyThreads = !cfg.NotifyThreads
		m.cfg = cfg
		return m, m.saveSettingsCmd(cfg, fmt.Sprintf("Thread notifications: %v", cfg.NotifyThreads))
	case "debounce":
		steps := []int{0, 1, 3, 5, 10}
		next := steps[0]
		for i, v := range steps {
			if v == cfg.MarkReadDebounceS && i+1 < len(steps) {
				next = steps[i+1]
				break
			}
		}
		cfg.MarkReadDebounceS = next
		m.cfg = cfg
		return m, m.saveSettingsCmd(cfg, fmt.Sprintf("Mark-read debounce: %ds", next))
	case "presence_mode":
		next := config.PresenceAlways
		switch cfg.PresenceMode {
		case config.PresenceAlways:
			next = config.PresenceOff
		case config.PresenceOff:
			next = config.PresenceInUse
		}
		cfg.PresenceMode = next
		m.cfg = cfg
		return m, m.saveSettingsCmd(cfg, "Show me as active: "+next)
	case "presence_idle":
		steps := []int{5, 10, 15, 30, 60}
		next := steps[0]
		for _, step := range steps {
			if step > cfg.PresenceIdleMinutes() {
				next = step
				break
			}
		}
		cfg.PresenceIdleM = next
		m.cfg = cfg
		return m, m.saveSettingsCmd(cfg, fmt.Sprintf("Idle after: %d min", next))
	case "auto_update":
		cfg.AutoUpdate = !cfg.AutoUpdate
		m.cfg = cfg
		return m, m.saveSettingsCmd(cfg, fmt.Sprintf("Daemon auto-update: %v", cfg.AutoUpdate))
	case "cloud_sync":
		var candidates []string
		candidates = append(candidates, "")
		if d, ok := config.DetectICloudDir(); ok {
			candidates = append(candidates, d)
		}
		if d, ok := config.DetectGoogleDriveDir(); ok {
			candidates = append(candidates, d)
		}
		if cfg.CloudSyncDir != "" {
			found := false
			for _, c := range candidates {
				if c == cfg.CloudSyncDir {
					found = true
					break
				}
			}
			if !found {
				candidates = append(candidates, cfg.CloudSyncDir)
			}
		}
		nextDir := ""
		for i, c := range candidates {
			if c == cfg.CloudSyncDir {
				nextDir = candidates[(i+1)%len(candidates)]
				break
			}
		}
		cfg.CloudSyncDir = nextDir
		m.cfg = cfg
		label := "disabled"
		if nextDir != "" {
			label = nextDir
		}
		return m, m.saveSettingsCmd(cfg, "Cloud snapshot sync: "+label)
	case "cloud_push":
		dir := m.cfg.CloudSyncDir
		return m, func() tea.Msg {
			ctx, cancel := context.WithTimeout(m.ctx, 30*time.Second)
			defer cancel()
			var res map[string]any
			if err := m.client.Call(ctx, "cloud_sync", map[string]string{"action": "push", "dir": dir}, &res); err != nil {
				return actionResultMsg{err: err}
			}
			return actionResultMsg{status: fmt.Sprintf("Saved cloud snapshot to %v", res["path"])}
		}
	case "check_update":
		m.modal = modalNone
		return m, tea.Batch(m.setStatus("Checking GitHub Releases for update…"), m.selfUpdateCmd())
	case "service_action":
		installed := m.svcInfo.Installed
		return m, func() tea.Msg {
			if installed {
				if err := service.Restart(); err != nil {
					return actionResultMsg{err: err}
				}
				return actionResultMsg{status: "Restarted OS background daemon"}
			}
			paths, err := config.ResolvePaths()
			if err != nil {
				return actionResultMsg{err: err}
			}
			info, err := service.Install("", paths.LogPath)
			if err != nil {
				return actionResultMsg{err: err}
			}
			return actionResultMsg{status: fmt.Sprintf("Installed %s service (pid %d)", info.Manager, info.PID)}
		}
	}
	return m, nil
}

func (m *Model) handleSettingsKey(key string) (tea.Model, tea.Cmd) {
	if m.settingsMutedView {
		muted := m.mutedChannelsList()
		switch key {
		case ",", "q", "S":
			m.modal = modalNone
			m.settingsMutedView = false
			return m, nil
		case "backspace", "h", "left":
			m.settingsMutedView = false
			return m, nil
		case "j", "down", "ctrl+n":
			if m.settingsMutedIdx < len(muted)-1 {
				m.settingsMutedIdx++
			}
			return m, nil
		case "k", "up", "ctrl+p":
			if m.settingsMutedIdx > 0 {
				m.settingsMutedIdx--
			}
			return m, nil
		case "enter", " ", "space", "u":
			if m.settingsMutedIdx >= 0 && m.settingsMutedIdx < len(muted) {
				ch := muted[m.settingsMutedIdx]
				cmd := m.setChannelMuted(ch, false)
				remaining := len(muted) - 1
				if m.settingsMutedIdx >= remaining && remaining > 0 {
					m.settingsMutedIdx = remaining - 1
				}
				return m, cmd
			}
			return m, nil
		case "o":
			if m.settingsMutedIdx >= 0 && m.settingsMutedIdx < len(muted) {
				ch := muted[m.settingsMutedIdx]
				if m.activeChan == nil || m.activeChan.ID != ch.ID {
					m.pushNavHistory()
				}
				m.modal = modalNone
				m.settingsMutedView = false
				m.openConversation(ch, "")
				m.timelineScroll = -1
				m.threadScroll = -1
				return m, m.loadMessagesCmd(ch.TeamID, ch.ID, false)
			}
			return m, nil
		}
		return m, nil
	}

	items := m.settingsItems()
	switch key {
	case ",", "q", "S":
		m.modal = modalNone
		return m, nil
	case "j", "down", "ctrl+n":
		if m.settingsIdx < len(items)-1 {
			m.settingsIdx++
		}
		return m, nil
	case "k", "up", "ctrl+p":
		if m.settingsIdx > 0 {
			m.settingsIdx--
		}
		return m, nil
	case "enter", " ", "space", "l", "right", "h", "left":
		return m.activateSettingsItem(m.settingsIdx)
	}
	return m, nil
}

func (m *Model) handleSettingsClick(idx int) (tea.Model, tea.Cmd) {
	if m.settingsMutedView {
		if idx < 0 {
			m.settingsMutedView = false
			return m, nil
		}
		muted := m.mutedChannelsList()
		if idx >= 0 && idx < len(muted) {
			m.settingsMutedIdx = idx
			ch := muted[idx]
			cmd := m.setChannelMuted(ch, false)
			remaining := len(muted) - 1
			if m.settingsMutedIdx >= remaining && remaining > 0 {
				m.settingsMutedIdx = remaining - 1
			}
			return m, cmd
		}
		return m, nil
	}
	m.settingsIdx = idx
	return m.activateSettingsItem(idx)
}

func (m *Model) renderSettingsModal() (string, []clickRect) {
	if m.settingsMutedView {
		return m.renderMutedChannelsModal()
	}
	items := m.settingsItems()
	if m.settingsIdx >= len(items) {
		m.settingsIdx = len(items) - 1
	}
	if m.settingsIdx < 0 {
		m.settingsIdx = 0
	}

	var rows []string
	var relHits []clickRect
	verLabel := version.Version
	if m.daemonVersion != "" && m.daemonVersion != version.Version {
		verLabel += " (daemon " + sanitizeTerminalText(m.daemonVersion) + ")"
	}
	verLabel = sanitizeTerminalText(verLabel)
	rows = append(rows,
		m.styles.header.Render("Settings")+"  "+m.styles.subtle.Render(verLabel),
		m.styles.subtle.Render("j/k navigate · Enter/Space toggle · Esc close"),
		"",
	)
	for i, it := range items {
		lineY := len(rows)
		val := sanitizeTerminalText(it.value)
		if len(val) > 30 {
			val = "…" + val[len(val)-29:]
		}
		rowText := fmt.Sprintf("%-26s  %s", it.label, val)
		if i == m.settingsIdx {
			rows = append(rows, m.styles.itemSelected.Render("▸ "+rowText))
		} else {
			rows = append(rows, "  "+m.styles.itemNormal.Render(fmt.Sprintf("%-26s  ", it.label))+m.styles.statusKey.Render(val))
		}
		relHits = append(relHits, clickRect{x1: 0, y1: lineY, x2: 64, y2: lineY + 1, idx: i})
	}
	if m.settingsIdx >= 0 && m.settingsIdx < len(items) {
		rows = append(rows, "", m.styles.subtle.Render(sanitizeTerminalText(items[m.settingsIdx].hint)))
	}
	return strings.Join(rows, "\n"), relHits
}

func (m *Model) renderMutedChannelsModal() (string, []clickRect) {
	muted := m.mutedChannelsList()
	if m.settingsMutedIdx >= len(muted) {
		m.settingsMutedIdx = len(muted) - 1
	}
	if m.settingsMutedIdx < 0 {
		m.settingsMutedIdx = 0
	}

	var rows []string
	var relHits []clickRect
	title := fmt.Sprintf("Settings › Muted Channels (%d)", len(muted))
	rows = append(rows,
		m.styles.header.Render(title),
		m.styles.subtle.Render("j/k navigate · Enter/Space unmute · o open · Esc back"),
		"",
	)

	if len(muted) == 0 {
		rows = append(rows,
			m.styles.subtle.Render("No muted channels."),
			m.styles.subtle.Render("Press M on any channel to mute and hide it from the sidebar."),
			"",
		)
	} else {
		const maxVisible = 12
		start := 0
		if m.settingsMutedIdx >= maxVisible {
			start = m.settingsMutedIdx - maxVisible + 1
		}
		end := start + maxVisible
		if end > len(muted) {
			end = len(muted)
		}
		if start > 0 {
			rows = append(rows, m.styles.subtle.Render(fmt.Sprintf("  ↑ %d more above", start)))
		}
		for i := start; i < end; i++ {
			ch := muted[i]
			lineY := len(rows)
			label := sanitizeTerminalText(ch.DisplayName)
			if ch.Kind == "private" && strings.HasPrefix(label, "#") {
				label = "🔒 " + strings.TrimPrefix(label, "#")
			}
			label = ansi.Truncate(label, 42, "…")
			pad := 42 - lipgloss.Width(label)
			if pad < 0 {
				pad = 0
			}
			paddedLabel := label + strings.Repeat(" ", pad)
			action := "[ Unmute ]"
			rowText := paddedLabel + "  " + action
			if i == m.settingsMutedIdx {
				rows = append(rows, m.styles.itemSelected.Render("▸ "+rowText))
			} else {
				rows = append(rows, "  "+m.styles.itemNormal.Render(paddedLabel+"  ")+m.styles.statusKey.Render(action))
			}
			relHits = append(relHits, clickRect{x1: 0, y1: lineY, x2: 64, y2: lineY + 1, idx: i})
		}
		if end < len(muted) {
			rows = append(rows, m.styles.subtle.Render(fmt.Sprintf("  ↓ %d more below", len(muted)-end)))
		}
		rows = append(rows, "")
	}

	backY := len(rows)
	rows = append(rows, m.styles.statusKey.Render("← Back to Settings (Esc)"))
	relHits = append(relHits, clickRect{x1: 0, y1: backY, x2: 32, y2: backY + 1, idx: -1})
	return strings.Join(rows, "\n"), relHits
}
