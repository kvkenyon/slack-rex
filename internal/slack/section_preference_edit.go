package slack

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"reflect"
	"time"
)

// SetSectionPreferences edits a custom section. Empty fields are left alone.
// Slack replaces the whole map and offers no conditional write.
func (c *Client) SetSectionPreferences(ctx context.Context, s Section, sort, filter string) error {
	if s.ID == "" || s.Type != "standard" {
		return errors.New("only custom sections can be configured")
	}
	if sort == "" && filter == "" {
		return errors.New("section sort or filter required")
	}
	switch sort {
	case "alphabetical":
		sort = "default"
	case "", "recent", "priority":
	default:
		return errors.New("section sort must be alphabetical, recent or priority")
	}
	switch filter {
	case "unread":
		filter = "hid"
	case "", "all", "active", "mentions":
	default:
		return errors.New("section filter must be all, active, unread or mentions")
	}
	prefs, err := c.readSectionPreferences(ctx)
	if err != nil {
		return err
	}
	if filter != "" && prefs.SidebarBehavior != "hide_read_channels_unless_starred" {
		return errors.New("enable per-section filters in Slack first")
	}
	entry := map[string]json.RawMessage{}
	if raw, ok := prefs.Sections[s.ID]; ok {
		if err := json.Unmarshal(raw, &entry); err != nil || entry == nil {
			return ErrSectionsUnexpected
		}
	}
	if sort != "" {
		entry["sort"], _ = json.Marshal(sort)
	}
	if filter != "" {
		entry["sidebar"], _ = json.Marshal(filter)
	}
	prefs.Sections[s.ID], err = json.Marshal(entry)
	if err != nil {
		return err
	}
	data, err := json.Marshal(prefs.Sections)
	if err != nil {
		return err
	}
	err = c.writeSection(ctx, "users.prefs.set", url.Values{"name": {"channel_sections"}, "value": {string(data)}}, nil)

	if err != nil && !errors.Is(err, ErrSectionWriteUncertain) {
		return err
	}
	// Effective defaults can match even when Slack ignored the explicit override.
	verify, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	after, err := c.readSectionPreferences(verify)
	if err != nil || (filter != "" && after.SidebarBehavior != prefs.SidebarBehavior) || !sameSectionPreferences(data, after.Sections) {
		return ErrSectionWriteUncertain
	}
	return nil
}

// Slack replaces the entire map. Compare every field, ignoring object key
// order and preserving the precision of unknown numeric values.
func sameSectionPreferences(sent []byte, after map[string]json.RawMessage) bool {
	received, err := json.Marshal(after)
	if err != nil {
		return false
	}
	decode := func(data []byte) (any, error) {
		d := json.NewDecoder(bytes.NewReader(data))
		d.UseNumber()
		var value any
		err := d.Decode(&value)
		return value, err
	}
	want, err := decode(sent)
	if err != nil {
		return false
	}
	got, err := decode(received)
	return err == nil && reflect.DeepEqual(want, got)
}
