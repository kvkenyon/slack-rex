package daemon

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/kvkenyon/slack-rex/internal/rpc"
	"github.com/kvkenyon/slack-rex/internal/slack"
	"github.com/kvkenyon/slack-rex/internal/store"
)

func (d *Daemon) editSection(ctx context.Context, p rpc.SectionEditParams) (rpc.SectionLayout, error) {
	var empty rpc.SectionLayout
	d.mu.RLock()
	rt := d.workspaces[p.TeamID]
	d.mu.RUnlock()
	if rt == nil || p.TeamID == "" {
		return empty, errors.New("unknown workspace")
	}
	rt.sectionMu.Lock()
	defer rt.sectionMu.Unlock()
	if err := d.checkEditable(rt, p.Action != "move"); err != nil {
		return empty, err
	}
	if err := d.refreshSectionsLocked(ctx, rt); err != nil {
		return empty, err
	}
	before, err := d.store.Sections(p.TeamID, rt.creds.UserID)
	if err != nil {
		return empty, err
	}
	byID := map[string]slack.Section{}
	for _, s := range before {
		byID[s.ID] = s
	}
	if err := d.checkEditable(rt, true); err != nil {
		return empty, err
	}
	var writeErr error
	switch p.Action {
	case "preferences":
		writeErr = rt.client.SetSectionPreferences(ctx, byID[p.SectionID], p.Sort, p.Filter)
	case "update":
		writeErr = rt.client.UpdateSection(ctx, byID[p.SectionID], p.Name, p.Emoji)
	case "delete":
		target := byID[p.SectionID]
		if target.Type != "standard" {
			return empty, errors.New("only custom sections can be deleted")
		}
		if p.ConfirmCount == nil || *p.ConfirmCount != len(target.ChannelIDs) {
			return empty, fmt.Errorf("confirm deletion for %d conversations", len(target.ChannelIDs))
		}
		writeErr = rt.client.DeleteSection(ctx, target)
	case "reorder":
		if p.ExpectedOrder != nil && !slices.EqualFunc(p.ExpectedOrder, before, func(id string, s slack.Section) bool { return id == s.ID }) {
			return empty, errors.New("section order changed in Slack, cancel and reopen the menu")
		}
		if len(p.Order) == 0 || len(p.Order) != len(before) {
			return empty, errors.New("provide the complete section order")
		}
		ordered := make([]slack.Section, len(before))
		for i, id := range p.Order {
			ordered[i] = byID[id]
		}
		writeErr = rt.client.ReorderSections(ctx, before, ordered)
	case "move":
		if p.SectionID != "" && byID[p.SectionID].Type != "standard" && byID[p.SectionID].Type != "stars" {
			return empty, errors.New("unknown destination")
		}
		channels, err := d.moveSource(p)
		if err != nil {
			return empty, err
		}
		known := map[string]bool{}
		for _, ch := range channels {
			known[ch.ID] = true
		}
		if len(p.ChannelIDs) == 0 {
			return empty, errors.New("select conversations to move")
		}
		for _, id := range p.ChannelIDs {
			if !known[id] {
				return empty, errors.New("unknown or repeated conversation in this workspace")
			}
			delete(known, id)
		}
		writeErr = moveChannels(ctx, rt.client, before, p)
	case "create":
		var emoji string
		if p.Emoji != nil {
			emoji = *p.Emoji
		}
		p.SectionID, writeErr = rt.client.CreateSection(ctx, p.Name, emoji)
	default:
		return empty, slack.ErrSectionsUnsupported
	}
	if err := d.refreshSectionsLocked(context.WithoutCancel(ctx), rt); err != nil {
		return empty, fmt.Errorf("%w: %v", slack.ErrSectionWriteUncertain, err)
	}
	layouts, err := d.sectionLayouts(p.TeamID)
	if err != nil {
		return empty, err
	}
	after, ok := layouts[p.TeamID]
	if !ok {
		return empty, slack.ErrSectionWriteUncertain
	}
	// Preferences require an explicit override. A matching inherited value
	// in the effective layout cannot resolve an uncertain preference write.
	if p.Action == "preferences" && writeErr != nil {
		return empty, writeErr
	}
	if p.Action != "move" && writeErr != nil && !errors.Is(writeErr, slack.ErrSectionWriteUncertain) {
		return empty, writeErr
	}
	if err := confirmEdit(p, byID, after.Sections); err != nil {
		return empty, errors.Join(err, writeErr)
	}
	return after, nil
}

func sameMembers(a, b slack.Section) bool {
	return slices.Equal(slices.Sorted(slices.Values(a.ChannelIDs)), slices.Sorted(slices.Values(b.ChannelIDs)))
}

