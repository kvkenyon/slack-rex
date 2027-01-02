package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// Workspace represents a connected Slack workspace.
type Workspace struct {
	TeamID    string `json:"team_id"`
	Name      string `json:"name"`
	Domain    string `json:"domain,omitempty"`
	UserID    string `json:"user_id"`
	UserName  string `json:"user_name,omitempty"`
	UpdatedAt int64  `json:"updated_at"`
}

// Channel represents a Slack channel, private group, DM, or multi-party DM.
type Channel struct {
	TeamID       string `json:"team_id"`
	ID           string `json:"id"`
	Name         string `json:"name"`
	Kind         string `json:"kind"` // channel | private | dm | mpim
	IsPrivate    bool   `json:"is_private"`
	IsMember     bool   `json:"is_member"`
	IsMuted      bool   `json:"is_muted"`
	IsStarred    bool   `json:"is_starred"`
	DMUserID     string `json:"dm_user_id,omitempty"`
	Topic        string `json:"topic,omitempty"`
	Purpose      string `json:"purpose,omitempty"`
	LastRead     string `json:"last_read,omitempty"`
	LatestTS     string `json:"latest_ts,omitempty"`
	UnreadCount  int    `json:"unread_count"`
	MentionCount int    `json:"mention_count"`
	UpdatedAt    int64  `json:"updated_at"`
	// Enriched fields populated on read (not stored directly).
	DisplayName string `json:"display_name,omitempty"`
	TeamName    string `json:"team_name,omitempty"`
}

