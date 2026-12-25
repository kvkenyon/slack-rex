package tui

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/kvkenyon/slack-rex/internal/store"
)

const sidebarRecencyWindow = 30 * 24 * time.Hour

// isStaleConversation reports whether a conversation has a known timestamp older than
// sidebarRecencyWindow (or, for group DMs, no recent activity timestamp at all).
func isStaleConversation(c store.Channel, now time.Time) bool {
	if c.LatestTS == "" {
		return c.Kind == "mpim"
	}
	t := ParseSlackTS(c.LatestTS)
	if t.IsZero() {
		return c.Kind == "mpim"
	}
	return now.Sub(t) > sidebarRecencyWindow
}

// isAppDM reports whether a DM channel is with a Slack bot, integration, or system app.
func (m *Model) isAppDM(c store.Channel) bool {
	if c.Kind != "dm" {
		return false
	}
	idUpper := strings.ToUpper(c.DMUserID)
	if idUpper == "USLACKBOT" || idUpper == "USLACK" {
		return true
	}
	if u, ok := m.userByID[c.DMUserID]; ok && u.IsBot {
		return true
	}
	return false
}

func (m *Model) selfUserIDForTeam(teamID string) string {
	for _, ws := range m.workspaces {
		if ws.TeamID == teamID && ws.UserID != "" {
			return ws.UserID
		}
	}
	return ""
}

func (m *Model) isUserOnline(userID string) bool {
	if userID == "" {
		return false
	}
	return m.presenceByUser[userID] == "active"
}

// matchesSidebarFilter performs case-insensitive substring or Neovim-style fuzzy subsequence matching.
func matchesSidebarFilter(c store.Channel, query string) bool {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return true
	}
	for _, field := range []string{c.DisplayName, c.Name, c.Topic} {
		hay := strings.ToLower(field)
		if hay == "" {
			continue
		}
		if strings.Contains(hay, q) || isFuzzySubsequence(hay, q) {
			return true
		}
	}
	return false
}

func matchesThreadFilter(th store.UnreadThread, query string) bool {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return true
	}
	for _, field := range []string{th.ChannelName, th.RootText, th.LatestText} {
		hay := strings.ToLower(field)
		if hay == "" {
			continue
		}
		if strings.Contains(hay, q) || isFuzzySubsequence(hay, q) {
			return true
		}
	}
	return false
}

func isFuzzySubsequence(hay, needle string) bool {
	if needle == "" {
		return true
	}
	nr := []rune(needle)
	ni := 0
	for _, r := range hay {
		if r == nr[ni] {
			ni++
			if ni == len(nr) {
				return true
			}
		}
	}
	return false
}

// Only section headers carry totals, so workspace counts are independent
// of which child sections are expanded.
type sidebarActivity struct{ unread, mentions int }

func (a sidebarActivity) badge() string {
	var badge string
	if a.unread > 0 {
		badge = fmt.Sprintf(" %d", a.unread)
	}
	if a.mentions > 0 {
		badge += fmt.Sprintf(" @%d", a.mentions)
	}
	return badge
}

func (a sidebarActivity) collapsedTitle(title string, n int) string {
	if badge := a.badge(); badge != "" {
		return "▸ " + title + badge
	}
	return fmt.Sprintf("▸ %s (%d)", title, n)
}

func workspaceKey(team string) string { return "workspace/" + team }

func customSectionKey(team, id string) string { return "custom/" + team + "/" + id }

func parseSidebarKey(key string) (team, customID string) {
	kind, rest, scoped := strings.Cut(key, "/")
	if !scoped {
		return "", ""
	}
	team, id, _ := strings.Cut(rest, "/")
	if kind == "custom" {
		return team, id
	}
	return team, ""
}

// Resolve the destination against the full hierarchy before applying
// collapse preferences. A followed thread takes priority over its parent.
func (m *Model) revealSidebarDestination() {
	if m.popoutMode || m.activeChan == nil {
		return
	}

	m.revealActive = true
	m.buildSidebarRows(true)
	i := m.destinationRow()
	if i < 0 && m.unreadsOnly {
		m.unreadsOnly = false
		m.buildSidebarRows(true)
		i = m.destinationRow()
	}
	m.pendingSidebarReveal = i < 0
	m.expandDestination(m.activeChan.TeamID, i)
	m.rebuildSidebarRows()
	m.focusSidebarRow(m.destinationRow())
}

func (m *Model) expandDestination(team string, i int) {
	if i >= 0 {
		changed := false
		for _, key := range []string{workspaceKey(team), m.sidebarRows[i].sectionKey} {
			if m.sidebarSectionCollapsed(key) {
				if m.collapsedSections == nil {
					m.collapsedSections = make(map[string]bool)
				}
				m.collapsedSections[key] = false
				changed = true
			}
		}
		if changed {
			m.saveCollapsedSections()
		}
	}
}

