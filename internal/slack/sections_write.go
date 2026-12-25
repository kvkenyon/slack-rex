package slack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/kvkenyon/slack-rex/internal/sectionorder"
)

func (c *Client) CreateSection(ctx context.Context, name, emoji string) (string, error) {
	if strings.TrimSpace(name) == "" {
		return "", errors.New("section name required")
	}
	if strings.ContainsAny(emoji, " :\t\n\r") {
		return "", errors.New("use a bare emoji name")
	}
	params := url.Values{"name": {name}, "emoji": {emoji}}
	var response struct {
		ID      string `json:"channel_section_id"`
		Section struct {
			ID string `json:"channel_section_id"`
		} `json:"channel_section"`
	}
	if err := c.writeSection(ctx, "users.channelSections.create", params, &response); err != nil {
		return "", err
	}
	if response.ID == "" {
		response.ID = response.Section.ID
	}
	if response.ID == "" || response.Section.ID != "" && response.ID != response.Section.ID {
		return "", ErrSectionWriteUncertain
	}
	return response.ID, nil
}

var ErrSectionWriteUncertain = errors.New("section edit may have taken effect, refresh before retrying")

// A successful acknowledgement still requires confirmation against ListSections.
func (c *Client) writeSection(ctx context.Context, method string, params url.Values, dst any) error {
	err := c.postForm(ctx, method, params, dst)
	if err == nil || errors.Is(err, ErrAuthExpired) {
		return err
	}
	var api *apiError
	if errors.As(err, &api) {
		switch api.code {
		case "", "internal_error", "fatal_error", "request_timeout", "service_unavailable":
			return ErrSectionWriteUncertain
		case "unknown_method", "invalid_arguments", "access_denied", "missing_scope", "not_allowed_token_type", "feature_not_enabled", "not_allowed", "restricted_action", "ratelimited":
			return err
		default:
			return errors.New("Slack rejected the section change")
		}
	}
	return ErrSectionWriteUncertain
}

// UpdateSection leaves the name unchanged when empty and the emoji unchanged when nil.
func (c *Client) UpdateSection(ctx context.Context, s Section, name string, emoji *string) error {
	if s.ID == "" || s.Type != "standard" {
		return errors.New("only custom sections can be edited")
	}
	if strings.TrimSpace(name) == "" && (name != "" || emoji == nil) {
		return errors.New("section name or emoji required")
	}
	// Slack replaces both fields. Preserve omitted values from the fresh layout.
	if name != "" {
		s.Name = name
	}
	if emoji != nil {
		s.Emoji = *emoji
	}
	return c.setSection(ctx, s, "")
}

func (c *Client) setSection(ctx context.Context, s Section, next string) error {
	if strings.TrimSpace(s.Name) == "" {
		return errors.New("section name required")
	}
	if strings.ContainsAny(s.Emoji, " :\t\n\r") {
		return errors.New("use a bare emoji name")
	}
	params := url.Values{"channel_section_id": {s.ID}, "name": {s.Name}, "emoji": {s.Emoji}}
	if next != "" {
		params.Set("next_channel_section_id", next)
	}
	return c.writeSection(ctx, "users.channelSections.set", params, nil)
}

func (c *Client) DeleteSection(ctx context.Context, s Section) error {
	if s.ID == "" || s.Type != "standard" {
		return errors.New("only custom sections can be deleted")
	}
	return c.writeSection(ctx, "users.channelSections.delete", url.Values{"channel_section_id": {s.ID}}, nil)
}

// ReorderSections moves only custom sections, each before a known successor.
func (c *Client) ReorderSections(ctx context.Context, before, ordered []Section) error {
	moves, err := sectionorder.Plan(before, ordered)
	if err != nil {
		return err
	}
	for writes, move := range moves {
		if err := c.setSection(ctx, move.Section, move.BeforeID); err != nil {
			if writes > 0 {
				return fmt.Errorf("%w (%d section moves acknowledged): %w", ErrSectionWriteUncertain, writes, err)
			}
			return err
		}
	}
	return nil
}

type SectionMembership struct {
	SectionID  string   `json:"channel_section_id"`
	ChannelIDs []string `json:"channel_ids"`
}

// MoveSectionChannels sends both sides of a custom section move in one request.
// Omit the default home. Starred requires SetConversationStar separately.
func (c *Client) MoveSectionChannels(ctx context.Context, insert, remove []SectionMembership) error {
	params := url.Values{}
	for op, changes := range map[string][]SectionMembership{"insert": insert, "remove": remove} {
		if len(changes) == 0 {
			continue
		}
		seen := map[string]bool{}
		for _, change := range changes {
			if change.SectionID == "" || len(change.ChannelIDs) == 0 {
				return errors.New("section and conversation IDs required")
			}
			for _, id := range change.ChannelIDs {
				if id == "" || seen[id] {
					return errors.New("missing or duplicate conversation ID")
				}
				seen[id] = true
			}
		}
		data, err := json.Marshal(changes)
		if err != nil {
			return err
		}
		params.Set(op, string(data))
	}
	if len(params) == 0 {
		return errors.New("no section moves supplied")
	}
	return c.writeSection(ctx, "users.channelSections.channels.bulkUpdate", params, nil)
}

func (c *Client) SetConversationStar(ctx context.Context, channelID string, starred bool) error {
	if channelID == "" {
		return errors.New("conversation ID required")
	}
	method := "stars.remove"
	if starred {
		method = "stars.add"
	}
	return c.writeSection(ctx, method, url.Values{"channel": {channelID}}, nil)
}
