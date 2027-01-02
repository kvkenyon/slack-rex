package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/kvkenyon/slack-rex/internal/store"
)

type reactionDrawer struct {
	focus             focusArea
	team, channel, ts string
	page, pages       int
}

// A zero limit means the cached message list has no drawer.
type drawerLayout struct{ index, limit, page int }

func (d *reactionDrawer) matches(m *Model) bool {
	msg := m.selectedMessage()
	return m.focus == d.focus && msg != nil && msg.TeamID == d.team && msg.ChannelID == d.channel && msg.TS == d.ts && len(msg.Reactions) > 0
}

func (m *Model) renderReactionDrawer(msg store.Message, width, limit int) string {
	var rows []string
	for _, r := range msg.Reactions {
		var names []string
		for _, id := range r.Users {
			label := id
			if u, ok := m.userByID[id]; ok && (u.TeamID == "" || u.TeamID == msg.TeamID) {
				label = u.BestName()
			}
			names = append(names, singleLinePreviewStr(sanitizeTerminalText(label), 72))
		}
		if missing := r.Count - len(r.Users); missing > 0 {
			names = append(names, fmt.Sprintf("+%d more (names unavailable)", missing))
		}
		emoji := LookupEmojiForTeam(msg.TeamID, sanitizeTerminalText(r.Name))
		// Leave room for names even when a custom emoji falls back to a long shortcode.
		emoji = clampLineWidth(emoji, max(2, width/3))
		prefix := m.styles.subtle.Render("  │ ") + emoji + "  "
		available := max(1, width-ansi.StringWidth(prefix))
		for _, line := range strings.Split(ansi.Wrap(strings.Join(names, ", "), available, ""), "\n") {
			rows = append(rows, prefix+line)
		}
	}
	d := m.drawer
	d.pages = (len(rows) + limit - 1) / limit
	d.page = min(d.page, max(0, d.pages-1))
	start := d.page * limit
	visible := rows[start:min(start+limit, len(rows))]
	if d.pages > 1 {
		visible = append(visible, m.styles.subtle.Render(fmt.Sprintf("  ╰ PgUp/PgDn · %d/%d", d.page+1, d.pages)))
	}
	return strings.Join(visible, "\n")
}