func (m *Model) destinationRow() int {
	parent := -1
	for i, r := range m.sidebarRows {
		if ch := r.channel; ch != nil && m.isActiveChannel(ch.TeamID, ch.ID) {
			parent = i
		}
		if th := r.thread; th != nil && m.threadOpen && m.threadTS == th.ThreadTS && m.isActiveChannel(th.TeamID, th.ChannelID) {
			return i
		}
	}
	return parent
}

func (m *Model) revealedChannel(c store.Channel) bool {
	return m.revealActive && m.isActiveChannel(c.TeamID, c.ID)
}

// rebuildSidebarRows builds an agnostic Unreads feed (channels, DMs, and threads unified by recency)
// as well as organized collapsible All-view sections with online presence sorting and recency trimming.
func (m *Model) rebuildSidebarRows() { m.buildSidebarRows(false) }

func (m *Model) buildSidebarRows(expand bool) {
	if m.unreadsOnly && strings.TrimSpace(m.sidebarFilter.Value()) == "" {
		m.sidebarRows = m.sidebarGroups(expand, "", m.channels, m.unreadThreads)
	} else {
		m.sidebarRows = nil
		byTeam := make(map[string][]store.Channel)
		for _, c := range m.channels {
			byTeam[c.TeamID] = append(byTeam[c.TeamID], c)
		}
		threads := make(map[string][]store.UnreadThread)
		for _, th := range m.unreadThreads {
			threads[th.TeamID] = append(threads[th.TeamID], th)
		}
		names := make(map[string]string)
		teams := make(map[string]bool)
		for _, ws := range m.workspaces {
			teams[ws.TeamID] = true
			names[ws.TeamID] = sectionLabel(ws.TeamName)
		}
		for team := range byTeam {
			teams[team] = true
		}
		for team := range threads {
			teams[team] = true
		}
		for team := range m.sections {
			teams[team] = true
		}
		for alias, primary := range m.sidebarAliases {
			delete(teams, alias)
			byTeam[primary] = append(byTeam[primary], byTeam[alias]...)
			threads[primary] = append(threads[primary], threads[alias]...)
		}
		var ordered []string
		for team := range teams {
			ordered = append(ordered, team)
		}
		sort.Strings(ordered)
		for _, team := range ordered {
			if m.activeTeam != "" && team != m.activeTeam {
				continue
			}
			rows := m.sidebarGroups(expand, team, byTeam[team], threads[team])
			if len(ordered) > 1 && m.activeTeam == "" {
				filtering := strings.TrimSpace(m.sidebarFilter.Value()) != ""
				if filtering && len(rows) == 0 {
					continue
				}
				name := names[team]
				if name == "" {
					name = sectionLabel(team)
				}
				key := workspaceKey(team)
				collapsed := !expand && !filtering && m.sidebarSectionCollapsed(key)
				prefix := "▾ "
				if collapsed {
					prefix = "▸ "
					var total sidebarActivity
					for _, r := range rows {
						total.unread += r.activity.unread
						total.mentions += r.activity.mentions
					}
					name += total.badge()
				}
				m.sidebarRows = append(m.sidebarRows, sidebarRow{section: prefix + name, sectionKey: key})
				if collapsed {
					continue
				}
				for i := range rows {
					if rows[i].section != "" {
						rows[i].section = "  " + rows[i].section
					}
				}
			}
			m.sidebarRows = append(m.sidebarRows, rows...)
		}
	}
	m.clampSidebarIdx()
	if m.sidebarCursorRow() < 0 {
		m.sidebarHeader = ""
		if len(m.sidebarRows) > 0 && m.selectableSidebarCount() == 0 {
			m.focusSidebarRow(0)
		}
	}
}

