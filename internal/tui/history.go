package tui

import (
	"context"
	"fmt"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/kvkenyon/slack-rex/internal/rpc"
	"github.com/kvkenyon/slack-rex/internal/store"
)

const (
	olderPageSize = 100
	// Moving up within this many messages (keys) or lines (wheel) of the top loads the next page.
	olderKeyMargin   = 5
	olderWheelMargin = 20
	// reloadPageSize bounds each reply when a long timeline reloads; the socket limits reply size.
	reloadPageSize = 500
)

// olderHistory tracks loading messages above the top of one conversation's timeline.
type olderHistory struct {
	teamID, channelID string
	loadingBefore     string // ts the page being loaded ends before; empty when idle
	start             string // ts of the conversation's first message, once known
}

type olderMessagesMsg struct {
	seq               uint64
	teamID, channelID string
	before            string
	messages          []store.Message
	hasMore           bool
	err               error
}

// scrollAnchor is a screen position relative to a message. Lines are counted from the
// message's end because its day divider and author line depend on the message above it.
type scrollAnchor struct {
	ts           string
	linesFromEnd int
}

// loadOlderCmd loads the page above the timeline unless it is loading or there is none.
// atTop says the user is trying to move past the first message.
func (m *Model) loadOlderCmd(atTop bool) tea.Cmd {
	if m.client == nil || m.triageMode || m.activeChan == nil || len(m.messages) == 0 {
		return nil
	}
	first := m.messages[0]
	if !m.isActiveChannel(first.TeamID, first.ChannelID) {
		return nil // the timeline still shows the conversation the user just left
	}
	if m.older.teamID != first.TeamID || m.older.channelID != first.ChannelID {
		m.older = olderHistory{teamID: first.TeamID, channelID: first.ChannelID}
	}
	if m.older.loadingBefore != "" {
		return nil
	}
	if m.older.start != "" && first.TS <= m.older.start {
		if atTop && m.statusLine == "" {
			return m.setStatus("No older messages")
		}
		return nil
	}
	m.older.loadingBefore = first.TS
	client, parent, seq := m.client, m.ctx, m.channelSeq
	return tea.Batch(m.setStatus("Loading older messages…"), func() tea.Msg {
		ctx, cancel := context.WithTimeout(parent, 12*time.Second)
		defer cancel()
		var res rpc.MessagesBeforeResult
		err := client.Call(ctx, "messages_before", rpc.MessagesBeforeParams{
			TeamID:  first.TeamID,
			Channel: first.ChannelID,
			Before:  first.TS,
			Limit:   olderPageSize,
		}, &res)
		return olderMessagesMsg{
			seq: seq, teamID: first.TeamID, channelID: first.ChannelID, before: first.TS,
			messages: res.Messages, hasMore: res.HasMore, err: err,
		}
	})
}

// addOlderMessages puts a loaded page above the timeline without moving what is on screen.
func (m *Model) addOlderMessages(msg olderMessagesMsg) tea.Cmd {
	if msg.seq != m.channelSeq || msg.teamID != m.older.teamID || msg.channelID != m.older.channelID || msg.before != m.older.loadingBefore {
		return nil
	}
	m.older.loadingBefore = ""
	if !m.isActiveChannel(msg.teamID, msg.channelID) {
		return nil
	}
	if msg.err != nil {
		return m.setError("Couldn't load older messages: " + msg.err.Error())
	}
	if len(m.messages) == 0 || !m.inActiveChannel(m.messages[0]) || m.messages[0].TS != msg.before {
		return nil // the timeline changed meanwhile, so this page may not join it
	}
	if n := len(msg.messages); n > 0 {
		m.timelineCache.holdPosition(m.timelineScroll)
		m.messages = append(msg.messages[:n:n], m.messages...)
		m.msgIdx += n
		m.msgCacheRev++
	}
	status := fmt.Sprintf("Loaded %d older messages", len(msg.messages))
	if !msg.hasMore {
		m.older.start = m.messages[0].TS
		status = "No older messages"
		if len(msg.messages) > 0 {
			status = "Reached the oldest message"
		}
	}
	return tea.Batch(
		m.setStatus(status),
		m.queueAvatarsCmd(msg.teamID, msg.messages),
		m.queueMessageCustomEmojisCmd(msg.teamID, msg.messages),
	)
}

// extendBack adds cached pages to msgs until it covers everything from through onward.
// It also returns the ts from which the result is complete.
func extendBack(ctx context.Context, call func(context.Context, string, any, any) error, ch store.Channel, msgs []store.Message, through string) ([]store.Message, string) {
	for len(msgs) > 0 && msgs[0].TS > through {
		var res rpc.MessagesBeforeResult
		if err := call(ctx, "messages_before", rpc.MessagesBeforeParams{
			TeamID:  ch.TeamID,
			Channel: ch.ID,
			Before:  msgs[0].TS,
			Limit:   reloadPageSize,
			Cached:  true,
		}, &res); err != nil {
			return msgs, msgs[0].TS
		}
		page := res.Messages
		for len(page) > 0 && page[0].TS < through {
			page = page[1:]
		}
		if len(page) == 0 {
			break // the message at through was deleted
		}
		msgs = append(page[:len(page):len(page)], msgs...)
	}
	return msgs, through
}

// joinOlder keeps shown messages from before a reload's range, such as a page that
// arrived while it ran. The reload is complete from the ts in from.
func joinOlder(shown, reloaded []store.Message, from string) []store.Message {
	if len(shown) == 0 || len(reloaded) == 0 {
		return reloaded
	}
	if from == "" || reloaded[0].TS < from {
		from = reloaded[0].TS
	}
	if shown[len(shown)-1].TS < from {
		return reloaded // messages in between are missing
	}
	n := 0
	for shown[n].TS < from {
		n++
	}
	return append(shown[:n:n], reloaded...)
}

// holdPosition makes the next render keep the line at top where it is on screen.
func (c *msgListCache) holdPosition(top int) {
	if top < 0 || !c.valid || c.anchor.ts != "" {
		return
	}
	for _, sp := range c.spans {
		if sp.end > top {
			c.anchor = scrollAnchor{ts: sp.ts, linesFromEnd: sp.end - top}
			return
		}
	}
}

// takeHeldPosition returns the new top line for a held position and releases it.
func (c *msgListCache) takeHeldPosition() (int, bool) {
	a := c.anchor
	c.anchor = scrollAnchor{}
	if a.ts == "" {
		return 0, false
	}
	for _, sp := range c.spans {
		if sp.ts == a.ts {
			return max(0, sp.end-a.linesFromEnd), true
		}
	}
	return 0, false
}
