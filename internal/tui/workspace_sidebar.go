package tui

import (
	"slices"

	"github.com/kvkenyon/slack-rex/internal/rpc"
	"github.com/kvkenyon/slack-rex/internal/store"
)

// Desktop may return both an enterprise session and its underlying workspace.
// Only combine an unambiguous pair for the same account when the workspace
// contains every conversation in the enterprise snapshot. Keep team IDs on
// individual rows so opening a conversation still uses its own session.
func (b *bootstrapMsg) combineEnterpriseLogins() map[string]string {
	aliases := rpc.SidebarAliases(b.status.Workspaces, b.channels, b.sections)
	for alias, primary := range aliases {
		primaryIDs := make(map[string]bool)
		for _, ch := range b.channels {
			if ch.TeamID == primary {
				primaryIDs[ch.ID] = true
			}
		}
		b.channels = slices.DeleteFunc(slices.Clone(b.channels), func(c store.Channel) bool {
			return c.TeamID == alias && primaryIDs[c.ID]
		})
		seen := make(map[[2]string]bool)
		for _, th := range b.unreadThreads {
			if th.TeamID == primary {
				seen[[2]string{th.ChannelID, th.ThreadTS}] = true
			}
		}
		b.unreadThreads = slices.DeleteFunc(slices.Clone(b.unreadThreads), func(th store.UnreadThread) bool {
			return th.TeamID == alias && seen[[2]string{th.ChannelID, th.ThreadTS}]
		})
	}
	return aliases
}
