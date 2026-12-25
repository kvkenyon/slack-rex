package daemon

import (
	"context"
	"errors"
	"time"

	"github.com/kvkenyon/slack-rex/internal/rpc"
	"github.com/kvkenyon/slack-rex/internal/slack"
)

func (d *Daemon) refreshSections(ctx context.Context, rt *workspaceRuntime) error {
	rt.sectionMu.Lock()
	defer rt.sectionMu.Unlock()
	return d.refreshSectionsLocked(ctx, rt)
}

// Caller holds rt.sectionMu throughout the request and cache replacement.
func (d *Daemon) refreshSectionsLocked(ctx context.Context, rt *workspaceRuntime) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	team := rt.creds.TeamID
	sections, err := rt.client.ListSections(ctx)
	d.mu.Lock()
	if d.workspaces[team] != rt || rt.retired() {
		d.mu.Unlock()
		return context.Canceled
	}
	if err == nil {
		err = d.store.ReplaceSections(team, rt.creds.UserID, sections)
	}
	if err == nil || errors.Is(err, slack.ErrSectionsUnsupported) {
		rt.sectionsUnsupported = err != nil
	}
	// Section reads and writes use HTTP independently of the event stream.
	rt.sectionsFresh = err == nil && rt.authErr == ""
	d.mu.Unlock()
	d.rpcServer.Broadcast(rpc.Event{Type: "sections_changed", TeamID: team})
	return err
}

func (d *Daemon) sectionLayouts(teamID string) (map[string]rpc.SectionLayout, error) {
	layouts := make(map[string]rpc.SectionLayout)
	d.mu.RLock()
	defer d.mu.RUnlock()
	for team, rt := range d.workspaces {
		if (teamID != "" && teamID != team) || rt.retired() || rt.sectionsUnsupported {
			continue
		}
		sections, err := d.store.Sections(team, rt.creds.UserID)
		if err != nil {
			return nil, err
		}
		if sections != nil {
			layouts[team] = rpc.SectionLayout{Sections: sections, Editable: rt.sectionsFresh && rt.authErr == ""}
		}
	}
	return layouts, nil
}

func (d *Daemon) watchSections(rt *workspaceRuntime, interval time.Duration) {
	timer := time.NewTimer(interval)
	defer timer.Stop()
	for {
		select {
		case <-rt.ctx.Done():
			return
		case <-rt.sectionUpdates:
		case <-timer.C:
		}
		d.mu.RLock()
		// A dropped event stream doesn't imply the HTTP API is offline.
		// Keep polling without replaying mutations.
		canRead := rt.authErr == "" && !rt.sectionsUnsupported && !rt.retired()
		d.mu.RUnlock()
		delay := interval
		if canRead {
			if err := d.refreshSections(rt.ctx, rt); err != nil {
				delay = 5 * interval
			}
		}
		timer.Reset(delay)
	}
}
