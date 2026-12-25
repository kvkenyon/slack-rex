package store

import (
	"database/sql"
	"encoding/json"
	"errors"
)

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

// ReplaceSections atomically saves an ordered layout, including empty homes.
func (s *Store) ReplaceSections(teamID, userID string, sections []Section) error {
	data, err := json.Marshal(sections)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO sidebar_sections (team_id,user_id,layout) VALUES (?,?,?)
		ON CONFLICT(team_id,user_id) DO UPDATE SET layout=excluded.layout`, teamID, userID, string(data))
	return err
}

// Sections returns nil if this account has no cached layout.
func (s *Store) Sections(teamID, userID string) ([]Section, error) {
	var data string
	err := s.db.QueryRow(`SELECT layout FROM sidebar_sections WHERE team_id=? AND user_id=?`, teamID, userID).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var sections []Section
	if err := json.Unmarshal([]byte(data), &sections); err != nil {
		return nil, err
	}
	return sections, nil
}