func (m *Model) sidebarGroups(expand bool, team string, channels []store.Channel, threads []store.UnreadThread) []sidebarRow {
	query := strings.TrimSpace(m.sidebarFilter.Value())
	filtering := query != ""

	type feedItem struct {
		latestTS string
		channel  *store.Channel
		thread   *store.UnreadThread
	}

	var mentionFeed, unreadFeed, threadFeed []feedItem
	var drafts []store.Channel
	var starred, allChans, humanDMs, groupDMs, appDMs, olderChans []store.Channel
	now := time.Now()

	layout, supported := m.sections[team]
	homes := make(map[string]string)
	showMuted := make(map[string]bool)
	hasStars := false
	for _, section := range layout.Sections {
		switch section.Type {
		case "standard":
			key := customSectionKey(team, section.ID)
			showMuted[key] = section.ShowMuted
			for _, id := range section.ChannelIDs {
				homes[id] = key
			}
		case "stars":
			hasStars = true
			for _, id := range section.ChannelIDs {
				if homes[id] == "" {
					homes[id] = "STARRED"
				}
			}
		}
	}
	members := make(map[string][]store.Channel)
	for _, c := range channels {
		// Visibility in a custom home never opts muted activity into Unreads Only.
		if c.IsMuted && !filtering && (m.unreadsOnly || !showMuted[homes[c.ID]] && !m.revealedChannel(c)) {
			continue
		}
		_, hasDraft := m.draftsByKey[c.TeamID+"/"+c.ID+"/"]
		isUnread := c.UnreadCount > 0 || c.MentionCount > 0
		isActive := m.isActiveChannel(c.TeamID, c.ID)
		isSelfDM := c.Kind == "dm" && c.DMUserID != "" && c.DMUserID == m.selfUserIDForTeam(c.TeamID)

		if !filtering && (m.unreadsOnly || !supported) {
			if !isUnread && !hasDraft && m.unreadsOnly {
				continue
			}
			if isUnread || hasDraft {
				chCopy := c
				switch {
				case c.MentionCount > 0:
					mentionFeed = append(mentionFeed, feedItem{latestTS: c.LatestTS, channel: &chCopy})
				case isUnread:
					unreadFeed = append(unreadFeed, feedItem{latestTS: c.LatestTS, channel: &chCopy})
				default:
					drafts = append(drafts, c)
				}
				continue
			}
		}

		// All mode (or active live filter): clean Slack-style sections with recency trimming.
		switch {
		case homes[c.ID] == "STARRED" || (!hasStars && c.IsStarred && homes[c.ID] == ""):
			starred = append(starred, c)
		case homes[c.ID] != "":
			members[homes[c.ID]] = append(members[homes[c.ID]], c)
		case !m.revealedChannel(c) && !isActive && !isSelfDM && !m.isUserOnline(c.DMUserID) && isStaleConversation(c, now):
			olderChans = append(olderChans, c)
		case m.isAppDM(c):
			appDMs = append(appDMs, c)
		case c.Kind == "dm":
			humanDMs = append(humanDMs, c)
		case c.Kind == "mpim":
			groupDMs = append(groupDMs, c)
		default:
			allChans = append(allChans, c)
		}
	}

	// Unsupported workspaces retain the unified activity feed in both modes.
	for _, th := range threads {
		if th.IsMuted || (th.UnreadCount <= 0 && th.MentionCount <= 0) {
			continue
		}
		if m.threadParent(th).IsMuted {
			continue
		}
		thCopy := th
		latest := th.LatestReply
		if latest == "" {
			latest = th.ThreadTS
		}
		if supported && (!m.unreadsOnly || filtering) {
			threadFeed = append(threadFeed, feedItem{latestTS: latest, thread: &thCopy})
		} else if th.MentionCount > 0 {
			mentionFeed = append(mentionFeed, feedItem{latestTS: latest, thread: &thCopy})
		} else {
			unreadFeed = append(unreadFeed, feedItem{latestTS: latest, thread: &thCopy})
		}
	}

	sortFeed := func(list []feedItem) {
		sort.SliceStable(list, func(i, j int) bool {
			if list[i].latestTS != list[j].latestTS {
				return list[i].latestTS > list[j].latestTS
			}
			// Tie-break: DMs & threads ahead of plain channels, then alphabetical.
			rank := func(it feedItem) int {
				if it.thread != nil {
					return 1
				}
				if it.channel != nil && (it.channel.Kind == "dm" || it.channel.Kind == "mpim") {
					return 0
				}
				return 2
			}
			if rank(list[i]) != rank(list[j]) {
				return rank(list[i]) < rank(list[j])
			}
			name := func(it feedItem) string {
				if it.thread != nil {
					return strings.ToLower(it.thread.ChannelName)
				}
				if it.channel != nil {
					return strings.ToLower(it.channel.DisplayName)
				}
				return ""
			}
			return name(list[i]) < name(list[j])
		})
	}
	sortFeed(mentionFeed)
	sortFeed(unreadFeed)
	sortFeed(threadFeed)

	// Sort channels alphabetically.
	sort.SliceStable(allChans, func(i, j int) bool {
		return strings.ToLower(allChans[i].DisplayName) < strings.ToLower(allChans[j].DisplayName)
	})
	// Sort human DMs: online users first, then most recent activity, then alphabetical.
	sort.SliceStable(humanDMs, func(i, j int) bool {
		onI := m.isUserOnline(humanDMs[i].DMUserID)
		onJ := m.isUserOnline(humanDMs[j].DMUserID)
		if onI != onJ {
			return onI
		}
		if humanDMs[i].LatestTS != humanDMs[j].LatestTS {
			return humanDMs[i].LatestTS > humanDMs[j].LatestTS
		}
		return strings.ToLower(humanDMs[i].DisplayName) < strings.ToLower(humanDMs[j].DisplayName)
	})
	// Sort group DMs by most recent activity and cap default visible count to keep sidebar uncluttered.
	sort.SliceStable(groupDMs, func(i, j int) bool {
		if groupDMs[i].LatestTS != groupDMs[j].LatestTS {
			return groupDMs[i].LatestTS > groupDMs[j].LatestTS
		}
		return strings.ToLower(groupDMs[i].DisplayName) < strings.ToLower(groupDMs[j].DisplayName)
	})
	if len(groupDMs) > 8 {
		olderChans = append(olderChans, groupDMs[8:]...)
		groupDMs = groupDMs[:8]
	}
	// Combine human DMs followed by recent group DMs inside DIRECT MESSAGES.
	allDMs := append(humanDMs, groupDMs...)
	sort.SliceStable(appDMs, func(i, j int) bool {
		if appDMs[i].LatestTS != appDMs[j].LatestTS {
			return appDMs[i].LatestTS > appDMs[j].LatestTS
		}
		return strings.ToLower(appDMs[i].DisplayName) < strings.ToLower(appDMs[j].DisplayName)
	})
	sort.SliceStable(olderChans, func(i, j int) bool {
		if olderChans[i].LatestTS != olderChans[j].LatestTS {
			return olderChans[i].LatestTS > olderChans[j].LatestTS
		}
		return strings.ToLower(olderChans[i].DisplayName) < strings.ToLower(olderChans[j].DisplayName)
	})

	var rows []sidebarRow
	sectionKey := func(key string) string {
		if team == "" || strings.HasPrefix(key, "custom/") {
			return key
		}
		return "builtin/" + team + "/" + key
	}
	matchesTitle := func(title string) bool {
		return isFuzzySubsequence(strings.ToLower(title), strings.ToLower(query))
	}
	appendFeedGroup := func(key, title string, list []feedItem) {
		if filtering && !matchesTitle(title) {
			list = slices.DeleteFunc(list, func(item feedItem) bool {
				return item.thread != nil && !matchesThreadFilter(*item.thread, query)
			})
		}
		if len(list) == 0 {
			return
		}
		key = sectionKey(key)
		collapsed := !expand && !filtering && m.sidebarSectionCollapsed(key)
		var total sidebarActivity
		for _, it := range list {
			if it.channel != nil {
				total.unread += it.channel.UnreadCount
				total.mentions += it.channel.MentionCount
			} else if it.thread != nil {
				total.unread += it.thread.UnreadCount
				total.mentions += it.thread.MentionCount
			}
		}
		header := "▾ " + title
		if collapsed {
			header = total.collapsedTitle(title, len(list))
		}
		rows = append(rows, sidebarRow{activity: total, section: header, sectionKey: key})
		if collapsed {
			return
		}
		for _, it := range list {
			rows = append(rows, sidebarRow{channel: it.channel, thread: it.thread, sectionKey: key})
		}
	}
	appendGroup := func(key, title string, list []store.Channel, meta string) {
		if filtering && !matchesTitle(title) {
			list = slices.DeleteFunc(list, func(c store.Channel) bool { return !matchesSidebarFilter(c, query) })
			if len(list) == 0 {
				return
			}
		}
		if len(list) == 0 && !strings.HasPrefix(key, "custom/") {
			return
		}
		key = sectionKey(key)
		collapsed := !expand && !filtering && m.sidebarSectionCollapsed(key)
		var total sidebarActivity
		for _, ch := range list {
			if ch.IsMuted {
				continue
			}
			total.unread += ch.UnreadCount
			total.mentions += ch.MentionCount
		}
		header := title
		if collapsed {
			header = total.collapsedTitle(title, len(list))
		} else if meta != "" {
			header = fmt.Sprintf("▾ %s · %s", title, meta)
		} else {
			header = "▾ " + title
		}
		rows = append(rows, sidebarRow{activity: total, section: header, sectionKey: key})
		if collapsed {
			return
		}
		for i := range list {
			c := list[i]
			rows = append(rows, sidebarRow{channel: &c, sectionKey: key})
		}
	}

	appendFeedGroup("THREADS", "THREADS", threadFeed)
	appendFeedGroup("MENTIONS", "MENTIONS", mentionFeed)
	appendFeedGroup("UNREADS", "UNREADS", unreadFeed)
	appendGroup("DRAFTS", "DRAFTS", drafts, "")
	if !filtering && m.unreadsOnly {
		return rows
	}

	visible := func(section store.Section, list []store.Channel) []store.Channel {
		if !filtering && section.Filter != "" && section.Filter != "all" {
			list = slices.DeleteFunc(list, func(c store.Channel) bool {
				if m.revealedChannel(c) {
					return false
				}
				switch section.Filter {
				case "active":
					return isStaleConversation(c, now)
				case "unread":
					return c.UnreadCount == 0 && c.MentionCount == 0
				case "mentions":
					return c.MentionCount == 0
				}
				return false
			})
		}
		if section.Sort == "alphabetical" || section.Sort == "recent" {
			sort.SliceStable(list, func(i, j int) bool {
				if section.Sort == "recent" && list[i].LatestTS != list[j].LatestTS {
					return list[i].LatestTS > list[j].LatestTS
				}
				return strings.ToLower(list[i].DisplayName) < strings.ToLower(list[j].DisplayName)
			})
		}
		return list
	}
	builtins := map[string]func(store.Section){
		"stars":    func(s store.Section) { appendGroup("STARRED", "STARRED", visible(s, starred), "") },
		"channels": func(s store.Section) { appendGroup("CHANNELS", "CHANNELS", visible(s, allChans), "") },
		"direct_messages": func(s store.Section) {
			list := visible(s, allDMs)
			onlineCount := 0
			for _, c := range list {
				if c.Kind == "dm" && m.isUserOnline(c.DMUserID) {
					onlineCount++
				}
			}
			meta := ""
			if onlineCount > 0 {
				meta = fmt.Sprintf("● %d", onlineCount)
			}
			appendGroup("DMS", "DIRECT MESSAGES", list, meta)
		},
		"apps": func(s store.Section) { appendGroup("APPS", "APPS", visible(s, appDMs), "") },
	}
	for _, section := range layout.Sections {
		if section.Type == "recent_apps" {
			section.Type = "apps"
		}
		if section.Type == "standard" {
			key := customSectionKey(team, section.ID)
			title := sectionLabel(section.Name)
			if emoji := strings.ReplaceAll(sectionLabel(section.Emoji), " ", ""); emoji != "" {
				title = LookupEmojiForTeam(team, emoji) + " " + title
			}
			appendGroup(key, title, visible(section, members[key]), "")
		} else if emit := builtins[section.Type]; emit != nil {
			emit(section)
			delete(builtins, section.Type)
		}
	}
	for _, kind := range []string{"stars", "channels", "direct_messages", "apps"} {
		if emit := builtins[kind]; emit != nil {
			emit(store.Section{})
		}
	}
	appendGroup("OLDER", "OLDER (30d+)", olderChans, "")
	return rows
}