// User represents a Slack user.
type User struct {
	TeamID      string `json:"team_id"`
	ID          string `json:"id"`
	Name        string `json:"name"`
	RealName    string `json:"real_name,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
	Title       string `json:"title,omitempty"`
	StatusText  string `json:"status_text,omitempty"`
	StatusEmoji string `json:"status_emoji,omitempty"`
	AvatarURL   string `json:"avatar_url,omitempty"`
	IsBot       bool   `json:"is_bot"`
	Deleted     bool   `json:"deleted"`
	UpdatedAt   int64  `json:"updated_at"`
}

// BestName returns the most human-friendly name for a user.
func (u User) BestName() string {
	if u.DisplayName != "" {
		return u.DisplayName
	}
	if u.RealName != "" {
		return u.RealName
	}
	if u.Name != "" {
		return u.Name
	}
	return u.ID
}

// Reaction represents an emoji reaction on a message.
type Reaction struct {
	Name  string   `json:"name"`
	Count int      `json:"count"`
	Users []string `json:"users,omitempty"`
}

// FileAttachment represents a file/image attached to a Slack message.
type FileAttachment struct {
	ID                 string `json:"id"`
	Name               string `json:"name"`
	Title              string `json:"title,omitempty"`
	Mimetype           string `json:"mimetype,omitempty"`
	Filetype           string `json:"filetype,omitempty"`
	Size               int64  `json:"size,omitempty"`
	OriginalW          int    `json:"original_w,omitempty"`
	OriginalH          int    `json:"original_h,omitempty"`
	URLPrivate         string `json:"url_private,omitempty"`
	URLPrivateDownload string `json:"url_private_download,omitempty"`
	Thumb360           string `json:"thumb_360,omitempty"`
	Thumb480           string `json:"thumb_480,omitempty"`
	Thumb720           string `json:"thumb_720,omitempty"`
	Permalink          string `json:"permalink,omitempty"`
}

// AttachmentField is a key/value field inside a Slack message attachment.
type AttachmentField struct {
	Title string `json:"title,omitempty"`
	Value string `json:"value,omitempty"`
	Short bool   `json:"short,omitempty"`
}

// Attachment represents a Slack message attachment card (GitHub, Linear, Sentry, forwards, unfurls).
type Attachment struct {
	Color      string            `json:"color,omitempty"`
	AuthorName string            `json:"author_name,omitempty"`
	AuthorLink string            `json:"author_link,omitempty"`
	Pretext    string            `json:"pretext,omitempty"`
	Title      string            `json:"title,omitempty"`
	TitleLink  string            `json:"title_link,omitempty"`
	Text       string            `json:"text,omitempty"`
	Fallback   string            `json:"fallback,omitempty"`
	Footer     string            `json:"footer,omitempty"`
	ImageURL   string            `json:"image_url,omitempty"`
	ThumbURL   string            `json:"thumb_url,omitempty"`
	Fields     []AttachmentField `json:"fields,omitempty"`
	Blocks     []json.RawMessage `json:"blocks,omitempty"`
}

// Message represents a single Slack message stored locally.
type Message struct {
	TeamID      string            `json:"team_id"`
	ChannelID   string            `json:"channel_id"`
	TS          string            `json:"ts"`
	ThreadTS    string            `json:"thread_ts,omitempty"`
	UserID      string            `json:"user_id,omitempty"`
	BotID       string            `json:"bot_id,omitempty"`
	Username    string            `json:"username,omitempty"`
	Text        string            `json:"text"`
	Subtype     string            `json:"subtype,omitempty"`
	EditedTS    string            `json:"edited_ts,omitempty"`
	ReplyCount  int               `json:"reply_count,omitempty"`
	LatestReply string            `json:"latest_reply,omitempty"`
	Reactions   []Reaction        `json:"reactions,omitempty"`
	Files       []FileAttachment  `json:"files,omitempty"`
	Attachments []Attachment      `json:"attachments,omitempty"`
	Blocks      []json.RawMessage `json:"blocks,omitempty"`
	CreatedAt   int64             `json:"created_at"`
	// Enriched on read:
	AuthorName  string  `json:"author_name,omitempty"`
	AvatarURL   string  `json:"avatar_url,omitempty"`
	ChannelName string  `json:"channel_name,omitempty"`
	SearchScore float64 `json:"search_score,omitempty"`
	MatchSource string  `json:"match_source,omitempty"` // "lexical" | "semantic" | "hybrid" | "remote"
}

// Draft represents a staged (unsent) reply created by the user or an agent.
type Draft struct {
	ID        int64  `json:"id"`
	TeamID    string `json:"team_id"`
	ChannelID string `json:"channel_id"`
	ThreadTS  string `json:"thread_ts,omitempty"`
	Text      string `json:"text"`
	Source    string `json:"source,omitempty"` // "user" | "agent"
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}

// CustomEmoji represents a workspace-defined Slack emoji or alias from emoji.list.
type CustomEmoji struct {
	TeamID   string `json:"team_id"`
	Name     string `json:"name"`
	URL      string `json:"url,omitempty"`
	AliasFor string `json:"alias_for,omitempty"`
}

// UnreadThread tracks a subscribed Slack thread with unread replies or mentions.
type UnreadThread struct {
	TeamID       string `json:"team_id"`
	TeamName     string `json:"team_name,omitempty"`
	ChannelID    string `json:"channel_id"`
	ChannelName  string `json:"channel_name,omitempty"`
	ChannelKind  string `json:"channel_kind,omitempty"`
	ThreadTS     string `json:"thread_ts"`
	LastRead     string `json:"last_read,omitempty"`
	LatestReply  string `json:"latest_reply,omitempty"`
	UnreadCount  int    `json:"unread_count"`
	MentionCount int    `json:"mention_count"`
	RootUserID   string `json:"root_user_id,omitempty"`
	RootText     string `json:"root_text,omitempty"`
	LatestText   string `json:"latest_text,omitempty"`
	IsMuted      bool   `json:"is_muted,omitempty"`
	UpdatedAt    int64  `json:"updated_at"`
}

// InboxItem is a prioritized unread/attention entry returned for Rex pickers and OSC 7501.
type InboxItem struct {
	TeamID       string `json:"team_id"`
	TeamName     string `json:"team_name"`
	ChannelID    string `json:"channel_id"`
	ChannelName  string `json:"channel_name"`
	Kind         string `json:"kind"`     // dm | mpim | channel | private
	Priority     string `json:"priority"` // mention | dm | draft | unread
	UnreadCount  int    `json:"unread_count"`
	MentionCount int    `json:"mention_count"`
	LatestTS     string `json:"latest_ts"`
	ThreadTS     string `json:"thread_ts,omitempty"`
	Author       string `json:"author,omitempty"`
	Preview      string `json:"preview,omitempty"`
	DraftText    string `json:"draft_text,omitempty"`
	IsMuted      bool   `json:"is_muted"`
}

// Store wraps the local SQLite database.
type Store struct {
	db *sql.DB
}

// Open opens (or creates) the SQLite database with WAL mode and runs migrations.
func Open(path string) (*Store, error) {
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)", path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// Close closes the underlying database connection.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) migrate() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS workspaces (
			team_id    TEXT PRIMARY KEY,
			name       TEXT NOT NULL,
			domain     TEXT NOT NULL DEFAULT '',
			user_id    TEXT NOT NULL DEFAULT '',
			user_name  TEXT NOT NULL DEFAULT '',
			updated_at INTEGER NOT NULL DEFAULT 0
		);`,
		`CREATE TABLE IF NOT EXISTS sidebar_sections (
			team_id TEXT NOT NULL,
			user_id TEXT NOT NULL,
			layout TEXT NOT NULL,
			PRIMARY KEY (team_id, user_id)
		);`,
		`CREATE TABLE IF NOT EXISTS channels (
			team_id       TEXT NOT NULL,
			id            TEXT NOT NULL,
			name          TEXT NOT NULL DEFAULT '',
			kind          TEXT NOT NULL DEFAULT 'channel',
			is_private    INTEGER NOT NULL DEFAULT 0,
			is_member     INTEGER NOT NULL DEFAULT 1,
			is_muted      INTEGER NOT NULL DEFAULT 0,
			is_starred    INTEGER NOT NULL DEFAULT 0,
			dm_user_id    TEXT NOT NULL DEFAULT '',
			topic         TEXT NOT NULL DEFAULT '',
			purpose       TEXT NOT NULL DEFAULT '',
			last_read     TEXT NOT NULL DEFAULT '',
			latest_ts     TEXT NOT NULL DEFAULT '',
			unread_count  INTEGER NOT NULL DEFAULT 0,
			mention_count INTEGER NOT NULL DEFAULT 0,
			updated_at    INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (team_id, id)
		);`,
		`CREATE TABLE IF NOT EXISTS users (
			team_id      TEXT NOT NULL,
			id           TEXT NOT NULL,
			name         TEXT NOT NULL DEFAULT '',
			real_name    TEXT NOT NULL DEFAULT '',
			display_name TEXT NOT NULL DEFAULT '',
			title        TEXT NOT NULL DEFAULT '',
			status_text  TEXT NOT NULL DEFAULT '',
			status_emoji TEXT NOT NULL DEFAULT '',
			avatar_url   TEXT NOT NULL DEFAULT '',
			is_bot       INTEGER NOT NULL DEFAULT 0,
			deleted      INTEGER NOT NULL DEFAULT 0,
			updated_at   INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (team_id, id)
		);`,
		`CREATE TABLE IF NOT EXISTS messages (
			team_id        TEXT NOT NULL,
			channel_id     TEXT NOT NULL,
			ts             TEXT NOT NULL,
			thread_ts      TEXT NOT NULL DEFAULT '',
			user_id        TEXT NOT NULL DEFAULT '',
			bot_id         TEXT NOT NULL DEFAULT '',
			username       TEXT NOT NULL DEFAULT '',
			text           TEXT NOT NULL DEFAULT '',
			subtype        TEXT NOT NULL DEFAULT '',
			edited_ts      TEXT NOT NULL DEFAULT '',
			reply_count    INTEGER NOT NULL DEFAULT 0,
			latest_reply   TEXT NOT NULL DEFAULT '',
			reactions_json TEXT NOT NULL DEFAULT '[]',
			files_json     TEXT NOT NULL DEFAULT '[]',
			created_at     INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (team_id, channel_id, ts)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_messages_channel_ts ON messages(team_id, channel_id, ts DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_messages_thread ON messages(team_id, channel_id, thread_ts, ts);`,
		`CREATE VIRTUAL TABLE IF NOT EXISTS messages_fts USING fts5(
			team_id UNINDEXED,
			channel_id UNINDEXED,
			ts UNINDEXED,
			text
		);`,
		`CREATE TABLE IF NOT EXISTS drafts (
			id         INTEGER PRIMARY KEY AUTOINCREMENT,
			team_id    TEXT NOT NULL,
			channel_id TEXT NOT NULL,
			thread_ts  TEXT NOT NULL DEFAULT '',
			text       TEXT NOT NULL,
			source     TEXT NOT NULL DEFAULT 'user',
			created_at INTEGER NOT NULL DEFAULT 0,
			updated_at INTEGER NOT NULL DEFAULT 0,
			UNIQUE(team_id, channel_id, thread_ts)
		);`,
		`CREATE TABLE IF NOT EXISTS unread_threads (
			team_id       TEXT NOT NULL,
			channel_id    TEXT NOT NULL,
			thread_ts     TEXT NOT NULL,
			last_read     TEXT NOT NULL DEFAULT '',
			latest_reply  TEXT NOT NULL DEFAULT '',
			unread_count  INTEGER NOT NULL DEFAULT 0,
			mention_count INTEGER NOT NULL DEFAULT 0,
			root_user_id  TEXT NOT NULL DEFAULT '',
			root_text     TEXT NOT NULL DEFAULT '',
			latest_text   TEXT NOT NULL DEFAULT '',
			updated_at    INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (team_id, channel_id, thread_ts)
		);`,
		`CREATE TABLE IF NOT EXISTS message_embeddings (
			team_id    TEXT NOT NULL,
			channel_id TEXT NOT NULL,
			ts         TEXT NOT NULL,
			model      TEXT NOT NULL,
			dims       INTEGER NOT NULL,
			vector     BLOB NOT NULL,
			updated_at INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (team_id, channel_id, ts)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_embeddings_team_model ON message_embeddings(team_id, model);`,
		`CREATE TABLE IF NOT EXISTS emojis (
			team_id   TEXT NOT NULL,
			name      TEXT NOT NULL,
			url       TEXT NOT NULL DEFAULT '',
			alias_for TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (team_id, name)
		);`,
	}
	for _, stmt := range stmts {
		if _, err := s.db.Exec(stmt); err != nil {
			return fmt.Errorf("migrate sqlite: %w", err)
		}
	}
	// Idempotent column migrations for existing cache.db files.
	for _, alter := range []string{
		`ALTER TABLE messages ADD COLUMN attachments_json TEXT NOT NULL DEFAULT '[]';`,
		`ALTER TABLE messages ADD COLUMN blocks_json TEXT NOT NULL DEFAULT '[]';`,
		`ALTER TABLE messages ADD COLUMN avatar_url TEXT NOT NULL DEFAULT '';`,
	} {
		_, _ = s.db.Exec(alter)
	}
	return nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// UpsertWorkspace inserts or updates a workspace record.
func (s *Store) UpsertWorkspace(w Workspace) error {
	if w.UpdatedAt == 0 {
		w.UpdatedAt = time.Now().Unix()
	}
	_, err := s.db.Exec(`
		INSERT INTO workspaces(team_id, name, domain, user_id, user_name, updated_at)
		VALUES(?, ?, ?, ?, ?, ?)
		ON CONFLICT(team_id) DO UPDATE SET
			name=excluded.name,
			domain=excluded.domain,
			user_id=excluded.user_id,
			user_name=excluded.user_name,
			updated_at=excluded.updated_at
	`, w.TeamID, w.Name, w.Domain, w.UserID, w.UserName, w.UpdatedAt)
	return err
}