func confirmEdit(p rpc.SectionEditParams, before map[string]slack.Section, after []slack.Section) error {
	switch p.Action {
	case "preferences":
		for _, s := range after {
			if s.ID == p.SectionID && s.Type == "standard" && (p.Sort == "" || s.Sort == p.Sort) && (p.Filter == "" || s.Filter == p.Filter) {
				return nil
			}
		}
		return slack.ErrSectionWriteUncertain
	case "move":
		var failed []string
		for _, id := range p.ChannelIDs {
			if !inHome(after, id, p.SectionID) {
				failed = append(failed, id)
			}
		}
		if len(failed) > 0 {
			return fmt.Errorf("move unconfirmed for %s", strings.Join(failed, ", "))
		}
	case "delete":
		for _, s := range after {
			if s.ID == p.SectionID {
				return slack.ErrSectionWriteUncertain
			}
		}
		for _, id := range before[p.SectionID].ChannelIDs {
			if !inHome(after, id, "") {
				return slack.ErrSectionWriteUncertain
			}
		}
	case "reorder":
		if len(after) != len(p.Order) {
			return slack.ErrSectionWriteUncertain
		}
		for i, s := range after {
			old := before[s.ID]
			if s.ID != p.Order[i] || s.Type != old.Type || s.Name != old.Name || s.Emoji != old.Emoji || !sameMembers(s, old) {
				return slack.ErrSectionWriteUncertain
			}
		}
	case "update", "create":
		matches := 0
		for _, s := range after {
			if s.Type != "standard" || (p.SectionID != "" && s.ID != p.SectionID) {
				continue
			}
			if p.Action == "create" && (before[s.ID].ID != "" || len(s.ChannelIDs) > 0) {
				continue
			}
			if p.Action == "update" {
				old := before[s.ID]
				if !sameMembers(s, old) ||
					(p.Name == "" && s.Name != old.Name) || (p.Emoji == nil && s.Emoji != old.Emoji) {
					return slack.ErrSectionWriteUncertain
				}
			}
			if (p.Name == "" || s.Name == p.Name) && (p.Emoji == nil || s.Emoji == *p.Emoji) {
				matches++
			}
		}
		if matches != 1 {
			return slack.ErrSectionWriteUncertain
		}
	}
	return nil
}

func (d *Daemon) moveSource(p rpc.SectionEditParams) ([]store.Channel, error) {
	target, err := d.store.ListChannels(p.TeamID)
	if err != nil || p.SourceTeamID == "" {
		return target, err
	}
	source, err := d.store.ListChannels(p.SourceTeamID)
	if err != nil {
		return nil, err
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	var workspaces []rpc.WorkspaceStatus
	layouts := map[string]rpc.SectionLayout{}
	for id, rt := range d.workspaces {
		if rt.retired() {
			continue
		}
		workspaces = append(workspaces, rpc.WorkspaceStatus{TeamID: id, TeamName: rt.creds.TeamName, UserID: rt.creds.UserID})
		if id != p.TeamID && id != p.SourceTeamID {
			continue
		}
		if rt.authErr != "" {
			return nil, errors.New("login unavailable")
		}
		sections, err := d.store.Sections(id, rt.creds.UserID)
		if err != nil {
			return nil, err
		}
		layouts[id] = rpc.SectionLayout{Sections: sections}
	}
	if rpc.SidebarAliases(workspaces, append(target, source...), layouts)[p.SourceTeamID] != p.TeamID {
		return nil, errors.New("conversation login no longer matches this workspace")
	}
	return source, nil
}

// Moves can start from a cached picker while the event stream reconnects.
// A successful live section refresh is mandatory before any write.
func (d *Daemon) checkEditable(rt *workspaceRuntime, requireFresh bool) error {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.workspaces[rt.creds.TeamID] != rt || rt.retired() || rt.authErr != "" {
		return errors.New("workspace offline, section edits unavailable")
	}
	if rt.sectionsUnsupported {
		return slack.ErrSectionsUnsupported
	}
	if requireFresh && !rt.sectionsFresh {
		return errors.New("refresh sections before editing")
	}
	return nil
}

func inHome(sections []slack.Section, id, dest string) bool {
	found := dest == ""
	for _, s := range sections {
		if (s.Type == "standard" || s.Type == "stars") && slices.Contains(s.ChannelIDs, id) {
			if s.ID != dest {
				return false
			}
			found = true
		}
	}
	return found
}

// Add the new home before removing stars so a failed move preserves favorites.
func moveChannels(ctx context.Context, c *slack.Client, sections []slack.Section, p rpc.SectionEditParams) error {
	var insert, remove []slack.SectionMembership
	var star, unstar []string
	for _, s := range sections {
		var ids []string
		for _, id := range p.ChannelIDs {
			if slices.Contains(s.ChannelIDs, id) != (s.ID == p.SectionID) {
				ids = append(ids, id)
			}
		}
		if len(ids) == 0 {
			continue
		}
		switch s.Type {
		case "standard":
			m := slack.SectionMembership{SectionID: s.ID, ChannelIDs: ids}
			if s.ID == p.SectionID {
				insert = append(insert, m)
			} else {
				remove = append(remove, m)
			}
		case "stars":
			if s.ID == p.SectionID {
				star = ids
			} else {
				unstar = ids
			}
		}
	}
	for _, id := range star {
		if err := c.SetConversationStar(ctx, id, true); err != nil {
			return err
		}
	}
	if len(insert)+len(remove) > 0 {
		if err := c.MoveSectionChannels(ctx, insert, remove); err != nil {
			return err
		}
	}
	for _, id := range unstar {
		if err := c.SetConversationStar(ctx, id, false); err != nil {
			return err
		}
	}
	return nil
}