func (m *Model) sidebarCursorRow() int {
	idx := 0
	for i, r := range m.sidebarRows {
		if r.isSelectable() {
			if m.sidebarHeader == "" && idx == m.sidebarIdx {
				return i
			}
			idx++
		} else if r.sectionKey == m.sidebarHeader {
			return i
		}
	}
	return -1
}

func (m *Model) focusSidebarRow(i int) {
	if i < 0 || i >= len(m.sidebarRows) {
		return
	}
	if r := m.sidebarRows[i]; !r.isSelectable() {
		m.sidebarHeader = r.sectionKey
		return
	}
	m.sidebarHeader = ""
	m.sidebarIdx = 0
	for _, r := range m.sidebarRows[:i] {
		if r.isSelectable() {
			m.sidebarIdx++
		}
	}
}

func (m *Model) selectedSidebarSectionKey() string {
	if r := m.selectedSidebarRow(); r != nil {
		return r.sectionKey
	}
	return ""
}

func (m *Model) sidebarSectionCollapsed(key string) bool {
	if collapsed, saved := m.collapsedSections[key]; saved {
		return collapsed
	}
	return strings.HasPrefix(key, "builtin/") && strings.HasSuffix(key, "/OLDER")
}

func (m *Model) toggleSidebarSection(sectionKey string) {
	if sectionKey == "" || strings.TrimSpace(m.sidebarFilter.Value()) != "" {
		return
	}
	if m.collapsedSections == nil {
		m.collapsedSections = make(map[string]bool)
	}
	m.sidebarHeader = sectionKey
	m.collapsedSections[sectionKey] = !m.sidebarSectionCollapsed(sectionKey)
	m.saveCollapsedSections()
	m.rebuildSidebarRows()
}