// ListWorkspaces returns all cached workspaces.
func (s *Store) ListWorkspaces() ([]Workspace, error) {
	rows, err := s.db.Query(`SELECT team_id, name, domain, user_id, user_name, updated_at FROM workspaces ORDER BY name, team_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Workspace
	for rows.Next() {
		var w Workspace
		if err := rows.Scan(&w.TeamID, &w.Name, &w.Domain, &w.UserID, &w.UserName, &w.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// UpsertUsers inserts or updates a batch of users in a transaction.
func (s *Store) UpsertUsers(users []User) error {
	if len(users) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`
		INSERT INTO users(team_id, id, name, real_name, display_name, title, status_text, status_emoji, avatar_url, is_bot, deleted, updated_at)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(team_id, id) DO UPDATE SET
			name=excluded.name,
			real_name=excluded.real_name,
			display_name=excluded.display_name,
			title=excluded.title,
			status_text=excluded.status_text,
			status_emoji=excluded.status_emoji,
			avatar_url=excluded.avatar_url,
			is_bot=excluded.is_bot,
			deleted=excluded.deleted,
			updated_at=excluded.updated_at
	`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	now := time.Now().Unix()
	for _, u := range users {
		ts := u.UpdatedAt
		if ts == 0 {
			ts = now
		}
		if _, err := stmt.Exec(u.TeamID, u.ID, u.Name, u.RealName, u.DisplayName, u.Title, u.StatusText, u.StatusEmoji, u.AvatarURL, boolToInt(u.IsBot), boolToInt(u.Deleted), ts); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// GetUser fetches one user by team and ID.
func (s *Store) GetUser(teamID, userID string) (User, error) {
	var u User
	var isBot, deleted int
	err := s.db.QueryRow(`
		SELECT team_id, id, name, real_name, display_name, title, status_text, status_emoji, avatar_url, is_bot, deleted, updated_at
		FROM users WHERE team_id = ? AND id = ?
	`, teamID, userID).Scan(&u.TeamID, &u.ID, &u.Name, &u.RealName, &u.DisplayName, &u.Title, &u.StatusText, &u.StatusEmoji, &u.AvatarURL, &isBot, &deleted, &u.UpdatedAt)
	if err != nil {
		return User{}, err
	}
	u.IsBot = isBot != 0
	u.Deleted = deleted != 0
	return u, nil
}

// ListUsers returns all cached users for a workspace (or all workspaces if teamID == "").
func (s *Store) ListUsers(teamID string) ([]User, error) {
	query := `SELECT team_id, id, name, real_name, display_name, title, status_text, status_emoji, avatar_url, is_bot, deleted, updated_at FROM users`
	var args []any
	if teamID != "" {
		query += ` WHERE team_id = ?`
		args = append(args, teamID)
	}
	query += ` ORDER BY display_name, real_name, name`
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		var u User
		var isBot, deleted int
		if err := rows.Scan(&u.TeamID, &u.ID, &u.Name, &u.RealName, &u.DisplayName, &u.Title, &u.StatusText, &u.StatusEmoji, &u.AvatarURL, &isBot, &deleted, &u.UpdatedAt); err != nil {
			return nil, err
		}
		u.IsBot = isBot != 0
		u.Deleted = deleted != 0
		out = append(out, u)
	}
	return out, rows.Err()
}

// MissingUserIDs returns the subset of ids not present in the users table for teamID.
func (s *Store) MissingUserIDs(teamID string, ids []string) ([]string, error) {
	if teamID == "" || len(ids) == 0 {
		return nil, nil
	}
	unique := make([]string, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		unique = append(unique, id)
	}
	if len(unique) == 0 {
		return nil, nil
	}
	placeholders := make([]string, len(unique))
	args := make([]any, 0, len(unique)+1)
	args = append(args, teamID)
	for i, id := range unique {
		placeholders[i] = "?"
		args = append(args, id)
	}
	q := fmt.Sprintf(`SELECT id FROM users WHERE team_id = ? AND id IN (%s)`, strings.Join(placeholders, ","))
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	present := make(map[string]bool, len(unique))
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		present[id] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var missing []string
	for _, id := range unique {
		if !present[id] {
			missing = append(missing, id)
		}
	}
	return missing, nil
}

// UpsertChannels inserts or updates a batch of channels in a transaction.
func (s *Store) UpsertChannels(channels []Channel) error {
	if len(channels) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`
		INSERT INTO channels(team_id, id, name, kind, is_private, is_member, is_muted, is_starred, dm_user_id, topic, purpose, last_read, latest_ts, unread_count, mention_count, updated_at)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(team_id, id) DO UPDATE SET
			name=CASE WHEN excluded.name != '' THEN excluded.name ELSE channels.name END,
			kind=excluded.kind,
			is_private=excluded.is_private,
			is_member=excluded.is_member,
			is_muted=excluded.is_muted,
			is_starred=excluded.is_starred,
			dm_user_id=CASE WHEN excluded.dm_user_id != '' THEN excluded.dm_user_id ELSE channels.dm_user_id END,
			topic=CASE WHEN excluded.topic != '' THEN excluded.topic ELSE channels.topic END,
			purpose=CASE WHEN excluded.purpose != '' THEN excluded.purpose ELSE channels.purpose END,
			last_read=CASE WHEN excluded.last_read != '' THEN excluded.last_read ELSE channels.last_read END,
			latest_ts=CASE WHEN excluded.latest_ts > channels.latest_ts THEN excluded.latest_ts ELSE channels.latest_ts END,
			unread_count=excluded.unread_count,
			mention_count=excluded.mention_count,
			updated_at=excluded.updated_at
	`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	now := time.Now().Unix()
	for _, c := range channels {
		ts := c.UpdatedAt
		if ts == 0 {
			ts = now
		}
		if _, err := stmt.Exec(c.TeamID, c.ID, c.Name, c.Kind, boolToInt(c.IsPrivate), boolToInt(c.IsMember), boolToInt(c.IsMuted), boolToInt(c.IsStarred), c.DMUserID, c.Topic, c.Purpose, c.LastRead, c.LatestTS, c.UnreadCount, c.MentionCount, ts); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// UpdateChannelCounts updates unread/mention counters and read cursor for a channel.
func (s *Store) UpdateChannelCounts(teamID, channelID, lastRead, latestTS string, unread, mentions int) error {
	_, err := s.db.Exec(`
		UPDATE channels
		SET last_read = CASE WHEN ? != '' THEN ? ELSE last_read END,
		    latest_ts = CASE WHEN ? > latest_ts THEN ? ELSE latest_ts END,
		    unread_count = ?,
		    mention_count = ?,
		    updated_at = ?
		WHERE team_id = ? AND id = ?
	`, lastRead, lastRead, latestTS, latestTS, unread, mentions, time.Now().Unix(), teamID, channelID)
	return err
}

// MarkChannelRead clears unread & mention counters and updates last_read.
func (s *Store) MarkChannelRead(teamID, channelID, ts string) error {
	_, err := s.db.Exec(`
		UPDATE channels
		SET last_read = CASE WHEN ? != '' THEN ? ELSE latest_ts END,
		    unread_count = 0,
		    mention_count = 0,
		    updated_at = ?
		WHERE team_id = ? AND id = ?
	`, ts, ts, time.Now().Unix(), teamID, channelID)
	return err
}

// SetChannelMuted updates a channel's muted flag in SQLite.
func (s *Store) SetChannelMuted(teamID, channelID string, muted bool) error {
	_, err := s.db.Exec(`
		UPDATE channels
		SET is_muted = ?, updated_at = ?
		WHERE team_id = ? AND id = ?
	`, boolToInt(muted), time.Now().Unix(), teamID, channelID)
	return err
}

// IncrementUnread increments unread (and optionally mention) counts when a live message arrives.
func (s *Store) IncrementUnread(teamID, channelID, ts string, isMention bool) error {
	mentionInc := 0
	if isMention {
		mentionInc = 1
	}
	_, err := s.db.Exec(`
		UPDATE channels
		SET latest_ts = CASE WHEN ? > latest_ts THEN ? ELSE latest_ts END,
		    unread_count = unread_count + 1,
		    mention_count = mention_count + ?,
		    updated_at = ?
		WHERE team_id = ? AND id = ?
	`, ts, ts, mentionInc, time.Now().Unix(), teamID, channelID)
	return err
}

// ListChannels returns channels enriched with DisplayName and TeamName.
func (s *Store) ListChannels(teamID string) ([]Channel, error) {
	query := `
		SELECT c.team_id, c.id, c.name, c.kind, c.is_private, c.is_member, c.is_muted, c.is_starred,
		       c.dm_user_id, c.topic, c.purpose, c.last_read, c.latest_ts, c.unread_count, c.mention_count, c.updated_at,
		       COALESCE(w.name, ''), COALESCE(u.display_name, ''), COALESCE(u.real_name, ''), COALESCE(u.name, ''),
		       COALESCE(w.user_name, '')
		FROM channels c
		LEFT JOIN workspaces w ON w.team_id = c.team_id
		LEFT JOIN users u ON u.team_id = c.team_id AND u.id = c.dm_user_id
	`
	var args []any
	if teamID != "" {
		query += ` WHERE c.team_id = ?`
		args = append(args, teamID)
	}
	query += ` ORDER BY c.is_starred DESC, c.mention_count DESC, c.unread_count DESC, c.latest_ts DESC, c.name ASC`
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Channel
	groupDMs := make(map[string][]int)
	self := make(map[string]string)
	for rows.Next() {
		var c Channel
		var isPriv, isMem, isMuted, isStar int
		var uDisp, uReal, uName, selfName string
		if err := rows.Scan(
			&c.TeamID, &c.ID, &c.Name, &c.Kind, &isPriv, &isMem, &isMuted, &isStar,
			&c.DMUserID, &c.Topic, &c.Purpose, &c.LastRead, &c.LatestTS, &c.UnreadCount, &c.MentionCount, &c.UpdatedAt,
			&c.TeamName, &uDisp, &uReal, &uName, &selfName,
		); err != nil {
			return nil, err
		}
		c.IsPrivate = isPriv != 0
		c.IsMember = isMem != 0
		c.IsMuted = isMuted != 0
		c.IsStarred = isStar != 0
		if c.Kind == "mpim" {
			groupDMs[c.TeamID] = append(groupDMs[c.TeamID], len(out))
			self[c.TeamID] = strings.ToLower(selfName)
		} else {
			c.DisplayName = formatChannelDisplay(c, uDisp, uReal, uName, "", nil)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Exhaust the cursor before querying the single SQLite connection again.
	// Only group DM slugs need a directory; ordinary DMs use the join above.
	for team, indices := range groupDMs {
		byHandle := make(map[string]User)
		users, _ := s.ListUsers(team)
		for _, u := range users {
			if u.Name != "" {
				byHandle[strings.ToLower(u.Name)] = u
			}
			if u.DisplayName != "" {
				key := strings.ToLower(u.DisplayName)
				if _, exists := byHandle[key]; !exists {
					byHandle[key] = u
				}
			}
		}
		for _, i := range indices {
			c := &out[i]
			c.DisplayName = formatChannelDisplay(*c, "", "", "", self[team], byHandle)
		}
	}
	return out, nil
}

func formatChannelDisplay(c Channel, uDisp, uReal, uName, selfHandle string, byHandle map[string]User) string {
	switch c.Kind {
	case "dm":
		for _, cand := range []string{uDisp, uReal, uName} {
			if cand != "" {
				return "@" + strings.TrimPrefix(cand, "@")
			}
		}
		switch strings.ToUpper(c.DMUserID) {
		case "USLACKBOT":
			return "@Slackbot"
		case "USLACK":
			return "@Slack"
		}
		for _, cand := range []string{c.Name, c.DMUserID, c.ID} {
			if cand != "" {
				return "@" + strings.TrimPrefix(cand, "@")
			}
		}
	case "mpim":
		if readable := formatMPIMDisplay(c.Name, c.Purpose, selfHandle, byHandle); readable != "" {
			return readable
		}
		if c.Name != "" {
			return c.Name
		}
		return c.ID
	default:
		if c.Name != "" {
			return "#" + strings.TrimPrefix(c.Name, "#")
		}
	}
	return c.ID
}

// formatMPIMDisplay turns raw Slack group-DM slugs like "mpdm-alice--bob--carol-1"
// into concise, human-readable participant lists like "Alice, Carol" (omitting self).
func formatMPIMDisplay(name, purpose, selfHandle string, byHandle map[string]User) string {
	var handles []string
	if strings.HasPrefix(name, "mpdm-") {
		body := strings.TrimPrefix(name, "mpdm-")
		// Strip trailing numeric discriminator (e.g. "-1", "-2").
		if idx := strings.LastIndexByte(body, '-'); idx > 0 {
			allDigits := true
			for _, r := range body[idx+1:] {
				if r < '0' || r > '9' {
					allDigits = false
					break
				}
			}
			if allDigits && idx+1 < len(body) {
				body = body[:idx]
			}
		}
		for _, part := range strings.Split(body, "--") {
			part = strings.TrimSpace(part)
			if part != "" {
				handles = append(handles, part)
			}
		}
	}
	// Fallback: Slack often populates Purpose with "Group messaging with: @alice @bob @carol".
	if len(handles) == 0 && strings.Contains(purpose, "@") {
		for _, field := range strings.Fields(purpose) {
			if strings.HasPrefix(field, "@") {
				h := strings.TrimRight(strings.TrimPrefix(field, "@"), ",.;:")
				if h != "" {
					handles = append(handles, h)
				}
			}
		}
	}
	if len(handles) == 0 {
		return ""
	}

	resolveShort := func(handle string) string {
		lh := strings.ToLower(handle)
		if u, ok := byHandle[lh]; ok {
			best := u.BestName()
			if best != "" {
				// Use first name for multi-word real names so group DMs stay readable in narrow sidebars.
				if fields := strings.Fields(best); len(fields) >= 2 && len(best) > 12 {
					return fields[0]
				}
				return best
			}
		}
		// Clean up handle like "jane.doe" -> "Jane" or "alice" -> "Alice".
		clean := strings.SplitN(handle, ".", 2)[0]
		if len(clean) > 0 {
			return strings.ToUpper(clean[:1]) + clean[1:]
		}
		return handle
	}

	var names []string
	var fallbackNames []string
	for _, h := range handles {
		resolved := resolveShort(h)
		fallbackNames = append(fallbackNames, resolved)
		if selfHandle != "" && strings.EqualFold(h, selfHandle) {
			continue
		}
		names = append(names, resolved)
	}
	if len(names) == 0 {
		names = fallbackNames
	}
	return strings.Join(names, ", ")
}

// ResolveChannelExact resolves the destination of an operation that sends or changes something.
// Unlike ResolveChannel it never guesses: only a full ID, name, or DM handle/name matches, a
// leading # or @ restricts the kind, and a query matching several conversations is an error.
func (s *Store) ResolveChannelExact(teamID, query string) (Channel, error) {
	chans, err := s.ListChannels(teamID)
	if err != nil {
		return Channel{}, err
	}
	q := strings.TrimSpace(query)
	bare := strings.ToLower(strings.TrimLeft(q, "#@"))
	if bare == "" {
		return Channel{}, errors.New("channel is required")
	}

	var matches []Channel
	for _, c := range chans {
		if c.ID == q {
			matches = append(matches, c)
		}
	}
	if len(matches) == 0 {
		users, err := s.ListUsers(teamID)
		if err != nil {
			return Channel{}, err
		}
		userByKey := make(map[string]User, len(users))
		for _, u := range users {
			userByKey[u.TeamID+"/"+u.ID] = u
		}
		for _, c := range chans {
			direct := c.Kind == "dm" || c.Kind == "mpim"
			if (q[0] == '#' && direct) || (q[0] == '@' && !direct) {
				continue
			}
			names := []string{c.Name, strings.TrimLeft(c.DisplayName, "#@")}
			if c.Kind == "dm" {
				u := userByKey[c.TeamID+"/"+c.DMUserID]
				names = append(names, u.Name, u.DisplayName, u.RealName)
			}
			for _, n := range names {
				if strings.ToLower(n) == bare {
					matches = append(matches, c)
					break
				}
			}
		}
	}

	describe := func(list []Channel) string {
		const maxShown = 8
		names := make([]string, 0, len(list))
		for i, c := range list {
			if i == maxShown {
				names = append(names, "…")
				break
			}
			names = append(names, fmt.Sprintf("%s (%s, team %s)", c.DisplayName, c.ID, c.TeamID))
		}
		return strings.Join(names, ", ")
	}
	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		var similar []Channel
		for _, c := range chans {
			if strings.Contains(strings.ToLower(c.DisplayName), bare) || strings.Contains(strings.ToLower(c.Name), bare) {
				similar = append(similar, c)
			}
		}
		if len(similar) > 0 {
			return Channel{}, fmt.Errorf("no channel exactly named %q; did you mean: %s", query, describe(similar))
		}
		return Channel{}, fmt.Errorf("channel %q not found", query)
	default:
		return Channel{}, fmt.Errorf("ambiguous channel %q; pass a channel ID and team: %s", query, describe(matches))
	}
}

// ResolveChannel resolves a channel by ID, #name, @username, or display name, falling back to a
// unique partial match. Use it for reads only; see ResolveChannelExact for writes.
func (s *Store) ResolveChannel(teamID, query string) (Channel, error) {
	chans, err := s.ListChannels(teamID)
	if err != nil {
		return Channel{}, err
	}
	q := strings.TrimSpace(query)
	qLower := strings.ToLower(q)
	qBare := strings.TrimLeft(qLower, "#@")

	// 1. Exact ID match
	for _, c := range chans {
		if c.ID == q {
			return c, nil
		}
	}
	// 2. Exact name or display_name match
	for _, c := range chans {
		if strings.ToLower(c.Name) == qBare || strings.ToLower(c.DisplayName) == qLower || strings.TrimLeft(strings.ToLower(c.DisplayName), "#@") == qBare {
			return c, nil
		}
	}
	// 3. Substring match on display name
	var matches []Channel
	for _, c := range chans {
		if strings.Contains(strings.ToLower(c.DisplayName), qBare) || strings.Contains(strings.ToLower(c.Name), qBare) {
			matches = append(matches, c)
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) > 1 {
		names := make([]string, 0, len(matches))
		for _, m := range matches {
			names = append(names, fmt.Sprintf("%s (%s)", m.DisplayName, m.ID))
		}
		return Channel{}, fmt.Errorf("ambiguous channel %q; matches: %s", query, strings.Join(names, ", "))
	}
	return Channel{}, fmt.Errorf("channel %q not found", query)
}

// UpsertMessage inserts or updates a message and keeps messages_fts synchronized.
func (s *Store) UpsertMessage(m Message) error {
	if m.CreatedAt == 0 {
		m.CreatedAt = time.Now().Unix()
	}
	reactJSON, _ := json.Marshal(m.Reactions)
	if len(m.Reactions) == 0 {
		reactJSON = []byte("[]")
	}
	filesJSON, _ := json.Marshal(m.Files)
	if len(m.Files) == 0 {
		filesJSON = []byte("[]")
	}
	attJSON, _ := json.Marshal(m.Attachments)
	if len(m.Attachments) == 0 {
		attJSON = []byte("[]")
	}
	blocksJSON, _ := json.Marshal(m.Blocks)
	if len(m.Blocks) == 0 {
		blocksJSON = []byte("[]")
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	_, err = tx.Exec(`
		INSERT INTO messages(team_id, channel_id, ts, thread_ts, user_id, bot_id, username, text, subtype, edited_ts, reply_count, latest_reply, reactions_json, files_json, attachments_json, blocks_json, avatar_url, created_at)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(team_id, channel_id, ts) DO UPDATE SET
			thread_ts=CASE WHEN excluded.thread_ts != '' THEN excluded.thread_ts ELSE messages.thread_ts END,
			user_id=CASE WHEN excluded.user_id != '' THEN excluded.user_id ELSE messages.user_id END,
			username=CASE WHEN excluded.username != '' THEN excluded.username ELSE messages.username END,
			text=CASE WHEN excluded.text != '' OR excluded.edited_ts != '' THEN excluded.text ELSE messages.text END,
			subtype=CASE WHEN excluded.subtype != '' THEN excluded.subtype ELSE messages.subtype END,
			edited_ts=CASE WHEN excluded.edited_ts != '' THEN excluded.edited_ts ELSE messages.edited_ts END,
			reply_count=CASE WHEN excluded.reply_count > messages.reply_count THEN excluded.reply_count ELSE messages.reply_count END,
			latest_reply=CASE WHEN excluded.latest_reply > messages.latest_reply THEN excluded.latest_reply ELSE messages.latest_reply END,
			reactions_json=CASE WHEN excluded.reactions_json != '[]' THEN excluded.reactions_json ELSE messages.reactions_json END,
			files_json=CASE WHEN excluded.files_json != '[]' THEN excluded.files_json ELSE messages.files_json END,
			attachments_json=CASE WHEN excluded.attachments_json != '[]' THEN excluded.attachments_json ELSE messages.attachments_json END,
			blocks_json=CASE WHEN excluded.blocks_json != '[]' THEN excluded.blocks_json ELSE messages.blocks_json END,
			avatar_url=CASE WHEN excluded.avatar_url != '' THEN excluded.avatar_url ELSE messages.avatar_url END
	`, m.TeamID, m.ChannelID, m.TS, m.ThreadTS, m.UserID, m.BotID, m.Username, m.Text, m.Subtype, m.EditedTS, m.ReplyCount, m.LatestReply, string(reactJSON), string(filesJSON), string(attJSON), string(blocksJSON), m.AvatarURL, m.CreatedAt)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM messages_fts WHERE team_id = ? AND channel_id = ? AND ts = ?`, m.TeamID, m.ChannelID, m.TS); err != nil {
		return err
	}
	if strings.TrimSpace(m.Text) != "" {
		if _, err := tx.Exec(`INSERT INTO messages_fts(team_id, channel_id, ts, text) VALUES(?, ?, ?, ?)`, m.TeamID, m.ChannelID, m.TS, m.Text); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// BumpThreadReply increments a parent message's reply_count and latest_reply when a new
// live reply arrives via WebSocket or local send.
func (s *Store) BumpThreadReply(teamID, channelID, threadTS, replyTS string) error {
	if threadTS == "" || replyTS == "" || replyTS == threadTS {
		return nil
	}
	_, err := s.db.Exec(`
		UPDATE messages
		SET reply_count = CASE
			WHEN latest_reply < ? THEN reply_count + 1
			WHEN reply_count = 0 THEN 1
			ELSE reply_count
		END,
		latest_reply = CASE WHEN ? > latest_reply THEN ? ELSE latest_reply END
		WHERE team_id = ? AND channel_id = ? AND ts = ?
	`, replyTS, replyTS, replyTS, teamID, channelID, threadTS)
	return err
}

// DeleteMessage deletes a message from cache and FTS index.
func (s *Store) DeleteMessage(teamID, channelID, ts string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM messages WHERE team_id = ? AND channel_id = ? AND ts = ?`, teamID, channelID, ts); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM messages_fts WHERE team_id = ? AND channel_id = ? AND ts = ?`, teamID, channelID, ts); err != nil {
		return err
	}
	return tx.Commit()
}

// UpdateReaction adds or removes a user's emoji reaction on a cached message.
func (s *Store) UpdateReaction(teamID, channelID, ts, emoji, userID string, added bool) error {
	var raw string
	err := s.db.QueryRow(`SELECT reactions_json FROM messages WHERE team_id = ? AND channel_id = ? AND ts = ?`, teamID, channelID, ts).Scan(&raw)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	var reactions []Reaction
	_ = json.Unmarshal([]byte(raw), &reactions)

	idx := -1
	for i := range reactions {
		if reactions[i].Name == emoji {
			idx = i
			break
		}
	}
	if added {
		if idx == -1 {
			reactions = append(reactions, Reaction{Name: emoji, Count: 1, Users: []string{userID}})
		} else {
			found := false
			for _, u := range reactions[idx].Users {
				if u == userID {
					found = true
					break
				}
			}
			if !found {
				reactions[idx].Users = append(reactions[idx].Users, userID)
				reactions[idx].Count++
			}
		}
	} else if idx != -1 {
		filtered := reactions[idx].Users[:0]
		for _, u := range reactions[idx].Users {
			if u != userID {
				filtered = append(filtered, u)
			}
		}
		reactions[idx].Users = filtered
		if reactions[idx].Count > 0 {
			reactions[idx].Count--
		}
		if reactions[idx].Count == 0 {
			reactions = append(reactions[:idx], reactions[idx+1:]...)
		}
	}

	out, _ := json.Marshal(reactions)
	_, err = s.db.Exec(`UPDATE messages SET reactions_json = ? WHERE team_id = ? AND channel_id = ? AND ts = ?`, string(out), teamID, channelID, ts)
	return err
}

// ListMessages returns top-level messages (including broadcast replies) in chronological order.
func (s *Store) ListMessages(teamID, channelID string, limit int) ([]Message, error) {
	return s.listMessages(teamID, channelID, "", nil, limit)
}

// ListMessagesBefore returns the newest top-level messages older than before, in
// chronological order. A non-empty from leaves out messages older than it.
func (s *Store) ListMessagesBefore(teamID, channelID, before, from string, limit int) ([]Message, error) {
	return s.listMessages(teamID, channelID, "AND m.ts < ? AND m.ts >= ?", []any{before, from}, limit)
}

// listMessages runs the timeline query with an extra SQL condition and its arguments.
func (s *Store) listMessages(teamID, channelID, cond string, condArgs []any, limit int) ([]Message, error) {
	if limit <= 0 {
		limit = 50
	}
	args := append([]any{teamID, channelID}, condArgs...)
	rows, err := s.db.Query(`
		SELECT m.team_id, m.channel_id, m.ts, m.thread_ts, m.user_id, m.bot_id, m.username, m.text, m.subtype,
		       m.edited_ts, m.reply_count, m.latest_reply, m.reactions_json, m.files_json, m.attachments_json, m.blocks_json, m.created_at,
		       COALESCE(u.display_name, ''), COALESCE(u.real_name, ''), COALESCE(u.name, ''),
		       COALESCE(NULLIF(m.avatar_url, ''), u.avatar_url, '')
		FROM messages m
		LEFT JOIN users u ON u.team_id = m.team_id AND u.id = m.user_id
		WHERE m.team_id = ? AND m.channel_id = ? `+cond+`
		  AND (m.thread_ts = '' OR m.thread_ts = m.ts OR m.subtype = 'thread_broadcast')
		ORDER BY m.ts DESC
		LIMIT ?
	`, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	msgs, err := scanMessages(rows)
	if err != nil {
		return nil, err
	}
	// Reverse to chronological order (oldest -> newest).
	for i, j := 0, len(msgs)-1; i < j; i, j = i+1, j-1 {
		msgs[i], msgs[j] = msgs[j], msgs[i]
	}
	return msgs, nil
}

// HasMessage reports whether a message with the given ts is cached.
func (s *Store) HasMessage(teamID, channelID, ts string) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM messages WHERE team_id = ? AND channel_id = ? AND ts = ?`, teamID, channelID, ts).Scan(&n)
	return n > 0, err
}

// ListMessagesThrough returns the newest top-level messages reaching back to
// aroundTS plus `before` older messages of context, so the timeline stays
// contiguous from the target up to the latest message. The size is clamped to
// [minLimit, maxLimit].
func (s *Store) ListMessagesThrough(teamID, channelID, aroundTS string, before, minLimit, maxLimit int) ([]Message, error) {
	var newer int
	err := s.db.QueryRow(`
		SELECT COUNT(*) FROM messages
		WHERE team_id = ? AND channel_id = ?
		  AND (thread_ts = '' OR thread_ts = ts OR subtype = 'thread_broadcast')
		  AND ts >= ?
	`, teamID, channelID, aroundTS).Scan(&newer)
	if err != nil {
		return nil, err
	}
	limit := newer + before
	if limit < minLimit {
		limit = minLimit
	}
	if maxLimit > 0 && limit > maxLimit {
		limit = maxLimit
	}
	return s.ListMessages(teamID, channelID, limit)
}

// ListThreadReplies returns the parent message and all replies in chronological order.
func (s *Store) ListThreadReplies(teamID, channelID, threadTS string, limit int) ([]Message, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := s.db.Query(`
		SELECT m.team_id, m.channel_id, m.ts, m.thread_ts, m.user_id, m.bot_id, m.username, m.text, m.subtype,
		       m.edited_ts, m.reply_count, m.latest_reply, m.reactions_json, m.files_json, m.attachments_json, m.blocks_json, m.created_at,
		       COALESCE(u.display_name, ''), COALESCE(u.real_name, ''), COALESCE(u.name, ''),
		       COALESCE(NULLIF(m.avatar_url, ''), u.avatar_url, '')
		FROM messages m
		LEFT JOIN users u ON u.team_id = m.team_id AND u.id = m.user_id
		WHERE m.team_id = ? AND m.channel_id = ? AND (m.ts = ? OR m.thread_ts = ?)
		ORDER BY m.ts ASC
		LIMIT ?
	`, teamID, channelID, threadTS, threadTS, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanMessages(rows)
}

// SearchLocal runs a fast local SQLite FTS5 query across cached messages.
func scanMessages(rows *sql.Rows) ([]Message, error) {
	var out []Message
	for rows.Next() {
		var m Message
		var reactRaw, filesRaw, attRaw, blocksRaw string
		var uDisp, uReal, uName string
		if err := rows.Scan(
			&m.TeamID, &m.ChannelID, &m.TS, &m.ThreadTS, &m.UserID, &m.BotID, &m.Username, &m.Text, &m.Subtype,
			&m.EditedTS, &m.ReplyCount, &m.LatestReply, &reactRaw, &filesRaw, &attRaw, &blocksRaw, &m.CreatedAt,
			&uDisp, &uReal, &uName, &m.AvatarURL,
		); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(reactRaw), &m.Reactions)
		_ = json.Unmarshal([]byte(filesRaw), &m.Files)
		_ = json.Unmarshal([]byte(attRaw), &m.Attachments)
		_ = json.Unmarshal([]byte(blocksRaw), &m.Blocks)
		for _, cand := range []string{uDisp, uReal, uName, m.Username, m.UserID, m.BotID} {
			if cand != "" {
				m.AuthorName = cand
				break
			}
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ErrUserDraft is returned when an agent tries to change a draft the user wrote.
var ErrUserDraft = errors.New("the user already has their own draft there; it was left unchanged")

// UpsertDraft saves or updates a staged reply draft for a channel/thread.
//
// Any source other than the user's own is recorded as "agent", which is what makes the TUI show
// its review banner. Agent drafts never replace one the user wrote: that returns ErrUserDraft.
func (s *Store) UpsertDraft(d Draft) (Draft, error) {
	now := time.Now().Unix()
	if d.Source == "" {
		d.Source = "user"
	}
	if d.Source != "user" {
		d.Source = "agent"
	}
	if d.CreatedAt == 0 {
		d.CreatedAt = now
	}
	d.UpdatedAt = now
	res, err := s.db.Exec(`
		INSERT INTO drafts(team_id, channel_id, thread_ts, text, source, created_at, updated_at)
		VALUES(?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(team_id, channel_id, thread_ts) DO UPDATE SET
			text=excluded.text,
			source=excluded.source,
			updated_at=excluded.updated_at
		WHERE excluded.source = 'user' OR drafts.source <> 'user'
	`, d.TeamID, d.ChannelID, d.ThreadTS, d.Text, d.Source, d.CreatedAt, d.UpdatedAt)
	if err != nil {
		return Draft{}, err
	}
	if n, err := res.RowsAffected(); err != nil {
		return Draft{}, err
	} else if n == 0 {
		return Draft{}, ErrUserDraft
	}
	return s.GetDraft(d.TeamID, d.ChannelID, d.ThreadTS)
}

// GetDraft fetches a single draft for a channel/thread.
func (s *Store) GetDraft(teamID, channelID, threadTS string) (Draft, error) {
	var d Draft
	err := s.db.QueryRow(`
		SELECT id, team_id, channel_id, thread_ts, text, source, created_at, updated_at
		FROM drafts WHERE team_id = ? AND channel_id = ? AND thread_ts = ?
	`, teamID, channelID, threadTS).Scan(&d.ID, &d.TeamID, &d.ChannelID, &d.ThreadTS, &d.Text, &d.Source, &d.CreatedAt, &d.UpdatedAt)
	return d, err
}

// ListDrafts returns all staged drafts sorted by newest first.
func (s *Store) ListDrafts(teamID string) ([]Draft, error) {
	q := `SELECT id, team_id, channel_id, thread_ts, text, source, created_at, updated_at FROM drafts`
	var args []any
	if teamID != "" {
		q += ` WHERE team_id = ?`
		args = append(args, teamID)
	}
	q += ` ORDER BY updated_at DESC`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Draft
	for rows.Next() {
		var d Draft
		if err := rows.Scan(&d.ID, &d.TeamID, &d.ChannelID, &d.ThreadTS, &d.Text, &d.Source, &d.CreatedAt, &d.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// DeleteDraft deletes a draft once sent or discarded.
func (s *Store) DeleteDraft(teamID, channelID, threadTS string) error {
	_, err := s.db.Exec(`DELETE FROM drafts WHERE team_id = ? AND channel_id = ? AND thread_ts = ?`, teamID, channelID, threadTS)
	return err
}

// DeleteAgentDraft removes a draft staged by an agent, leaving the user's own drafts alone.
func (s *Store) DeleteAgentDraft(teamID, channelID, threadTS string) error {
	_, err := s.db.Exec(`DELETE FROM drafts WHERE team_id = ? AND channel_id = ? AND thread_ts = ? AND source <> 'user'`, teamID, channelID, threadTS)
	if err != nil {
		return err
	}
	if _, err := s.GetDraft(teamID, channelID, threadTS); err == nil {
		return ErrUserDraft
	}
	return nil
}

// UpsertEmojis replaces/merges custom workspace emojis into SQLite.
func (s *Store) UpsertEmojis(emojis []CustomEmoji) error {
	if len(emojis) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`
		INSERT INTO emojis(team_id, name, url, alias_for)
		VALUES(?, ?, ?, ?)
		ON CONFLICT(team_id, name) DO UPDATE SET
			url=excluded.url,
			alias_for=excluded.alias_for
	`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, e := range emojis {
		if _, err := stmt.Exec(e.TeamID, e.Name, e.URL, e.AliasFor); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ListEmojis returns cached custom workspace emojis.
func (s *Store) ListEmojis(teamID string) ([]CustomEmoji, error) {
	q := `SELECT team_id, name, url, alias_for FROM emojis`
	var args []any
	if teamID != "" {
		q += ` WHERE team_id = ?`
		args = append(args, teamID)
	}
	q += ` ORDER BY name ASC`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CustomEmoji
	for rows.Next() {
		var e CustomEmoji
		if err := rows.Scan(&e.TeamID, &e.Name, &e.URL, &e.AliasFor); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ReplaceUnreadThreads atomically refreshes a workspace's unread threads from Slack's Threads view.
func (s *Store) ReplaceUnreadThreads(teamID string, threads []UnreadThread) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`DELETE FROM unread_threads WHERE team_id = ?`, teamID); err != nil {
		return err
	}
	stmt, err := tx.Prepare(`
		INSERT INTO unread_threads(team_id, channel_id, thread_ts, last_read, latest_reply, unread_count, mention_count, root_user_id, root_text, latest_text, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(team_id, channel_id, thread_ts) DO UPDATE SET
			last_read=CASE WHEN excluded.last_read != '' THEN excluded.last_read ELSE unread_threads.last_read END,
			latest_reply=CASE WHEN excluded.latest_reply > unread_threads.latest_reply THEN excluded.latest_reply ELSE unread_threads.latest_reply END,
			unread_count=excluded.unread_count,
			mention_count=excluded.mention_count,
			root_user_id=CASE WHEN excluded.root_user_id != '' THEN excluded.root_user_id ELSE unread_threads.root_user_id END,
			root_text=CASE WHEN excluded.root_text != '' THEN excluded.root_text ELSE unread_threads.root_text END,
			latest_text=CASE WHEN excluded.latest_text != '' THEN excluded.latest_text ELSE unread_threads.latest_text END,
			updated_at=excluded.updated_at
	`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	now := time.Now().Unix()
	for _, t := range threads {
		if t.ChannelID == "" || t.ThreadTS == "" {
			continue
		}
		if t.UnreadCount <= 0 && t.MentionCount <= 0 {
			continue
		}
		tid := t.TeamID
		if tid == "" {
			tid = teamID
		}
		if _, err := stmt.Exec(tid, t.ChannelID, t.ThreadTS, t.LastRead, t.LatestReply, t.UnreadCount, t.MentionCount, t.RootUserID, t.RootText, t.LatestText, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// IncrementUnreadThread records a live unread thread reply in unread_threads.
// Note: parent message reply_count / latest_reply are maintained separately by BumpThreadReply.
func (s *Store) IncrementUnreadThread(teamID, channelID, threadTS, replyTS, replyText string, isMention bool) error {
	if teamID == "" || channelID == "" || threadTS == "" {
		return nil
	}
	var rootUser, rootText string
	_ = s.db.QueryRow(`SELECT user_id, text FROM messages WHERE team_id = ? AND channel_id = ? AND ts = ?`, teamID, channelID, threadTS).Scan(&rootUser, &rootText)

	mentionInc := 0
	if isMention {
		mentionInc = 1
	}
	now := time.Now().Unix()
	_, err := s.db.Exec(`
		INSERT INTO unread_threads(team_id, channel_id, thread_ts, latest_reply, unread_count, mention_count, root_user_id, root_text, latest_text, updated_at)
		VALUES (?, ?, ?, ?, 1, ?, ?, ?, ?, ?)
		ON CONFLICT(team_id, channel_id, thread_ts) DO UPDATE SET
			latest_reply = CASE WHEN excluded.latest_reply > unread_threads.latest_reply THEN excluded.latest_reply ELSE unread_threads.latest_reply END,
			unread_count = unread_threads.unread_count + 1,
			mention_count = unread_threads.mention_count + excluded.mention_count,
			root_user_id = CASE WHEN unread_threads.root_user_id = '' THEN excluded.root_user_id ELSE unread_threads.root_user_id END,
			root_text = CASE WHEN unread_threads.root_text = '' THEN excluded.root_text ELSE unread_threads.root_text END,
			latest_text = CASE WHEN excluded.latest_text != '' THEN excluded.latest_text ELSE unread_threads.latest_text END,
			updated_at = excluded.updated_at
	`, teamID, channelID, threadTS, replyTS, mentionInc, rootUser, rootText, replyText, now)
	return err
}

// MarkThreadRead clears unread/mention counts for a thread.
func (s *Store) MarkThreadRead(teamID, channelID, threadTS, readTS string) error {
	_, err := s.db.Exec(`
		DELETE FROM unread_threads
		WHERE team_id = ? AND channel_id = ? AND thread_ts = ?
	`, teamID, channelID, threadTS)
	return err
}

// UserParticipatesInThread reports whether userID authored the thread root, replied in it,
// or already has an active unread_threads subscription row for it.
func (s *Store) UserParticipatesInThread(teamID, channelID, threadTS, userID string) bool {
	if teamID == "" || channelID == "" || threadTS == "" {
		return false
	}
	var exists int
	if err := s.db.QueryRow(`SELECT 1 FROM unread_threads WHERE team_id = ? AND channel_id = ? AND thread_ts = ? LIMIT 1`, teamID, channelID, threadTS).Scan(&exists); err == nil && exists == 1 {
		return true
	}
	if userID == "" {
		return false
	}
	if err := s.db.QueryRow(`
		SELECT 1 FROM messages
		WHERE team_id = ? AND channel_id = ? AND (ts = ? OR thread_ts = ?) AND user_id = ?
		LIMIT 1
	`, teamID, channelID, threadTS, threadTS, userID).Scan(&exists); err == nil && exists == 1 {
		return true
	}
	return false
}

// ListUnreadThreads returns unread subscribed threads hydrated with channel display names.
func (s *Store) ListUnreadThreads(teamID string, includeMuted bool) ([]UnreadThread, error) {
	chans, err := s.ListChannels(teamID)
	if err != nil {
		return nil, err
	}
	return s.listUnreadThreadsWithChannels(teamID, includeMuted, chans)
}

func (s *Store) listUnreadThreadsWithChannels(teamID string, includeMuted bool, chans []Channel) ([]UnreadThread, error) {
	chanByKey := make(map[string]Channel, len(chans))
	for _, c := range chans {
		chanByKey[c.TeamID+"/"+c.ID] = c
	}

	query := `
		SELECT ut.team_id, ut.channel_id, ut.thread_ts, ut.last_read, ut.latest_reply,
		       ut.unread_count, ut.mention_count, ut.root_user_id,
		       COALESCE(NULLIF(ut.root_text, ''), m.text, ''),
		       ut.latest_text, ut.updated_at
		FROM unread_threads ut
		LEFT JOIN messages m
		  ON m.team_id = ut.team_id AND m.channel_id = ut.channel_id AND m.ts = ut.thread_ts
		WHERE (ut.unread_count > 0 OR ut.mention_count > 0)
	`
	var args []any
	if teamID != "" {
		query += ` AND ut.team_id = ?`
		args = append(args, teamID)
	}
	query += ` ORDER BY ut.mention_count DESC, ut.latest_reply DESC, ut.thread_ts DESC`

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []UnreadThread
	for rows.Next() {
		var t UnreadThread
		if err := rows.Scan(
			&t.TeamID, &t.ChannelID, &t.ThreadTS, &t.LastRead, &t.LatestReply,
			&t.UnreadCount, &t.MentionCount, &t.RootUserID, &t.RootText, &t.LatestText, &t.UpdatedAt,
		); err != nil {
			return nil, err
		}
		if ch, ok := chanByKey[t.TeamID+"/"+t.ChannelID]; ok {
			t.TeamName = ch.TeamName
			t.ChannelName = ch.DisplayName
			t.ChannelKind = ch.Kind
			t.IsMuted = ch.IsMuted
		} else {
			t.ChannelName = "#" + t.ChannelID
		}
		if t.IsMuted && !includeMuted {
			continue
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// latestMessagesByChannel fetches the newest cached top-level message for each channel in one query.
func (s *Store) latestMessagesByChannel(teamID string) map[string]Message {
	query := `
		SELECT m.team_id, m.channel_id, m.ts, m.thread_ts, m.user_id, m.bot_id, m.username, m.text, m.subtype,
		       m.edited_ts, m.reply_count, m.latest_reply, m.reactions_json, m.files_json, m.attachments_json, m.blocks_json, m.created_at,
		       COALESCE(u.display_name, ''), COALESCE(u.real_name, ''), COALESCE(u.name, ''),
		       COALESCE(NULLIF(m.avatar_url, ''), u.avatar_url, '')
		FROM messages m
		INNER JOIN (
			SELECT team_id, channel_id, MAX(ts) AS max_ts
			FROM messages
			WHERE (thread_ts = '' OR thread_ts = ts OR subtype = 'thread_broadcast')
	`
	var args []any
	if teamID != "" {
		query += ` AND team_id = ?`
		args = append(args, teamID)
	}
	query += `
			GROUP BY team_id, channel_id
		) latest ON m.team_id = latest.team_id AND m.channel_id = latest.channel_id AND m.ts = latest.max_ts
		LEFT JOIN users u ON u.team_id = m.team_id AND u.id = m.user_id
	`
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	msgs, err := scanMessages(rows)
	if err != nil {
		return nil
	}
	out := make(map[string]Message, len(msgs))
	for _, m := range msgs {
		out[m.TeamID+"/"+m.ChannelID] = m
	}
	return out
}

// Inbox returns prioritized items needing attention: mentions > unread DMs > staged drafts > unread channels & threads.
func (s *Store) Inbox(teamID string, includeMuted bool) ([]InboxItem, error) {
	chans, err := s.ListChannels(teamID)
	if err != nil {
		return nil, err
	}
	drafts, err := s.ListDrafts(teamID)
	if err != nil {
		return nil, err
	}
	draftByChan := make(map[string]Draft, len(drafts))
	for _, d := range drafts {
		key := d.TeamID + "/" + d.ChannelID
		if _, exists := draftByChan[key]; !exists {
			draftByChan[key] = d
		}
	}

	// Pre-filter active inbox channels and fetch their latest messages in a single query.
	var activeChans []Channel
	for _, c := range chans {
		_, hasDraft := draftByChan[c.TeamID+"/"+c.ID]
		if c.UnreadCount == 0 && c.MentionCount == 0 && !hasDraft {
			continue
		}
		if c.IsMuted && !includeMuted && !hasDraft {
			continue
		}
		activeChans = append(activeChans, c)
	}

	var latestByChan map[string]Message
	if len(activeChans) > 0 {
		latestByChan = s.latestMessagesByChannel(teamID)
	}

	var items []InboxItem
	for _, c := range activeChans {
		d, hasDraft := draftByChan[c.TeamID+"/"+c.ID]

		priority := "unread"
		switch {
		case c.MentionCount > 0:
			priority = "mention"
		case c.Kind == "dm" || c.Kind == "mpim":
			priority = "dm"
		case hasDraft:
			priority = "draft"
		}

		var author, preview, threadTS string
		if last, ok := latestByChan[c.TeamID+"/"+c.ID]; ok {
			author = last.AuthorName
			preview = singleLinePreview(last.Text, 120)
			threadTS = last.ThreadTS
		}
		if hasDraft && d.ThreadTS != "" {
			threadTS = d.ThreadTS
		}

		items = append(items, InboxItem{
			TeamID:       c.TeamID,
			TeamName:     c.TeamName,
			ChannelID:    c.ID,
			ChannelName:  c.DisplayName,
			Kind:         c.Kind,
			Priority:     priority,
			UnreadCount:  c.UnreadCount,
			MentionCount: c.MentionCount,
			LatestTS:     c.LatestTS,
			ThreadTS:     threadTS,
			Author:       author,
			Preview:      preview,
			DraftText:    d.Text,
			IsMuted:      c.IsMuted,
		})
	}

	// Include unread subscribed threads in Inbox reusing already-loaded channels.
	if threads, terr := s.listUnreadThreadsWithChannels(teamID, includeMuted, chans); terr == nil {
		for _, th := range threads {
			priority := "unread"
			if th.MentionCount > 0 {
				priority = "mention"
			} else if th.ChannelKind == "dm" || th.ChannelKind == "mpim" {
				priority = "dm"
			}
			preview := singleLinePreview(th.LatestText, 120)
			if preview == "" {
				preview = singleLinePreview(th.RootText, 120)
			}
			latest := th.LatestReply
			if latest == "" {
				latest = th.ThreadTS
			}
			items = append(items, InboxItem{
				TeamID:       th.TeamID,
				TeamName:     th.TeamName,
				ChannelID:    th.ChannelID,
				ChannelName:  "🧵 " + th.ChannelName,
				Kind:         "thread",
				Priority:     priority,
				UnreadCount:  th.UnreadCount,
				MentionCount: th.MentionCount,
				LatestTS:     latest,
				ThreadTS:     th.ThreadTS,
				Preview:      preview,
				IsMuted:      th.IsMuted,
			})
		}
	}

	rank := map[string]int{"mention": 0, "dm": 1, "draft": 2, "unread": 3}
	sort.Slice(items, func(i, j int) bool {
		if rank[items[i].Priority] != rank[items[j].Priority] {
			return rank[items[i].Priority] < rank[items[j].Priority]
		}
		return items[i].LatestTS > items[j].LatestTS
	})
	return items, nil
}

func singleLinePreview(text string, maxLen int) string {
	s := strings.Join(strings.Fields(text), " ")
	runes := []rune(s)
	if len(runes) > maxLen {
		return string(runes[:maxLen-1]) + "…"
	}
	return s
}
