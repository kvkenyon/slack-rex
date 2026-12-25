package slack

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"

	"github.com/kvkenyon/slack-rex/internal/store"
)

var ErrSectionsUnsupported = errors.New("Slack sidebar sections are unavailable")
var ErrSectionsTemporary = errors.New("could not refresh Slack sidebar sections")
var ErrSectionsUnexpected = errors.New("unexpected or incomplete Slack sidebar layout")

// Section is the normalized sidebar home shared with the local cache.
type Section = store.Section

type sectionRecord struct {
	ID       string `json:"channel_section_id"`
	Type     string `json:"type"`
	Name     string `json:"name"`
	Emoji    string `json:"emoji"`
	Next     string `json:"next_channel_section_id"`
	Redacted bool   `json:"is_redacted"`
	Page     struct {
		Count  *int     `json:"count"`
		Cursor string   `json:"cursor"`
		IDs    []string `json:"channel_ids"`
	} `json:"channel_ids_page"`
}

// ListSections reads this session's sidebar in display order.
func (c *Client) ListSections(ctx context.Context) ([]Section, error) {
	var records []sectionRecord
	var total *int
	cursors := make(map[string]bool)
	params := url.Values{}
	for {
		var response struct {
			Count    *int            `json:"count"`
			Cursor   string          `json:"cursor"`
			Sections []sectionRecord `json:"channel_sections"`
		}
		if err := c.postForm(ctx, "users.channelSections.list", params, &response); err != nil {
			return nil, sectionReadError(err)
		}
		if response.Sections == nil {
			return nil, ErrSectionsUnexpected
		}
		if response.Count != nil {
			if total != nil && *total != *response.Count {
				return nil, ErrSectionsUnexpected
			}
			total = response.Count
		}
		records = append(records, response.Sections...)
		if total != nil && len(records) == *total {
			break
		}
		if response.Cursor == "" {
			if total != nil {
				return nil, ErrSectionsUnexpected
			}
			break
		}
		if cursors[response.Cursor] || len(response.Sections) == 0 || total != nil && len(records) > *total {
			return nil, ErrSectionsUnexpected
		}
		cursors[response.Cursor] = true
		params.Set("cursor", response.Cursor)
	}
	sections, err := orderedSections(records)
	if err != nil {
		return nil, err
	}
	for i, s := range sections {
		if s.Type == "stars" {
			ids, err := c.starredConversations(ctx)
			if err != nil {
				return nil, err
			}
			sections[i].ChannelIDs = ids
		}
	}
	// A preference failure must not discard a complete membership snapshot.
	if len(sections) > 0 {
		if prefs, err := c.readSectionPreferences(ctx); err == nil {
			for i := range sections {
				prefs.apply(&sections[i])
			}
		} else if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return sections, nil
}

func orderedSections(records []sectionRecord) ([]Section, error) {
	byID := make(map[string]sectionRecord, len(records))
	successors := make(map[string]bool, len(records))
	for _, r := range records {
		if r.Redacted || r.ID == "" || r.Type == "" || byID[r.ID].ID != "" {
			return nil, ErrSectionsUnexpected
		}
		if r.Type == "standard" && (r.Name == "" || r.Page.IDs == nil) {
			return nil, ErrSectionsUnexpected
		}
		// Some full pages still include a cursor. Never publish a truncated membership.
		if r.Page.Count != nil && *r.Page.Count != len(r.Page.IDs) || r.Page.Count == nil && r.Page.Cursor != "" {
			return nil, ErrSectionsUnexpected
		}
		seen := make(map[string]bool)
		for _, id := range r.Page.IDs {
			if id == "" || seen[id] {
				return nil, ErrSectionsUnexpected
			}
			seen[id] = true
		}
		byID[r.ID] = r
		if r.Next != "" {
			successors[r.Next] = true
		}
	}
	// Without links, preserve response order.
	if len(successors) > 0 {
		var head string
		for _, r := range records {
			if !successors[r.ID] {
				head = r.ID
				break
			}
		}
		for i := range records {
			r, ok := byID[head]
			if !ok {
				return nil, ErrSectionsUnexpected
			}
			records[i] = r
			delete(byID, head)
			head = r.Next
		}
		if head != "" {
			return nil, ErrSectionsUnexpected
		}
	}
	sections := make([]Section, 0, len(records))
	for _, r := range records {
		sections = append(sections, Section{ID: r.ID, Type: r.Type, Name: r.Name, Emoji: r.Emoji, ChannelIDs: r.Page.IDs})
	}
	return sections, nil
}

func sectionReadError(err error) error {
	if errors.Is(err, ErrAuthExpired) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var api *apiError
	var syntax *json.SyntaxError
	var mismatch *json.UnmarshalTypeError
	switch {
	case errors.As(err, &syntax), errors.As(err, &mismatch):
		return ErrSectionsUnexpected
	case errors.As(err, &api):
		switch api.code {
		case "":
			return ErrSectionsUnexpected
		case "unknown_method", "missing_scope", "not_allowed_token_type", "access_denied", "feature_not_enabled", "not_allowed", "restricted_action":
			return ErrSectionsUnsupported
		}
	}
	// HTTP and transport errors can contain private response data.
	return ErrSectionsTemporary
}

// Stars appear with an empty channel_ids_page. Only conversation stars belong in the sidebar.
func (c *Client) starredConversations(ctx context.Context) ([]string, error) {
	ids := []string{}
	cursors := map[string]bool{}
	params := url.Values{"limit": {"1000"}}
	var received int
	for page := 1; ; page++ {
		var response struct {
			Items []struct {
				Type    string `json:"type"`
				Channel string `json:"channel"`
			} `json:"items"`
			Metadata struct {
				Next string `json:"next_cursor"`
			} `json:"response_metadata"`
			Paging struct {
				Total int `json:"total"`
				Pages int `json:"pages"`
			} `json:"paging"`
		}
		if err := c.postForm(ctx, "stars.list", params, &response); err != nil {
			return nil, sectionReadError(err)
		}
		if response.Items == nil {
			return nil, ErrSectionsUnexpected
		}
		for _, item := range response.Items {
			switch item.Type {
			case "channel", "im", "mpim", "group":
				if item.Channel == "" {
					return nil, ErrSectionsUnexpected
				}
				ids = append(ids, item.Channel)
			}
		}
		received += len(response.Items)
		next := response.Metadata.Next
		if next == "" && received >= response.Paging.Total && page >= response.Paging.Pages {
			return ids, nil
		}
		if len(response.Items) == 0 || cursors[next] {
			return nil, ErrSectionsUnexpected
		}
		if next != "" {
			cursors[next] = true
			params.Set("cursor", next)
			params.Del("page")
		} else {
			params.Del("cursor")
			params.Set("page", strconv.Itoa(page+1))
		}
	}
}