func (m *Model) workspaceHeaderName() string {
	if len(m.workspaces) == 1 && m.workspaces[0].TeamName != "" {
		return m.workspaces[0].TeamName
	}
	if m.activeTeam != "" {
		for _, ws := range m.workspaces {
			if ws.TeamID == m.activeTeam && ws.TeamName != "" {
				return ws.TeamName
			}
		}
	}
	if len(m.workspaces) > 1 {
		return fmt.Sprintf("Slack (%d workspaces)", len(m.workspaces)-len(m.sidebarAliases))
	}
	return "Slack"
}

// Keep the cursor inside the viewport after a mouse wheel scroll.
func (m *Model) keepSidebarCursorInView(start, maxRows int) {
	i := m.sidebarCursorRow()
	if i < start {
		m.focusSidebarRow(start)
	} else if i >= start+maxRows {
		m.focusSidebarRow(start + maxRows - 1)
	}
}

func (m *Model) renderSidebar(w, h int) string {
	innerW := w - 4
	innerH := h - 2
	if innerH < 4 {
		innerH = 4
	}
	m.sidebarSectionHits = make(map[int]string)

	// Row 0 (screen Y = 1): Workspace header + clickable settings gear.
	wsTitle := ansi.Truncate(sanitizeTerminalText(m.workspaceHeaderName()), max(4, innerW-3), "…")
	gear := "⚙"
	wsPad := innerW - lipgloss.Width(wsTitle) - lipgloss.Width(gear)
	if wsPad < 1 {
		wsPad = 1
	}
	headerRow := m.styles.header.Render(wsTitle) + strings.Repeat(" ", wsPad) + m.styles.subtle.Render(gear)
	m.sidebarSettingsRect = clickRect{x1: 2 + innerW - 2, y1: 1, x2: 2 + innerW + 1, y2: 2}

	// Row 1 (screen Y = 2): Compact filter tab strip [Unreads N] All.
	unreadN := m.unreadChannelCount()
	unreadTab := fmt.Sprintf("Unreads %d", unreadN)
	allTab := "All"
	var unreadRendered, allRendered string
	if m.unreadsOnly && strings.TrimSpace(m.sidebarFilter.Value()) == "" {
		unreadRendered = m.styles.tabActive.Render(unreadTab)
		allRendered = m.styles.tabInactive.Render(allTab)
	} else {
		unreadRendered = m.styles.tabInactive.Render(unreadTab)
		allRendered = m.styles.tabActive.Render(allTab)
	}
	tabBar := unreadRendered + " " + allRendered
	uw := lipgloss.Width(unreadRendered)
	aw := lipgloss.Width(allRendered)
	m.sidebarTabUnreads = clickRect{x1: 2, y1: 2, x2: 2 + uw, y2: 3}
	m.sidebarTabAll = clickRect{x1: 3 + uw, y1: 2, x2: 3 + uw + aw, y2: 3}

	lines := []string{
		ansi.Truncate(headerRow, innerW, ""),
		ansi.Truncate(tabBar, innerW, ""),
	}
	// Only display the Neovim-style live filter bar when actively filtering or a filter query is set.
	m.sidebarFilterRect = clickRect{}
	if m.sidebarFiltering || strings.TrimSpace(m.sidebarFilter.Value()) != "" {
		m.sidebarFilter.SetWidth(max(6, innerW-3))
		var filterRow string
		if m.sidebarFiltering {
			filterRow = m.styles.statusKey.Render("/") + " " + ansi.Truncate(m.sidebarFilter.View(), max(4, innerW-2), "")
		} else {
			q := strings.TrimSpace(m.sidebarFilter.Value())
			filterRow = m.styles.statusKey.Render("/ ") + ansi.Truncate(q, max(4, innerW-6), "…") + " " + m.styles.subtle.Render("[×]")
		}
		lines = append(lines, ansi.Truncate(filterRow, innerW, ""))
		m.sidebarFilterRect = clickRect{x1: 2, y1: 3, x2: 2 + innerW, y2: 4}
	}
	lines = append(lines, m.styles.divider.Render(strings.Repeat("─", innerW)))

	if len(m.sidebarRows) == 0 {
		if strings.TrimSpace(m.sidebarFilter.Value()) != "" {
			lines = append(lines, "", m.styles.subtle.Render("No matching conversations"), m.styles.subtle.Render("Press Esc to clear filter"))
		} else if m.unreadsOnly {
			lines = append(lines, "", m.styles.subtle.Render("✨ Inbox zero!"), m.styles.subtle.Render("Press u for All or / filter"))
		} else {
			lines = append(lines, "", m.styles.subtle.Render("No channels yet"))
		}
	} else {
		selRowIdx := max(0, m.sidebarCursorRow())
		maxRows := innerH - len(lines)
		if maxRows < 1 {
			maxRows = 1
		}
		m.sidebarMaxRows = maxRows
		maxScroll := len(m.sidebarRows) - maxRows
		if maxScroll < 0 {
			maxScroll = 0
		}
		// Keep the scroll viewport anchored as the cursor walks freely up and down inside it,
		// only scrolling when the cursor reaches the top or bottom edge (like Vim/Neovim explorers).
		if m.sidebarScroll > maxScroll {
			m.sidebarScroll = maxScroll
		}
		if m.sidebarScroll < 0 {
			m.sidebarScroll = 0
		}
		if selRowIdx < m.sidebarScroll {
			m.sidebarScroll = selRowIdx
			// If a section header sits directly above the newly focused row, include it too.
			if maxRows > 1 && m.sidebarScroll > 0 && !m.sidebarRows[m.sidebarScroll-1].isSelectable() {
				m.sidebarScroll--
			}
		} else if selRowIdx >= m.sidebarScroll+maxRows {
			m.sidebarScroll = selRowIdx - maxRows + 1
		}
		if m.sidebarScroll > maxScroll {
			m.sidebarScroll = maxScroll
		}
		if m.sidebarScroll < 0 {
			m.sidebarScroll = 0
		}
		start := m.sidebarScroll
		end := start + maxRows
		if end > len(m.sidebarRows) {
			end = len(m.sidebarRows)
		}

		chanCounter := 0
		for i := 0; i < start; i++ {
			if m.sidebarRows[i].isSelectable() {
				chanCounter++
			}
		}

		for i := start; i < end; i++ {
			row := m.sidebarRows[i]
			screenY := 1 + len(lines) // top border (1) + lines emitted so far
			if !row.isSelectable() {
				if row.sectionKey != "" {
					m.sidebarSectionHits[screenY] = row.sectionKey
				}
				style := m.styles.sectionTitle
				if i == selRowIdx && m.focus == focusSidebar {
					style = m.styles.itemSelected
				}
				lines = append(lines, style.Render(ansi.Truncate(row.section, innerW, "…")))
				continue
			}

			isCursor := i == selRowIdx
			m.sidebarHitY[screenY] = chanCounter
			chanCounter++

			var badgeText string
			badgeStyle := m.styles.badgeUnread
			var prefixPlain, prefixStyled, displayLabel string
			var nameStyle lipgloss.Style

			if row.thread != nil {
				th := *row.thread
				isActive := m.isActiveChannel(th.TeamID, th.ChannelID) && m.threadOpen && m.threadTS == th.ThreadTS
				if th.MentionCount > 0 {
					badgeText = fmt.Sprintf("@%d", th.MentionCount)
					badgeStyle = m.styles.badgeMention
				} else if th.UnreadCount > 0 {
					badgeText = fmt.Sprintf("%d", th.UnreadCount)
				}
				prefixPlain, prefixStyled, displayLabel = m.sidebarThreadPresentation(th, isActive)
				switch {
				case isActive:
					nameStyle = m.styles.itemActive
				case th.MentionCount > 0:
					nameStyle = m.styles.itemMention
				default:
					nameStyle = m.styles.itemUnread
				}
			} else {
				c := row.channel
				isActive := m.isActiveChannel(c.TeamID, c.ID) && !m.threadOpen
				_, hasDraft := m.draftsByKey[c.TeamID+"/"+c.ID+"/"]
				var badges []string
				if c.UnreadCount > 0 && !c.IsMuted && (!m.unreadsOnly || c.MentionCount == 0 && !hasDraft) {
					badges = append(badges, fmt.Sprint(c.UnreadCount))
				}
				if c.MentionCount > 0 && !c.IsMuted {
					badges = append(badges, fmt.Sprintf("@%d", c.MentionCount))
					badgeStyle = m.styles.badgeMention
				}
				if hasDraft && (!m.unreadsOnly || c.MentionCount == 0) {
					badges = append(badges, "✎")
					if c.MentionCount == 0 {
						badgeStyle = m.styles.badgeDraft
					}
				}
				badgeText = strings.Join(badges, " ")
				prefixPlain, prefixStyled, displayLabel = m.sidebarChannelPresentation(*c, isActive)
				nameStyle = m.styles.itemNormal
				switch {
				case isActive:
					nameStyle = m.styles.itemActive
				case c.MentionCount > 0 && !c.IsMuted:
					nameStyle = m.styles.itemMention
				case c.UnreadCount > 0 && !c.IsMuted:
					nameStyle = m.styles.itemUnread
				case c.IsMuted:
					nameStyle = m.styles.itemMuted
				}
			}

			displayLabel = sanitizeTerminalText(displayLabel)
			prefixW := lipgloss.Width(prefixPlain)
			badgeW := lipgloss.Width(badgeText)
			avail := innerW - prefixW - badgeW
			if badgeW > 0 {
				avail--
			}
			if avail < 4 {
				avail = 4
			}
			name := ansi.Truncate(displayLabel, avail, "…")
			nameW := lipgloss.Width(name)
			pad := innerW - prefixW - nameW - badgeW
			if pad < 0 {
				pad = 0
			}

			if isCursor && (m.focus == focusSidebar || m.sidebarFiltering) {
				full := prefixPlain + name + strings.Repeat(" ", pad) + badgeText
				lines = append(lines, m.styles.itemSelected.Width(innerW).MaxWidth(innerW).Render(ansi.Truncate(full, innerW, "")))
				continue
			}

			rendered := prefixStyled + nameStyle.Render(name) + strings.Repeat(" ", pad)
			if badgeText != "" {
				rendered += badgeStyle.Render(badgeText)
			}
			lines = append(lines, ansi.Truncate(rendered, innerW, ""))
		}
	}

	style := m.styles.sidebar
	if m.focus == focusSidebar || m.sidebarFiltering {
		style = m.styles.sidebarFocused
	}
	inner := clampLines(strings.Join(lines, "\n"), h-2)
	return style.Width(w).Height(h).MaxWidth(w).MaxHeight(h).Render(inner)
}

