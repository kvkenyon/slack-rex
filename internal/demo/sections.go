package demo

import (
	"errors"
	"fmt"
	"slices"

	"github.com/kvkenyon/slack-rex/internal/rpc"
	"github.com/kvkenyon/slack-rex/internal/store"
)

// Demo edits stay in the temporary workspace. Each RPC reads its own copy,
// so rejecting a request leaves the previous layout intact.
func (s *Server) editSection(p rpc.SectionEditParams) (rpc.SectionLayout, error) {
	var empty rpc.SectionLayout
	if p.TeamID != demoTeamID || p.SourceTeamID != "" {
		return empty, errors.New("unknown demo workspace")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sections, err := s.store.Sections(demoTeamID, demoSelfID)
	if err != nil {
		return empty, err
	}
	find := func(id string) int {
		return slices.IndexFunc(sections, func(v store.Section) bool { return v.ID == id })
	}
	i := find(p.SectionID)
	if i < 0 && p.Action != "create" && p.Action != "reorder" && !(p.Action == "move" && p.SectionID == "") {
		return empty, errors.New("unknown demo section")
	}
	switch p.Action {
	case "create":
		if p.Name == "" {
			return empty, errors.New("section name required")
		}
		next := store.Section{ID: fmt.Sprintf("S%d", len(sections)+1), Type: "standard", Name: p.Name, Sort: "alphabetical", Filter: "all"}
		for n := len(sections) + 2; find(next.ID) >= 0; n++ {
			next.ID = fmt.Sprintf("S%d", n)
		}
		if p.Emoji != nil {
			next.Emoji = *p.Emoji
		}
		sections = append(sections, next)
	case "update":
		if p.Name != "" {
			sections[i].Name = p.Name
		}
		if p.Emoji != nil {
			sections[i].Emoji = *p.Emoji
		}
	case "preferences":
		if p.Sort != "" {
			sections[i].Sort = p.Sort
		}
		if p.Filter != "" {
			sections[i].Filter = p.Filter
		}
	case "delete":
		if p.ConfirmCount == nil || *p.ConfirmCount != len(sections[i].ChannelIDs) {
			return empty, errors.New("confirm the current conversation count")
		}
		sections = slices.Delete(sections, i, i+1)
	case "reorder":
		if len(p.Order) != len(sections) || p.ExpectedOrder != nil && !slices.EqualFunc(p.ExpectedOrder, sections, func(id string, v store.Section) bool { return id == v.ID }) {
			return empty, errors.New("section order changed")
		}
		ordered := make([]store.Section, 0, len(sections))
		for j, id := range p.Order {
			n := find(id)
			if n < 0 || slices.Contains(p.Order[:j], id) {
				return empty, errors.New("invalid section order")
			}
			ordered = append(ordered, sections[n])
		}
		sections = ordered
	case "move":
		channels, err := s.store.ListChannels(demoTeamID)
		if err != nil {
			return empty, err
		}
		if len(p.ChannelIDs) == 0 {
			return empty, errors.New("select a conversation")
		}
		for j, id := range p.ChannelIDs {
			if slices.Contains(p.ChannelIDs[:j], id) || !slices.ContainsFunc(channels, func(c store.Channel) bool { return c.ID == id }) {
				return empty, errors.New("invalid demo conversation")
			}
		}
		for n := range sections {
			sections[n].ChannelIDs = slices.DeleteFunc(sections[n].ChannelIDs, func(id string) bool { return slices.Contains(p.ChannelIDs, id) })
		}
		if i >= 0 {
			sections[i].ChannelIDs = append(sections[i].ChannelIDs, p.ChannelIDs...)
		}
	default:
		return empty, errors.New("unknown demo section action")
	}
	if err := s.store.ReplaceSections(demoTeamID, demoSelfID, sections); err != nil {
		return empty, err
	}
	s.rpcServer.Broadcast(rpc.Event{Type: "sections_changed", TeamID: demoTeamID})
	return rpc.SectionLayout{Editable: true, Sections: sections}, nil
}
