package daemon

import (
	"context"
	"errors"

	"github.com/kvkenyon/slack-rex/internal/rpc"
	"github.com/kvkenyon/slack-rex/internal/store"
)

// messagesBefore returns the page of messages just before p.Before. The cache can
// have holes, so it asks Slack first and uses the cache alone only when Slack
// can't be reached.
func (d *Daemon) messagesBefore(ctx context.Context, p rpc.MessagesBeforeParams) (rpc.MessagesBeforeResult, error) {
	var res rpc.MessagesBeforeResult
	if p.Before == "" {
		return res, errors.New("before is required")
	}
	ch, err := d.store.ResolveChannel(p.TeamID, p.Channel)
	if err != nil {
		return res, err
	}
	limit := p.Limit
	if limit <= 0 {
		limit = 50
	}

	from, slackHasMore := "", false
	var slackErr error
	if !p.Cached {
		var fetched []store.Message
		fetched, slackHasMore, slackErr = d.fetchBefore(ctx, ch, p.Before, limit)
		if slackHasMore && len(fetched) == 0 {
			// Any cached messages could follow a hole of unknown size.
			return res, errors.New("Slack has older messages but sent none")
		}
		for _, m := range fetched {
			if err := d.store.UpsertMessage(m); err != nil {
				return res, err
			}
			// Slack may send a short page. Cached messages older than it could
			// follow a hole, so leave them for the next page.
			if slackHasMore && (from == "" || m.TS < from) {
				from = m.TS
			}
		}
	}

	list := func() ([]store.Message, error) {
		return d.store.ListMessagesBefore(ch.TeamID, ch.ID, p.Before, from, limit)
	}
	msgs, err := list()
	if err != nil {
		return res, err
	}
	if slackErr != nil && len(msgs) == 0 {
		return res, slackErr
	}
	if !p.Cached && d.hydrateMissingUsers(ctx, ch.TeamID, collectUserIDsFromMessages(msgs)) {
		if msgs, err = list(); err != nil {
			return res, err
		}
	}
	return rpc.MessagesBeforeResult{
		Channel:  ch,
		Messages: msgs,
		HasMore:  slackHasMore || slackErr != nil || len(msgs) == limit,
	}, nil
}

func (d *Daemon) fetchBefore(ctx context.Context, ch store.Channel, before string, limit int) ([]store.Message, bool, error) {
	rt, err := d.getRuntime(ch.TeamID)
	if err != nil {
		return nil, false, err
	}
	return rt.client.ConversationsHistoryBefore(ctx, ch.ID, before, limit)
}