func (m *Model) sidebarThreadPresentation(th store.UnreadThread, isActive bool) (prefixPlain, prefixStyled, label string) {
	chName := sanitizeTerminalText(th.ChannelName)
	if chName == "" {
		if ch := m.threadParent(th); ch.DisplayName != "" {
			chName = sanitizeTerminalText(ch.DisplayName)
		} else {
			chName = "#" + sanitizeTerminalText(th.ChannelID)
		}
	}
	snippet := strings.TrimSpace(sanitizeTerminalText(th.RootText))
	if snippet == "" {
		snippet = strings.TrimSpace(sanitizeTerminalText(th.LatestText))
	}
	if snippet != "" {
		snippet = strings.Join(strings.Fields(snippet), " ")
		// Clean up simple <@U...> mentions using userByID if available.
		snippet = replaceQuickUserMentions(snippet, m.userByID)
		label = chName + " · " + snippet
	} else {
		label = chName + " (thread)"
	}
	if isActive {
		return "▸ ", m.styles.itemActive.Render("▸ "), label
	}
	if th.MentionCount > 0 {
		return "🧵 ", m.styles.itemMention.Render("🧵 "), label
	}
	return "🧵 ", m.styles.threadHint.Render("🧵 "), label
}

func replaceQuickUserMentions(s string, users map[string]store.User) string {
	for {
		start := strings.Index(s, "<@")
		if start < 0 {
			break
		}
		end := strings.IndexByte(s[start:], '>')
		if end < 0 {
			break
		}
		raw := s[start+2 : start+end]
		uid := raw
		if bar := strings.IndexByte(raw, '|'); bar >= 0 {
			uid = raw[:bar]
		}
		displayUID := sanitizeTerminalText(uid)
		rep := "@" + displayUID
		if u, ok := users[uid]; ok {
			if u.DisplayName != "" {
				rep = "@" + sanitizeTerminalText(u.DisplayName)
			} else if u.RealName != "" {
				rep = "@" + sanitizeTerminalText(u.RealName)
			} else if u.Name != "" {
				rep = "@" + sanitizeTerminalText(u.Name)
			}
		}
		s = s[:start] + rep + s[start+end+1:]
	}
	return s
}

