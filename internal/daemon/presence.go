package daemon

import (
	"context"
	"time"

	"github.com/kvkenyon/slack-rex/internal/slack"
)

// presenceInterval is how often Slack is told the user is active. It only has to be shorter
// than Slack's own auto-away delay. Slack documents 10 minutes; a live test measured about 30.
const presenceInterval = time.Minute

// runPresence keeps the user shown as active in Slack for as long as the config asks for it.
// It never marks the user away: it goes quiet, and Slack's auto-away does the rest.
func (d *Daemon) runPresence(ctx context.Context) {
	ticker := time.NewTicker(presenceInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-d.presenceWake:
		}
		d.signalPresence(time.Now())
	}
}

// wakePresence re-evaluates presence now instead of at the next interval.
func (d *Daemon) wakePresence() {
	select {
	case d.presenceWake <- struct{}{}:
	default:
	}
}

// noteUse records that the user just did something in slack-rex.
func (d *Daemon) noteUse(now time.Time) {
	d.mu.Lock()
	// Drop the monotonic reading: it stops while the computer sleeps, and sleep counts as idle.
	d.lastUse = now.Round(0)
	d.mu.Unlock()
	d.wakePresence()
}

func (d *Daemon) signalPresence(now time.Time) {
	d.mu.RLock()
	var streams []*slack.Stream
	if d.cfg.ShowsActive(d.lastUse, now) {
		for _, rt := range d.workspaces {
			if rt.connected && rt.stream != nil {
				streams = append(streams, rt.stream)
			}
		}
	}
	d.mu.RUnlock()
	for _, s := range streams {
		// A failed write means the socket is down; reconnecting signals again.
		_ = s.SendActivity()
	}
}
