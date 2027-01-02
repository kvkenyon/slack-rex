package rpc

import (
	"encoding/json"

	"github.com/kvkenyon/slack-rex/internal/store"
)

// Request is a single newline-delimited JSON-RPC call over the local Unix socket.
type Request struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

// Response is returned for every unary RPC call.
type Response struct {
	OK     bool            `json:"ok"`
	Error  string          `json:"error,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
}

// Event is pushed over a `subscribe` stream whenever Slack or local state changes.
type Event struct {
	Type      string         `json:"type"` // message | message_changed | message_deleted | reaction | inbox_changed | typing | connected | auth_error | draft_changed | update_available | navigate | zen_changed
	TeamID    string         `json:"team_id,omitempty"`
	ChannelID string         `json:"channel_id,omitempty"`
	ThreadTS  string         `json:"thread_ts,omitempty"`
	TS        string         `json:"ts,omitempty"`
	UserID    string         `json:"user_id,omitempty"`
	Triage    bool           `json:"triage,omitempty"`
	Message   *store.Message `json:"message,omitempty"`
	Error     string         `json:"error,omitempty"`
}

// StatusResult describes daemon health and connected workspaces.
type StatusResult struct {
	PID           int               `json:"pid"`
	Version       string            `json:"version,omitempty"`
	LatestVersion string            `json:"latest_version,omitempty"`
	UpdateURL     string            `json:"update_url,omitempty"`
	Workspaces    []WorkspaceStatus `json:"workspaces"`
	Unread        int               `json:"unread_count"`
	Mentions      int               `json:"mention_count"`
	ZenActive     bool              `json:"zen_active,omitempty"`
	ZenUntil      int64             `json:"zen_until,omitempty"`
}

// WorkspaceStatus reports per-workspace connection health.
type WorkspaceStatus struct {
	TeamID    string `json:"team_id"`
	TeamName  string `json:"team_name"`
	UserID    string `json:"user_id"`
	Connected bool   `json:"connected"`
	AuthError string `json:"auth_error,omitempty"`
	Presence  string `json:"presence,omitempty"` // how Slack shows the user: "active" | "away" | "" if not reported yet
}

// InboxParams filters inbox queries.
type InboxParams struct {
	TeamID       string `json:"team_id,omitempty"`
	IncludeMuted bool   `json:"include_muted,omitempty"`
}

// ChannelsParams filters channel listings.
type ChannelsParams struct {
	TeamID string `json:"team_id,omitempty"`
}

// UsersParams filters user listings.
type UsersParams struct {
	TeamID string `json:"team_id,omitempty"`
}

// MessagesParams fetches messages for a channel (or resolves by channel name).
type MessagesParams struct {
	TeamID  string `json:"team_id,omitempty"`
	Channel string `json:"channel"`
	Limit   int    `json:"limit,omitempty"`
	Refresh bool   `json:"refresh,omitempty"`
	// Around, when set to a top-level message ts, extends the result back far
	// enough to include that message (fetching it from Slack if uncached).
	Around string `json:"around,omitempty"`
}

// MessagesResult returns the resolved channel and its messages.
type MessagesResult struct {
	Channel  store.Channel   `json:"channel"`
	Messages []store.Message `json:"messages"`
}

// MessagesBeforeParams asks for one page of top-level messages older than Before.
type MessagesBeforeParams struct {
	TeamID  string `json:"team_id,omitempty"`
	Channel string `json:"channel"`
	Before  string `json:"before"`
	Limit   int    `json:"limit,omitempty"`
	// Cached reads only the local cache, without asking Slack.
	Cached bool `json:"cached,omitempty"`
}

// MessagesBeforeResult is a page of older messages in chronological order.
type MessagesBeforeResult struct {
	Channel  store.Channel   `json:"channel"`
	Messages []store.Message `json:"messages"`
	HasMore  bool            `json:"has_more"`
}

// ThreadParams fetches replies in a thread.
type ThreadParams struct {
	TeamID   string `json:"team_id,omitempty"`
	Channel  string `json:"channel"`
	ThreadTS string `json:"thread_ts"`
	Refresh  bool   `json:"refresh,omitempty"`
}

// SendParams posts a message or thread reply.
type SendParams struct {
	TeamID    string `json:"team_id,omitempty"`
	Channel   string `json:"channel"`
	Text      string `json:"text"`
	ThreadTS  string `json:"thread_ts,omitempty"`
	Broadcast bool   `json:"broadcast,omitempty"`
}

// EditParams edits an existing message.
type EditParams struct {
	TeamID  string `json:"team_id,omitempty"`
	Channel string `json:"channel"`
	TS      string `json:"ts"`
	Text    string `json:"text"`
}

// PermalinkParams identifies a single message, including a reply by its own TS.
type PermalinkParams struct {
	ThreadTS string `json:"thread_ts,omitempty"` // Used by the offline demo to simulate Slack’s response.
	TeamID   string `json:"team_id"`
	Channel  string `json:"channel"`
	TS       string `json:"ts"`
}

// DeleteParams deletes a message.
type DeleteParams struct {
	TeamID  string `json:"team_id,omitempty"`
	Channel string `json:"channel"`
	TS      string `json:"ts"`
}

// ReactParams adds or removes an emoji reaction.
type ReactParams struct {
	TeamID  string `json:"team_id,omitempty"`
	Channel string `json:"channel"`
	TS      string `json:"ts"`
	Emoji   string `json:"emoji"`
	Remove  bool   `json:"remove,omitempty"`
}

// MarkReadParams updates a channel's read cursor.
type MarkReadParams struct {
	TeamID    string `json:"team_id,omitempty"`
	Channel   string `json:"channel"`
	TS        string `json:"ts,omitempty"`
	Immediate bool   `json:"immediate,omitempty"`
}

// MarkThreadReadParams marks a subscribed thread as read.
type MarkThreadReadParams struct {
	TeamID   string `json:"team_id,omitempty"`
	Channel  string `json:"channel"`
	ThreadTS string `json:"thread_ts"`
	TS       string `json:"ts,omitempty"`
}

// MuteParams mutes or unmutes a channel.
type MuteParams struct {
	TeamID  string `json:"team_id,omitempty"`
	Channel string `json:"channel"`
	Muted   bool   `json:"muted"`
}

// SearchParams runs hybrid, local FTS5, semantic vector, or Slack remote search.
type SearchParams struct {
	TeamID string `json:"team_id,omitempty"`
	Query  string `json:"query"`
	Mode   string `json:"mode,omitempty"` // "hybrid" | "local" | "semantic" | "remote"
	Limit  int    `json:"limit,omitempty"`
	Remote bool   `json:"remote,omitempty"`
}

// SearchResult wraps search hits with semantic indexing status metadata.
type SearchResult struct {
	Results          []store.Message `json:"results"`
	Mode             string          `json:"mode"`
	SemanticProvider string          `json:"semantic_provider,omitempty"`
	IndexedCount     int             `json:"indexed_count,omitempty"`
	TotalCount       int             `json:"total_count,omitempty"`
	SemanticNote     string          `json:"semantic_note,omitempty"`
}

// UploadParams uploads a local file to Slack.
type UploadParams struct {
	TeamID   string `json:"team_id,omitempty"`
	Channel  string `json:"channel"`
	ThreadTS string `json:"thread_ts,omitempty"`
	FilePath string `json:"file_path"`
	Comment  string `json:"comment,omitempty"`
}

// DownloadParams downloads a Slack private file URL into local cache.
type DownloadParams struct {
	TeamID   string `json:"team_id,omitempty"`
	URL      string `json:"url"`
	Filename string `json:"filename,omitempty"`
}

// DownloadResult returns the local path of a downloaded Slack file.
type DownloadResult struct {
	Path string `json:"path"`
}

// DraftSetParams creates or updates a staged draft.
type DraftSetParams struct {
	TeamID   string `json:"team_id,omitempty"`
	Channel  string `json:"channel"`
	ThreadTS string `json:"thread_ts,omitempty"`
	Text     string `json:"text"`
	Source   string `json:"source,omitempty"`
}

// DraftDeleteParams deletes a staged draft.
type DraftDeleteParams struct {
	TeamID   string `json:"team_id,omitempty"`
	Channel  string `json:"channel"`
	ThreadTS string `json:"thread_ts,omitempty"`
}

// AuthReloadResult lists the workspaces in use after the daemon re-read saved credentials.
type AuthReloadResult struct {
	TeamIDs []string `json:"team_ids"`
}

// NavigateParams asks running slack-rex TUI clients to jump to a channel, thread, message, or Priority Triage.
type NavigateParams struct {
	TeamID    string `json:"team_id,omitempty"`
	ChannelID string `json:"channel_id,omitempty"`
	ThreadTS  string `json:"thread_ts,omitempty"`
	MessageTS string `json:"message_ts,omitempty"`
	Triage    bool   `json:"triage,omitempty"`
}

// NavigateResult reports how many live event subscribers received the navigate event.
type NavigateResult struct {
	Delivered int `json:"delivered"`
}

// TriageParams filters priority triage queries.
type TriageParams struct {
	TeamID string `json:"team_id,omitempty"`
}

// ZenSetParams enables, extends, or disables Zen / Focus Mode on the daemon.
type ZenSetParams struct {
	DurationS  int   `json:"duration_s,omitempty"`
	Until      int64 `json:"until,omitempty"`
	Indefinite bool  `json:"indefinite,omitempty"`
	Off        bool  `json:"off,omitempty"`
}

// ZenResult returns the updated Zen Mode state plus missed item counts.
type ZenResult struct {
	Active bool  `json:"active"`
	Until  int64 `json:"until,omitempty"`
	Missed int   `json:"missed,omitempty"`
	Urgent int   `json:"urgent,omitempty"`
}

// SectionsParams selects a workspace, or all active workspaces when empty.
type SectionsParams struct {
	TeamID string `json:"team_id,omitempty"`
}

// SectionLayout is a personal sidebar snapshot. Cached offline layouts are read-only.
type SectionLayout struct {
	Sections []store.Section `json:"sections"`
	Editable bool            `json:"editable"`
}

// SectionEditParams targets one workspace. Move uses an empty section ID
// for the default home. Reorder requires the full sequence of IDs.
type SectionEditParams struct {
	// SourceTeamID identifies the underlying conversation login in a combined sidebar.
	SourceTeamID string   `json:"source_team_id,omitempty"`
	Sort         string   `json:"sort,omitempty"`
	Filter       string   `json:"filter,omitempty"`
	TeamID       string   `json:"team_id"`
	Action       string   `json:"action"`
	SectionID    string   `json:"section_id,omitempty"`
	Name         string   `json:"name,omitempty"`
	Emoji        *string  `json:"emoji,omitempty"`
	ChannelIDs   []string `json:"channel_ids,omitempty"`
	Order        []string `json:"order,omitempty"`
	ConfirmCount *int     `json:"confirm_count,omitempty"`

	// Previewed reorders must still match the original sequence on refresh.
	ExpectedOrder []string `json:"expected_order,omitempty"`
}