func (m *Model) sidebarChannelPresentation(c store.Channel, isActive bool) (prefixPlain, prefixStyled, label string) {
	label = c.DisplayName
	switch c.Kind {
	case "dm":
		label = strings.TrimPrefix(label, "@")
		if selfID := m.selfUserIDForTeam(c.TeamID); selfID != "" && c.DMUserID == selfID {
			label += " (you)"
		}
		if m.isAppDM(c) {
			if isActive {
				return "▸ ", m.styles.itemActive.Render("▸ "), label
			}
			return "◈ ", m.styles.appIcon.Render("◈ "), label
		}
		if m.isUserOnline(c.DMUserID) {
			return "● ", m.styles.presenceOnline.Render("● "), label
		}
		if isActive {
			return "▸ ", m.styles.itemActive.Render("▸ "), label
		}
		return "○ ", m.styles.presenceAway.Render("○ "), label

	case "mpim":
		count := strings.Count(label, ",") + 1
		if count > 9 {
			count = 9
		}
		p := fmt.Sprintf("%d ", count)
		if isActive {
			return "▸ ", m.styles.itemActive.Render("▸ "), label
		}
		return p, m.styles.subtle.Render(p), label

	default:
		if c.IsPrivate {
			label = strings.TrimPrefix(label, "#")
			if c.IsMuted {
				return "🔇", "🔇", label
			}
			if isActive {
				return "▸ ", m.styles.itemActive.Render("▸ "), "🔒 " + label
			}
			return "  ", "  ", "🔒 " + label
		}
		if c.IsMuted {
			return "🔇", "🔇", label
		}
		if isActive {
			return "▸ ", m.styles.itemActive.Render("▸ "), label
		}
		if c.UnreadCount > 0 {
			return "• ", m.styles.badgeUnread.Render("• "), label
		}
		return "  ", "  ", label
	}
}

func sectionLabel(text string) string {
	return strings.Join(strings.Fields(sanitizeTerminalText(text)), " ")
}
