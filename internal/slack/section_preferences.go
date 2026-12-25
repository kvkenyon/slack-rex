package slack

import (
	"context"
	"encoding/json"
)

// Only the fresh, in-memory read retains unknown section keys for read-modify-write.
type sectionPreferences struct {
	Sections              map[string]json.RawMessage
	SidebarBehavior       string
	ChannelSort           string
	FilterDormantChannels bool
}

func (c *Client) readSectionPreferences(ctx context.Context) (sectionPreferences, error) {
	var response struct {
		Prefs struct {
			Sections              json.RawMessage `json:"channel_sections"`
			SidebarBehavior       string          `json:"sidebar_behavior"`
			ChannelSort           string          `json:"channel_sort"`
			FilterDormantChannels bool            `json:"filter_dormant_channels"`
		} `json:"prefs"`
	}
	if err := c.postForm(ctx, "users.prefs.get", nil, &response); err != nil {
		return sectionPreferences{}, sectionReadError(err)
	}
	p := response.Prefs
	raw := p.Sections
	if len(raw) > 0 && raw[0] == '"' {
		var encoded string
		if err := json.Unmarshal(raw, &encoded); err != nil {
			return sectionPreferences{}, ErrSectionsUnexpected
		}
		raw = []byte(encoded)
	}
	var sections map[string]json.RawMessage
	if err := json.Unmarshal(raw, &sections); err != nil || sections == nil {
		return sectionPreferences{}, ErrSectionsUnexpected
	}
	return sectionPreferences{Sections: sections, SidebarBehavior: p.SidebarBehavior, ChannelSort: p.ChannelSort, FilterDormantChannels: p.FilterDormantChannels}, nil
}

func (p sectionPreferences) apply(s *Section) {
	var entry struct {
		Sort    string `json:"sort"`
		Sidebar string `json:"sidebar"`
	}
	if raw, ok := p.Sections[s.ID]; ok {
		if err := json.Unmarshal(raw, &entry); err != nil {
			return
		}
	}
	if entry.Sort == "" {
		entry.Sort = p.ChannelSort
	}
	s.Sort = "alphabetical"
	switch entry.Sort {
	case "recent", "priority":
		s.Sort = entry.Sort
	case "recent_dms":
		if s.Type == "direct_messages" {
			s.Sort = "recent"
		}
	}
	s.Filter = "all"
	switch p.SidebarBehavior {
	case "hide_read_channels":
		s.Filter = "unread"
	case "hide_inactive_channels":
		s.Filter = "active"
	case "show_mentions_only":
		s.Filter = "mentions"
	case "hide_read_channels_unless_starred":
		switch entry.Sidebar {
		case "all", "active", "mentions":
			s.Filter = entry.Sidebar
		case "hid":
			s.Filter = "unread"
		case "today", "d7", "d30":
			s.Filter = "active"
		default:
			switch s.Type {
			case "standard", "stars":
				if p.FilterDormantChannels {
					s.Filter = "active"
				}
			case "channels", "direct_messages", "org_channels", "recent_apps", "shared_channels", "slack_connect":
				s.Filter = "unread"
			}
		}
	}
	if s.Type == "direct_messages" && s.Filter == "mentions" {
		s.Filter = "unread"
	}
}
