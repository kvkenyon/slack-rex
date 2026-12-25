package store

// Section describes one workspace sidebar home. Slack's standard type is a custom section.
type Section struct {
	ID         string   `json:"id"`
	Type       string   `json:"type"`
	Name       string   `json:"name"`
	Emoji      string   `json:"emoji,omitempty"`
	Sort       string   `json:"sort,omitempty"`
	Filter     string   `json:"filter,omitempty"`
	ShowMuted  bool     `json:"show_muted,omitempty"`
	ChannelIDs []string `json:"channel_ids"`
}
