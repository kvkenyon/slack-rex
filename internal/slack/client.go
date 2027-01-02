package slack

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kvkenyon/slack-rex/internal/store"
)

// ErrAuthExpired indicates the xoxc/xoxd session is no longer valid.
var ErrAuthExpired = errors.New("slack session expired; run `slack-rex auth` to refresh")

const defaultBaseURL = "https://slack.com/api/"

// Client talks to Slack's Web API and web-client internal endpoints using xoxc + xoxd.
type Client struct {
	teamID     string
	token      string
	cookie     string
	baseURL    string
	httpClient *http.Client
	fileClient *http.Client // attachment downloads, whose URLs come from message content

	mu       sync.Mutex
	lastCall time.Time
	minGap   time.Duration
}

// NewClient creates a Slack API client for a workspace session.
func NewClient(teamID, token, cookie string) *Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.IdleConnTimeout = 45 * time.Second
	tr.ResponseHeaderTimeout = 20 * time.Second
	return &Client{
		teamID:     teamID,
		token:      token,
		cookie:     cookie,
		baseURL:    defaultBaseURL,
		httpClient: &http.Client{Timeout: 25 * time.Second, Transport: tr},
		fileClient: &http.Client{Timeout: 25 * time.Second, Transport: newPublicTransport(tr)},
		minGap:     120 * time.Millisecond, // gentle client-side pacing
	}
}

// SetBaseURL overrides the Slack API base URL (used in tests or workspace-specific hosts).
func (c *Client) SetBaseURL(u string) {
	if !strings.HasSuffix(u, "/") {
		u += "/"
	}
	c.baseURL = u
}

// SetHTTPClient overrides the underlying HTTP client (useful for tests/custom transports).
func (c *Client) SetHTTPClient(hc *http.Client) {
	c.httpClient = hc
	c.fileClient = hc
}

// Token returns the xoxc token.
func (c *Client) Token() string { return c.token }

// Cookie returns the raw xoxd cookie value.
func (c *Client) Cookie() string { return c.cookie }

// TeamID returns the workspace team ID.
func (c *Client) TeamID() string { return c.teamID }

func (c *Client) pace(ctx context.Context) error {
	c.mu.Lock()
	wait := c.minGap - time.Since(c.lastCall)
	if wait <= 0 {
		c.lastCall = time.Now()
		c.mu.Unlock()
		return nil
	}
	c.lastCall = time.Now().Add(wait)
	c.mu.Unlock()

	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

type apiBaseResponse struct {
	OK    bool   `json:"ok"`
	Error string `json:"error"`
}

type apiError struct {
	method, code string
}

func (e *apiError) Error() string {
	return fmt.Sprintf("slack %s: %s", e.method, e.code)
}

func isAuthError(code string) bool {
	switch code {
	case "invalid_auth", "not_authed", "token_revoked", "token_expired", "account_inactive", "ekm_access_denied":
		return true
	}
	return false
}

// isRepeatable reports whether a method can safely be retried when we can't tell if Slack
// already processed it. Section edits can also overwrite newer changes on replay.
func isRepeatable(method string) bool {
	switch method {
	case "chat.postMessage", "files.completeUploadExternal":
		return false
	}
	return !isSectionWrite(method)
}

func isSectionWrite(method string) bool {
	switch method {
	case "users.prefs.set", "users.channelSections.create",
		"users.channelSections.set", "users.channelSections.delete", "users.channelSections.channels.bulkUpdate",
		"stars.add", "stars.remove":
		return true
	}
	return false
}

// sendErr describes a failure whose outcome is unknown. For methods that must not be repeated it
// warns the user, unless the connection was never made and so nothing can have been delivered.
func sendErr(method string, err error) error {
	var op *net.OpError
	if isRepeatable(method) || (errors.As(err, &op) && op.Op == "dial") {
		return fmt.Errorf("slack %s: %w", method, err)
	}
	return fmt.Errorf("slack %s: no confirmation from Slack, so it may already have been delivered (check before resending): %w", method, err)
}

func isRetryableTransportErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "eof") ||
		strings.Contains(msg, "connection reset") ||
		strings.Contains(msg, "broken pipe") ||
		strings.Contains(msg, "use of closed network connection") ||
		strings.Contains(msg, "http2: server sent goaway")
}

// postForm calls a Slack API method with form-encoded parameters and decodes the JSON response.
func (c *Client) postForm(ctx context.Context, method string, params url.Values, dst any) error {
	if params == nil {
		params = url.Values{}
	}
	endpoint := c.baseURL + method
	if !isRepeatable(method) {
		// These get no retry below, so don't risk them on a stale keep-alive connection.
		c.httpClient.CloseIdleConnections()
	}

	for attempt := 0; attempt < 4; attempt++ {
		if err := c.pace(ctx); err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(params.Encode()))
		if err != nil {
			return err
		}
		if !isRepeatable(method) {
			// Prevent net/http from replaying the POST after a 307 or 308 redirect.
			req.GetBody = nil
		}
		c.applyHeaders(req)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")

		resp, err := c.httpClient.Do(req)
		if err != nil {
			// Retry transient stale keep-alive / connection reset errors after closing idle sockets.
			if attempt < 2 && ctx.Err() == nil && isRepeatable(method) && isRetryableTransportErr(err) {
				c.httpClient.CloseIdleConnections()
				time.Sleep(time.Duration(attempt+1) * 250 * time.Millisecond)
				continue
			}
			return sendErr(method, err)
		}
		body, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			if attempt < 2 && ctx.Err() == nil && isRepeatable(method) {
				c.httpClient.CloseIdleConnections()
				time.Sleep(time.Duration(attempt+1) * 250 * time.Millisecond)
				continue
			}
			return sendErr(method, fmt.Errorf("read response: %w", readErr))
		}

		if resp.StatusCode == http.StatusTooManyRequests {
			if isSectionWrite(method) {
				return &apiError{method: method, code: "ratelimited"}
			}
			retryAfter := 2
			if hdr := resp.Header.Get("Retry-After"); hdr != "" {
				if n, err := strconv.Atoi(hdr); err == nil && n > 0 {
					retryAfter = n
				}
			}
			t := time.NewTimer(time.Duration(retryAfter) * time.Second)
			select {
			case <-ctx.Done():
				t.Stop()
				return ctx.Err()
			case <-t.C:
				continue
			}
		}

		if resp.StatusCode >= 500 && attempt < 2 && isRepeatable(method) {
			t := time.NewTimer(time.Duration(attempt+1) * 500 * time.Millisecond)
			select {
			case <-ctx.Done():
				t.Stop()
				return ctx.Err()
			case <-t.C:
				continue
			}
		}

		if resp.StatusCode >= 500 {
			return sendErr(method, fmt.Errorf("HTTP %d: %s", resp.StatusCode, truncate(string(body), 200)))
		}
		if resp.StatusCode >= 400 {
			return fmt.Errorf("slack %s: HTTP %d: %s", method, resp.StatusCode, truncate(string(body), 200))
		}

		var base apiBaseResponse
		if err := json.Unmarshal(body, &base); err != nil {
			return fmt.Errorf("slack %s decode: %w", method, err)
		}
		if !base.OK {
			if isAuthError(base.Error) {
				return fmt.Errorf("%w (%s)", ErrAuthExpired, base.Error)
			}
			return &apiError{method: method, code: base.Error}
		}
		if dst != nil {
			if err := json.Unmarshal(body, dst); err != nil {
				return fmt.Errorf("slack %s unmarshal: %w", method, err)
			}
		}
		return nil
	}
	return fmt.Errorf("slack %s: exceeded retry budget (rate limited)", method)
}

func (c *Client) applyHeaders(req *http.Request) {
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Cookie", "d="+url.QueryEscape(c.cookie))
	req.Header.Set("Origin", "https://app.slack.com")
	req.Header.Set("User-Agent", UserAgent())
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// AuthTestResponse holds the result of auth.test.
type AuthTestResponse struct {
	URL    string `json:"url"`
	Team   string `json:"team"`
	User   string `json:"user"`
	TeamID string `json:"team_id"`
	UserID string `json:"user_id"`
}

// AuthTest verifies credentials and returns workspace/user identity.
func (c *Client) AuthTest(ctx context.Context) (AuthTestResponse, error) {
	var resp AuthTestResponse
	if err := c.postForm(ctx, "auth.test", nil, &resp); err != nil {
		return AuthTestResponse{}, err
	}
	if c.teamID == "" {
		c.teamID = resp.TeamID
	}
	return resp, nil
}

// BootData holds workspace topology returned by client.userBoot or fallback conversations.
type BootData struct {
	Workspace store.Workspace
	Channels  []store.Channel
}

type userBootRaw struct {
	Self struct {
		ID    string `json:"id"`
		Name  string `json:"name"`
		Prefs struct {
			MutedChannels         string `json:"muted_channels"`
			AllNotificationsPrefs string `json:"all_notifications_prefs"`
		} `json:"prefs"`
	} `json:"self"`
	Prefs struct {
		MutedChannels         string `json:"muted_channels"`
		AllNotificationsPrefs string `json:"all_notifications_prefs"`
	} `json:"prefs"`
	Team struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Domain string `json:"domain"`
	} `json:"team"`
	Channels []rawChannel `json:"channels"`
	IMs      []rawChannel `json:"ims"`
	Starred  []string     `json:"starred"`
}

type rawChannel struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	IsChannel  bool   `json:"is_channel"`
	IsGroup    bool   `json:"is_group"`
	IsIM       bool   `json:"is_im"`
	IsMPIM     bool   `json:"is_mpim"`
	IsPrivate  bool   `json:"is_private"`
	IsMember   bool   `json:"is_member"`
	IsArchived bool   `json:"is_archived"`
	User       string `json:"user"`
	LastRead   string `json:"last_read"`
	Latest     any    `json:"latest"`
	Topic      struct {
		Value string `json:"value"`
	} `json:"topic"`
	Purpose struct {
		Value string `json:"value"`
	} `json:"purpose"`
}

func extractLatestTS(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case map[string]any:
		if ts, ok := x["ts"].(string); ok {
			return ts
		}
	}
	return ""
}

// Boot loads the initial workspace metadata and channel/DM list via client.userBoot,
// falling back to users.conversations if needed.
func (c *Client) Boot(ctx context.Context) (BootData, error) {
	var raw userBootRaw
	err := c.postForm(ctx, "client.userBoot", url.Values{"include_min_version_bump_check": {"1"}}, &raw)
	if err == nil && (len(raw.Channels) > 0 || len(raw.IMs) > 0) {
		teamID := raw.Team.ID
		if teamID == "" {
			teamID = c.teamID
		}
		muted := make(map[string]bool)
		parseMutedPrefs(raw.Self.Prefs.MutedChannels, raw.Self.Prefs.AllNotificationsPrefs, muted)
		parseMutedPrefs(raw.Prefs.MutedChannels, raw.Prefs.AllNotificationsPrefs, muted)
		if len(muted) == 0 {
			if prefMuted, perr := c.GetMutedChannels(ctx); perr == nil {
				for id := range prefMuted {
					muted[id] = true
				}
			}
		}
		starred := make(map[string]bool)
		for _, id := range raw.Starred {
			starred[id] = true
		}

		chans := make([]store.Channel, 0, len(raw.Channels)+len(raw.IMs))
		for _, rc := range raw.Channels {
			if rc.IsArchived {
				continue
			}
			chans = append(chans, convertRawChannel(teamID, rc, muted[rc.ID], starred[rc.ID]))
		}
		for _, rc := range raw.IMs {
			rc.IsIM = true
			chans = append(chans, convertRawChannel(teamID, rc, muted[rc.ID], starred[rc.ID]))
		}
		return BootData{
			Workspace: store.Workspace{
				TeamID:   teamID,
				Name:     raw.Team.Name,
				Domain:   raw.Team.Domain,
				UserID:   raw.Self.ID,
				UserName: raw.Self.Name,
			},
			Channels: chans,
		}, nil
	}

	// Fallback to official users.conversations
	authInfo, aerr := c.AuthTest(ctx)
	if aerr != nil {
		return BootData{}, aerr
	}
	chans, cerr := c.ListConversations(ctx)
	if cerr != nil {
		return BootData{}, cerr
	}
	if prefMuted, perr := c.GetMutedChannels(ctx); perr == nil && len(prefMuted) > 0 {
		for i := range chans {
			if prefMuted[chans[i].ID] {
				chans[i].IsMuted = true
			}
		}
	}
	return BootData{
		Workspace: store.Workspace{
			TeamID:   authInfo.TeamID,
			Name:     authInfo.Team,
			UserID:   authInfo.UserID,
			UserName: authInfo.User,
		},
		Channels: chans,
	}, nil
}

func convertRawChannel(teamID string, rc rawChannel, isMuted, isStarred bool) store.Channel {
	kind := "channel"
	switch {
	case rc.IsIM || strings.HasPrefix(rc.ID, "D"):
		kind = "dm"
	case rc.IsMPIM:
		kind = "mpim"
	case rc.IsPrivate || rc.IsGroup || strings.HasPrefix(rc.ID, "G"):
		kind = "private"
	}
	return store.Channel{
		TeamID:    teamID,
		ID:        rc.ID,
		Name:      rc.Name,
		Kind:      kind,
		IsPrivate: rc.IsPrivate || rc.IsGroup,
		IsMember:  rc.IsMember || kind == "dm" || kind == "mpim",
		IsMuted:   isMuted,
		IsStarred: isStarred,
		DMUserID:  rc.User,
		Topic:     rc.Topic.Value,
		Purpose:   rc.Purpose.Value,
		LastRead:  rc.LastRead,
		LatestTS:  extractLatestTS(rc.Latest),
	}
}

// ListConversations fetches channels/DMs via users.conversations with pagination.
func (c *Client) ListConversations(ctx context.Context) ([]store.Channel, error) {
	var all []store.Channel
	cursor := ""
	for {
		params := url.Values{
			"types":            {"public_channel,private_channel,mpim,im"},
			"exclude_archived": {"true"},
			"limit":            {"200"},
		}
		if cursor != "" {
			params.Set("cursor", cursor)
		}
		var resp struct {
			Channels         []rawChannel `json:"channels"`
			ResponseMetadata struct {
				NextCursor string `json:"next_cursor"`
			} `json:"response_metadata"`
		}
		if err := c.postForm(ctx, "users.conversations", params, &resp); err != nil {
			return nil, err
		}
		for _, rc := range resp.Channels {
			all = append(all, convertRawChannel(c.teamID, rc, false, false))
		}
		cursor = resp.ResponseMetadata.NextCursor
		if cursor == "" {
			break
		}
	}
	return all, nil
}

// ChannelCount represents unread/mention counts from client.counts.
type ChannelCount struct {
	ID           string `json:"id"`
	LastRead     string `json:"last_read"`
	Latest       string `json:"latest"`
	HasUnreads   bool   `json:"has_unreads"`
	MentionCount int    `json:"mention_count"`
	DMCount      int    `json:"dm_count"`
}

// CountsResult aggregates workspace-wide unread counts.
type CountsResult struct {
	Channels []ChannelCount
	MPIMs    []ChannelCount
	IMs      []ChannelCount
}

// ClientCounts fetches exact workspace-wide unread and mention counts via client.counts.
func (c *Client) ClientCounts(ctx context.Context) (CountsResult, error) {
	var raw struct {
		Channels []ChannelCount `json:"channels"`
		MPIMs    []ChannelCount `json:"mpims"`
		IMs      []ChannelCount `json:"ims"`
	}
	params := url.Values{
		"thread_counts_by_channel": {"true"},
		"org_wide_aware":           {"true"},
	}
	if err := c.postForm(ctx, "client.counts", params, &raw); err != nil {
		return CountsResult{}, err
	}
	return CountsResult{
		Channels: raw.Channels,
		MPIMs:    raw.MPIMs,
		IMs:      raw.IMs,
	}, nil
}

// ListEmojis fetches custom workspace emojis and aliases via emoji.list.
func (c *Client) ListEmojis(ctx context.Context) ([]store.CustomEmoji, error) {
	var resp struct {
		Emoji map[string]string `json:"emoji"`
	}
	if err := c.postForm(ctx, "emoji.list", nil, &resp); err != nil {
		return nil, err
	}
	out := make([]store.CustomEmoji, 0, len(resp.Emoji))
	for name, val := range resp.Emoji {
		ce := store.CustomEmoji{
			TeamID: c.teamID,
			Name:   name,
		}
		if strings.HasPrefix(val, "alias:") {
			ce.AliasFor = strings.TrimPrefix(val, "alias:")
		} else {
			ce.URL = val
		}
		out = append(out, ce)
	}
	return out, nil
}

// ListUsers paginates users.list for the workspace.
func (c *Client) ListUsers(ctx context.Context) ([]store.User, error) {
	var all []store.User
	cursor := ""
	for {
		params := url.Values{"limit": {"200"}}
		if cursor != "" {
			params.Set("cursor", cursor)
		}
		var resp struct {
			Members []struct {
				ID       string `json:"id"`
				Name     string `json:"name"`
				RealName string `json:"real_name"`
				IsBot    bool   `json:"is_bot"`
				Deleted  bool   `json:"deleted"`
				Profile  struct {
					DisplayName string `json:"display_name"`
					RealName    string `json:"real_name"`
					Title       string `json:"title"`
					StatusText  string `json:"status_text"`
					StatusEmoji string `json:"status_emoji"`
					Image72     string `json:"image_72"`
					Image48     string `json:"image_48"`
					Image32     string `json:"image_32"`
					Image192    string `json:"image_192"`
					Image24     string `json:"image_24"`
				} `json:"profile"`
			} `json:"members"`
			ResponseMetadata struct {
				NextCursor string `json:"next_cursor"`
			} `json:"response_metadata"`
		}
		if err := c.postForm(ctx, "users.list", params, &resp); err != nil {
			return nil, err
		}
		for _, m := range resp.Members {
			realName := m.RealName
			if realName == "" {
				realName = m.Profile.RealName
			}
			avatarURL := firstNonEmpty(m.Profile.Image72, m.Profile.Image48, m.Profile.Image192, m.Profile.Image32, m.Profile.Image24)
			all = append(all, store.User{
				TeamID:      c.teamID,
				ID:          m.ID,
				Name:        m.Name,
				RealName:    realName,
				DisplayName: m.Profile.DisplayName,
				Title:       m.Profile.Title,
				StatusText:  m.Profile.StatusText,
				StatusEmoji: m.Profile.StatusEmoji,
				AvatarURL:   avatarURL,
				IsBot:       m.IsBot,
				Deleted:     m.Deleted,
			})
		}
		cursor = resp.ResponseMetadata.NextCursor
		if cursor == "" {
			break
		}
	}
	return all, nil
}

// GetUserInfo fetches profile details for a single user ID (including external Slack Connect users).
func (c *Client) GetUserInfo(ctx context.Context, userID string) (store.User, error) {
	if strings.TrimSpace(userID) == "" {
		return store.User{}, errors.New("empty user ID")
	}
	var resp struct {
		User struct {
			ID       string `json:"id"`
			Name     string `json:"name"`
			RealName string `json:"real_name"`
			IsBot    bool   `json:"is_bot"`
			Deleted  bool   `json:"deleted"`
			Profile  struct {
				DisplayName string `json:"display_name"`
				RealName    string `json:"real_name"`
				Title       string `json:"title"`
				StatusText  string `json:"status_text"`
				StatusEmoji string `json:"status_emoji"`
				Image72     string `json:"image_72"`
				Image48     string `json:"image_48"`
				Image192    string `json:"image_192"`
				Image32     string `json:"image_32"`
				Image24     string `json:"image_24"`
			} `json:"profile"`
		} `json:"user"`
	}
	if err := c.postForm(ctx, "users.info", url.Values{"user": {userID}}, &resp); err != nil {
		return store.User{}, err
	}
	u := resp.User
	if u.ID == "" {
		return store.User{}, fmt.Errorf("users.info %s returned empty user", userID)
	}
	realName := firstNonEmpty(u.RealName, u.Profile.RealName)
	avatarURL := firstNonEmpty(u.Profile.Image72, u.Profile.Image48, u.Profile.Image192, u.Profile.Image32, u.Profile.Image24)
	return store.User{
		TeamID:      c.teamID,
		ID:          u.ID,
		Name:        u.Name,
		RealName:    realName,
		DisplayName: u.Profile.DisplayName,
		Title:       u.Profile.Title,
		StatusText:  u.Profile.StatusText,
		StatusEmoji: u.Profile.StatusEmoji,
		AvatarURL:   avatarURL,
		IsBot:       u.IsBot,
		Deleted:     u.Deleted,
	}, nil
}

type rawIcons struct {
	Image72 string `json:"image_72"`
	Image64 string `json:"image_64"`
	Image48 string `json:"image_48"`
	Image36 string `json:"image_36"`
	Image32 string `json:"image_32"`
	Emoji   string `json:"emoji"`
}

func (ic *rawIcons) bestURL() string {
	if ic == nil {
		return ""
	}
	return firstNonEmpty(ic.Image72, ic.Image64, ic.Image48, ic.Image36, ic.Image32)
}

type rawUserProfile struct {
	DisplayName string `json:"display_name"`
	RealName    string `json:"real_name"`
	Name        string `json:"name"`
	FirstName   string `json:"first_name"`
	Image72     string `json:"image_72"`
	Image48     string `json:"image_48"`
	Image32     string `json:"image_32"`
}

func (up *rawUserProfile) bestName() string {
	if up == nil {
		return ""
	}
	return firstNonEmpty(up.DisplayName, up.RealName, up.Name, up.FirstName)
}

func (up *rawUserProfile) bestAvatar() string {
	if up == nil {
		return ""
	}
	return firstNonEmpty(up.Image72, up.Image48, up.Image32)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

type rawMessage struct {
	Type        string          `json:"type"`
	Subtype     string          `json:"subtype"`
	TS          string          `json:"ts"`
	ThreadTS    string          `json:"thread_ts"`
	User        string          `json:"user"`
	BotID       string          `json:"bot_id"`
	Username    string          `json:"username"`
	UserProfile *rawUserProfile `json:"user_profile"`
	Icons       *rawIcons       `json:"icons"`
	BotProfile  *struct {
		Name  string    `json:"name"`
		Icons *rawIcons `json:"icons"`
	} `json:"bot_profile"`
	Text        string `json:"text"`
	ReplyCount  int    `json:"reply_count"`
	LatestReply string `json:"latest_reply"`
	Edited      *struct {
		TS string `json:"ts"`
	} `json:"edited"`
	Reactions   []store.Reaction       `json:"reactions"`
	Files       []store.FileAttachment `json:"files"`
	Attachments []store.Attachment     `json:"attachments"`
	Blocks      []json.RawMessage      `json:"blocks"`
}

func convertRawMessage(teamID, channelID string, rm rawMessage) store.Message {
	editedTS := ""
	if rm.Edited != nil {
		editedTS = rm.Edited.TS
	}
	username := rm.Username
	if username == "" && rm.BotProfile != nil && rm.BotProfile.Name != "" {
		username = rm.BotProfile.Name
	}
	if username == "" && rm.UserProfile != nil {
		username = rm.UserProfile.bestName()
	}
	avatarURL := rm.Icons.bestURL()
	if avatarURL == "" && rm.BotProfile != nil {
		avatarURL = rm.BotProfile.Icons.bestURL()
	}
	if avatarURL == "" && rm.UserProfile != nil {
		avatarURL = rm.UserProfile.bestAvatar()
	}
	return store.Message{
		TeamID:      teamID,
		ChannelID:   channelID,
		TS:          rm.TS,
		ThreadTS:    rm.ThreadTS,
		UserID:      rm.User,
		BotID:       rm.BotID,
		Username:    username,
		AvatarURL:   avatarURL,
		Text:        rm.Text,
		Subtype:     rm.Subtype,
		EditedTS:    editedTS,
		ReplyCount:  rm.ReplyCount,
		LatestReply: rm.LatestReply,
		Reactions:   rm.Reactions,
		Files:       rm.Files,
		Attachments: rm.Attachments,
		Blocks:      rm.Blocks,
	}
}

// ConversationsHistory fetches recent messages for a channel.
func (c *Client) ConversationsHistory(ctx context.Context, channelID, oldest string, limit int) ([]store.Message, error) {
	if limit <= 0 {
		limit = 50
	}
	params := url.Values{
		"channel": {channelID},
		"limit":   {strconv.Itoa(limit)},
	}
	if oldest != "" {
		params.Set("oldest", oldest)
	}
	var resp struct {
		Messages []rawMessage `json:"messages"`
	}
	if err := c.postForm(ctx, "conversations.history", params, &resp); err != nil {
		return nil, err
	}
	out := make([]store.Message, 0, len(resp.Messages))
	for _, rm := range resp.Messages {
		out = append(out, convertRawMessage(c.teamID, channelID, rm))
	}
	return out, nil
}

// ConversationsHistoryAt fetches up to limit messages at and before latest (inclusive).
func (c *Client) ConversationsHistoryAt(ctx context.Context, channelID, latest string, limit int) ([]store.Message, error) {
	if limit <= 0 {
		limit = 50
	}
	params := url.Values{
		"channel":   {channelID},
		"latest":    {latest},
		"inclusive": {"true"},
		"limit":     {strconv.Itoa(limit)},
	}
	var resp struct {
		Messages []rawMessage `json:"messages"`
	}
	if err := c.postForm(ctx, "conversations.history", params, &resp); err != nil {
		return nil, err
	}
	out := make([]store.Message, 0, len(resp.Messages))
	for _, rm := range resp.Messages {
		out = append(out, convertRawMessage(c.teamID, channelID, rm))
	}
	return out, nil
}

// ConversationsHistoryBefore fetches up to limit messages older than before, and
// reports whether Slack has even older ones. It reads past a few empty pages, since
// asking for the same ts again would only return the same empty page.
func (c *Client) ConversationsHistoryBefore(ctx context.Context, channelID, before string, limit int) ([]store.Message, bool, error) {
	params := url.Values{
		"channel":   {channelID},
		"latest":    {before},
		"inclusive": {"false"},
		"limit":     {strconv.Itoa(limit)},
	}
	for page := 1; ; page++ {
		var resp struct {
			Messages         []rawMessage `json:"messages"`
			HasMore          bool         `json:"has_more"`
			ResponseMetadata struct {
				NextCursor string `json:"next_cursor"`
			} `json:"response_metadata"`
		}
		if err := c.postForm(ctx, "conversations.history", params, &resp); err != nil {
			return nil, false, err
		}
		cursor := resp.ResponseMetadata.NextCursor
		if len(resp.Messages) == 0 && resp.HasMore && cursor != "" && page < 5 {
			params.Set("cursor", cursor)
			continue
		}
		out := make([]store.Message, 0, len(resp.Messages))
		for _, rm := range resp.Messages {
			out = append(out, convertRawMessage(c.teamID, channelID, rm))
		}
		return out, resp.HasMore, nil
	}
}

// ConversationsReplies fetches all messages in a thread.
func (c *Client) ConversationsReplies(ctx context.Context, channelID, threadTS string, limit int) ([]store.Message, error) {
	if limit <= 0 {
		limit = 100
	}
	params := url.Values{
		"channel": {channelID},
		"ts":      {threadTS},
		"limit":   {strconv.Itoa(limit)},
	}
	var resp struct {
		Messages []rawMessage `json:"messages"`
	}
	if err := c.postForm(ctx, "conversations.replies", params, &resp); err != nil {
		return nil, err
	}
	out := make([]store.Message, 0, len(resp.Messages))
	for _, rm := range resp.Messages {
		out = append(out, convertRawMessage(c.teamID, channelID, rm))
	}
	return out, nil
}

// PostMessage posts a message (or thread reply) as the authenticated user.
func (c *Client) PostMessage(ctx context.Context, channelID, text, threadTS string, broadcast bool) (store.Message, error) {
	params := url.Values{
		"channel": {channelID},
		"text":    {text},
	}
	if threadTS != "" {
		params.Set("thread_ts", threadTS)
		if broadcast {
			params.Set("reply_broadcast", "true")
		}
	}
	var resp struct {
		Channel string     `json:"channel"`
		TS      string     `json:"ts"`
		Message rawMessage `json:"message"`
	}
	if err := c.postForm(ctx, "chat.postMessage", params, &resp); err != nil {
		return store.Message{}, err
	}
	msg := convertRawMessage(c.teamID, channelID, resp.Message)
	if msg.TS == "" {
		msg.TS = resp.TS
	}
	if msg.Text == "" {
		msg.Text = text
	}
	if msg.ThreadTS == "" {
		msg.ThreadTS = threadTS
	}
	return msg, nil
}

// UpdateMessage edits an existing message.
func (c *Client) UpdateMessage(ctx context.Context, channelID, ts, text string) error {
	return c.postForm(ctx, "chat.update", url.Values{
		"channel": {channelID},
		"ts":      {ts},
		"text":    {text},
	}, nil)
}

// DeleteMessage deletes a message.
func (c *Client) DeleteMessage(ctx context.Context, channelID, ts string) error {
	return c.postForm(ctx, "chat.delete", url.Values{
		"channel": {channelID},
		"ts":      {ts},
	}, nil)
}

// MessagePermalink lets Slack supply the workspace URL and thread context.
func (c *Client) MessagePermalink(ctx context.Context, channel, ts string) (string, error) {
	var result struct {
		Permalink string `json:"permalink"`
	}
	if err := c.postForm(ctx, "chat.getPermalink", url.Values{"channel": {channel}, "message_ts": {ts}}, &result); err != nil {
		return "", err
	}
	u, err := url.Parse(result.Permalink)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return "", errors.New("Slack returned an invalid message link")
	}
	return result.Permalink, nil
}

// AddReaction adds an emoji reaction to a message.
func (c *Client) AddReaction(ctx context.Context, channelID, ts, emoji string) error {
	emoji = strings.Trim(emoji, ":")
	return c.postForm(ctx, "reactions.add", url.Values{
		"channel":   {channelID},
		"timestamp": {ts},
		"name":      {emoji},
	}, nil)
}

// RemoveReaction removes an emoji reaction from a message.
func (c *Client) RemoveReaction(ctx context.Context, channelID, ts, emoji string) error {
	emoji = strings.Trim(emoji, ":")
	return c.postForm(ctx, "reactions.remove", url.Values{
		"channel":   {channelID},
		"timestamp": {ts},
		"name":      {emoji},
	}, nil)
}

// MarkConversation moves the read cursor for a channel or DM.
func (c *Client) MarkConversation(ctx context.Context, channelID, ts string) error {
	return c.postForm(ctx, "conversations.mark", url.Values{
		"channel": {channelID},
		"ts":      {ts},
	}, nil)
}

// MarkThreadRead marks a subscribed Slack thread read up to readTS via subscriptions.thread.mark.
func (c *Client) MarkThreadRead(ctx context.Context, channelID, threadTS, readTS string) error {
	ts := readTS
	if ts == "" {
		ts = threadTS
	}
	return c.postForm(ctx, "subscriptions.thread.mark", url.Values{
		"channel":   {channelID},
		"thread_ts": {threadTS},
		"ts":        {ts},
		"read":      {"1"},
	}, nil)
}

type rawThreadViewReply struct {
	TS   string `json:"ts"`
	User string `json:"user"`
	Text string `json:"text"`
}

type rawThreadViewRoot struct {
	Channel      string `json:"channel"`
	TS           string `json:"ts"`
	ThreadTS     string `json:"thread_ts"`
	User         string `json:"user"`
	Text         string `json:"text"`
	LastRead     string `json:"last_read"`
	LatestReply  string `json:"latest_reply"`
	UnreadCount  int    `json:"unread_count"`
	MentionCount int    `json:"mention_count"`
}

type rawThreadViewItem struct {
	Channel       string               `json:"channel"`
	ChannelID     string               `json:"channel_id"`
	ThreadTS      string               `json:"thread_ts"`
	LastRead      string               `json:"last_read"`
	LatestReply   string               `json:"latest_reply"`
	UnreadCount   int                  `json:"unread_count"`
	MentionCount  int                  `json:"mention_count"`
	RootMsg       *rawThreadViewRoot   `json:"root_msg"`
	Root          *rawThreadViewRoot   `json:"root"`
	UnreadReplies []rawThreadViewReply `json:"unread_replies"`
	LatestReplies []rawThreadViewReply `json:"latest_replies"`
}

// parseThreadsViewPayload parses Slack's subscriptions.thread.getView response into unread threads.
func parseThreadsViewPayload(teamID string, rawThreads json.RawMessage) []store.UnreadThread {
	trimmed := strings.TrimSpace(string(rawThreads))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	var items []rawThreadViewItem
	if strings.HasPrefix(trimmed, "[") {
		_ = json.Unmarshal(rawThreads, &items)
	} else {
		var wrapper struct {
			Items []rawThreadViewItem `json:"items"`
		}
		if err := json.Unmarshal(rawThreads, &wrapper); err == nil {
			items = wrapper.Items
		}
	}
	if len(items) == 0 {
		return nil
	}

	now := time.Now().Unix()
	out := make([]store.UnreadThread, 0, len(items))
	for _, it := range items {
		root := it.RootMsg
		if root == nil {
			root = it.Root
		}
		chID := it.Channel
		if chID == "" {
			chID = it.ChannelID
		}
		if chID == "" && root != nil {
			chID = root.Channel
		}
		threadTS := it.ThreadTS
		if threadTS == "" && root != nil {
			if root.ThreadTS != "" {
				threadTS = root.ThreadTS
			} else {
				threadTS = root.TS
			}
		}
		if chID == "" || threadTS == "" {
			continue
		}

		lastRead := it.LastRead
		if lastRead == "" && root != nil {
			lastRead = root.LastRead
		}
		latestReply := it.LatestReply
		if latestReply == "" && root != nil {
			latestReply = root.LatestReply
		}
		unreadCount := it.UnreadCount
		if unreadCount == 0 && root != nil {
			unreadCount = root.UnreadCount
		}
		mentionCount := it.MentionCount
		if mentionCount == 0 && root != nil {
			mentionCount = root.MentionCount
		}

		latestText := ""
		if len(it.UnreadReplies) > 0 {
			if len(it.UnreadReplies) > unreadCount {
				unreadCount = len(it.UnreadReplies)
			}
			last := it.UnreadReplies[len(it.UnreadReplies)-1]
			if last.TS > latestReply {
				latestReply = last.TS
			}
			latestText = last.Text
		} else if len(it.LatestReplies) > 0 {
			last := it.LatestReplies[len(it.LatestReplies)-1]
			if last.TS > latestReply {
				latestReply = last.TS
			}
			latestText = last.Text
		}
		if unreadCount == 0 && latestReply != "" && lastRead != "" && latestReply > lastRead {
			unreadCount = 1
		}
		if unreadCount <= 0 && mentionCount <= 0 {
			continue
		}

		rootUser, rootText := "", ""
		if root != nil {
			rootUser = root.User
			rootText = root.Text
		}
		out = append(out, store.UnreadThread{
			TeamID:       teamID,
			ChannelID:    chID,
			ThreadTS:     threadTS,
			LastRead:     lastRead,
			LatestReply:  latestReply,
			UnreadCount:  unreadCount,
			MentionCount: mentionCount,
			RootUserID:   rootUser,
			RootText:     rootText,
			LatestText:   latestText,
			UpdatedAt:    now,
		})
	}
	return out
}

// GetUnreadThreads fetches unread subscribed threads via Slack's subscriptions.thread.getView API.
func (c *Client) GetUnreadThreads(ctx context.Context) ([]store.UnreadThread, error) {
	var raw struct {
		Threads json.RawMessage `json:"threads"`
	}
	params := url.Values{
		"limit":          {"30"},
		"current_ts":     {fmt.Sprintf("%d.000000", time.Now().Unix())},
		"org_wide_aware": {"true"},
	}
	if err := c.postForm(ctx, "subscriptions.thread.getView", params, &raw); err != nil {
		return nil, err
	}
	return parseThreadsViewPayload(c.teamID, raw.Threads), nil
}

func parseMutedPrefs(mutedCSV, allNotifJSON string, dst map[string]bool) {
	for _, id := range strings.Split(mutedCSV, ",") {
		if id = strings.TrimSpace(id); id != "" {
			dst[id] = true
		}
	}
	if strings.TrimSpace(allNotifJSON) != "" {
		var parsed struct {
			Channels map[string]struct {
				Muted bool `json:"muted"`
			} `json:"channels"`
		}
		if err := json.Unmarshal([]byte(allNotifJSON), &parsed); err == nil {
			for id, ch := range parsed.Channels {
				if ch.Muted && strings.TrimSpace(id) != "" {
					dst[strings.TrimSpace(id)] = true
				}
			}
		}
	}
}

// GetMutedChannels fetches the user's muted channel IDs from Slack via users.prefs.get.
func (c *Client) GetMutedChannels(ctx context.Context) (map[string]bool, error) {
	var prefsResp struct {
		Prefs struct {
			MutedChannels         string `json:"muted_channels"`
			AllNotificationsPrefs string `json:"all_notifications_prefs"`
		} `json:"prefs"`
	}
	if err := c.postForm(ctx, "users.prefs.get", nil, &prefsResp); err != nil {
		return nil, err
	}
	out := make(map[string]bool)
	parseMutedPrefs(prefsResp.Prefs.MutedChannels, prefsResp.Prefs.AllNotificationsPrefs, out)
	return out, nil
}

// SetChannelMuted mutes or unmutes a channel in Slack via users.prefs.get + users.prefs.set.
func (c *Client) SetChannelMuted(ctx context.Context, channelID string, muted bool) error {
	existingMap, err := c.GetMutedChannels(ctx)
	if err != nil {
		return err
	}
	if muted {
		existingMap[channelID] = true
	} else {
		delete(existingMap, channelID)
	}
	updated := make([]string, 0, len(existingMap))
	for id := range existingMap {
		updated = append(updated, id)
	}
	csvVal := strings.Join(updated, ",")
	prefsJSON, _ := json.Marshal(map[string]string{"muted_channels": csvVal})
	if err := c.postForm(ctx, "users.prefs.set", url.Values{
		"prefs": {string(prefsJSON)},
	}, nil); err == nil {
		return nil
	}
	return c.postForm(ctx, "users.prefs.set", url.Values{
		"name":  {"muted_channels"},
		"value": {csvVal},
	}, nil)
}

// SearchMessages calls Slack's server-side search.messages API.
func (c *Client) SearchMessages(ctx context.Context, query string, count int) ([]store.Message, error) {
	if count <= 0 {
		count = 20
	}
	params := url.Values{
		"query":    {query},
		"count":    {strconv.Itoa(count)},
		"sort":     {"timestamp"},
		"sort_dir": {"desc"},
	}
	var resp struct {
		Messages struct {
			Matches []struct {
				TS        string `json:"ts"`
				User      string `json:"user"`
				Username  string `json:"username"`
				Text      string `json:"text"`
				Permalink string `json:"permalink"`
				Channel   struct {
					ID   string `json:"id"`
					Name string `json:"name"`
				} `json:"channel"`
			} `json:"matches"`
		} `json:"messages"`
	}
	if err := c.postForm(ctx, "search.messages", params, &resp); err != nil {
		return nil, err
	}
	out := make([]store.Message, 0, len(resp.Messages.Matches))
	for _, m := range resp.Messages.Matches {
		out = append(out, store.Message{
			TeamID:     c.teamID,
			ChannelID:  m.Channel.ID,
			TS:         m.TS,
			ThreadTS:   permalinkThreadTS(m.Permalink),
			UserID:     m.User,
			Username:   m.Username,
			AuthorName: m.Username,
			Text:       m.Text,
		})
	}
	return out, nil
}

// permalinkThreadTS extracts the parent thread ts that Slack appends to
// permalinks of thread replies (…/p1700000001000200?thread_ts=1700000000.000100).
func permalinkThreadTS(permalink string) string {
	if permalink == "" {
		return ""
	}
	u, err := url.Parse(permalink)
	if err != nil {
		return ""
	}
	return u.Query().Get("thread_ts")
}

// UploadFile uploads a local file into a Slack channel/thread using the v2 external upload API.
func (c *Client) UploadFile(ctx context.Context, channelID, threadTS, filePath, comment string) (string, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return "", fmt.Errorf("read file: %w", err)
	}
	filename := filepath.Base(filePath)

	var urlResp struct {
		UploadURL string `json:"upload_url"`
		FileID    string `json:"file_id"`
	}
	if err := c.postForm(ctx, "files.getUploadURLExternal", url.Values{
		"filename": {filename},
		"length":   {strconv.Itoa(len(data))},
	}, &urlResp); err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, urlResp.UploadURL, bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	upResp, err := c.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("upload bytes: %w", err)
	}
	_, _ = io.Copy(io.Discard, upResp.Body)
	_ = upResp.Body.Close()
	if upResp.StatusCode >= 400 {
		return "", fmt.Errorf("upload bytes: HTTP %d", upResp.StatusCode)
	}

	filesPayload, _ := json.Marshal([]map[string]string{{
		"id":    urlResp.FileID,
		"title": filename,
	}})
	completeParams := url.Values{
		"files":      {string(filesPayload)},
		"channel_id": {channelID},
	}
	if threadTS != "" {
		completeParams.Set("thread_ts", threadTS)
	}
	if comment != "" {
		completeParams.Set("initial_comment", comment)
	}
	if err := c.postForm(ctx, "files.completeUploadExternal", completeParams, nil); err != nil {
		return "", err
	}
	return urlResp.FileID, nil
}

// isSlackAuthURL reports whether session credentials may be sent to u.
func isSlackAuthURL(u *url.URL) bool {
	if u.Scheme != "https" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "slack.com" || strings.HasSuffix(host, ".slack.com")
}

const maxDownloadFileSize = 100 << 20 // 100 MiB safety cap for attachment downloads

// DownloadFile downloads a Slack file or public CDN image URL to destPath.
// Session credentials are sent only to *.slack.com hosts over HTTPS, and response size is capped.
// Because message senders choose these URLs, plain HTTP and private network addresses are refused.
func (c *Client) DownloadFile(ctx context.Context, rawURL, destPath string) error {
	dir := filepath.Dir(destPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	if req.URL.Scheme != "https" {
		return fmt.Errorf("download %s: only https URLs are allowed", rawURL)
	}
	if isSlackAuthURL(req.URL) {
		c.applyHeaders(req)
	} else {
		req.Header.Set("User-Agent", UserAgent())
	}
	fc := *c.fileClient
	fc.CheckRedirect = checkDownloadRedirect
	resp, err := fc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("download %s: HTTP %d", rawURL, resp.StatusCode)
	}
	if resp.ContentLength > maxDownloadFileSize {
		return fmt.Errorf("download %s: file size %d exceeds %d byte limit", rawURL, resp.ContentLength, maxDownloadFileSize)
	}
	f, err := os.CreateTemp(dir, ".download-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	n, err := io.Copy(f, io.LimitReader(resp.Body, maxDownloadFileSize+1))
	if err != nil {
		_ = f.Close()
		return err
	}
	if n > maxDownloadFileSize {
		_ = f.Close()
		return fmt.Errorf("download %s: exceeded %d byte limit", rawURL, maxDownloadFileSize)
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, destPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// GetWebSocketURL resolves the real-time WebSocket URL for this workspace session.
// It tries Slack's modern client.getWebSocketURL first and falls back to rtm.connect.
func (c *Client) GetWebSocketURL(ctx context.Context) (string, error) {
	var modern struct {
		PrimaryURL string `json:"primary_websocket_url"`
		URL        string `json:"url"`
	}
	params := url.Values{"batch_presence_aware": {"1"}}
	if c.teamID != "" {
		params.Set("team_id", c.teamID)
	}
	if err := c.postForm(ctx, "client.getWebSocketURL", params, &modern); err == nil {
		wsURL := modern.PrimaryURL
		if wsURL == "" {
			wsURL = modern.URL
		}
		if wsURL != "" {
			return appendWSParams(wsURL, c.token), nil
		}
	} else if errors.Is(err, ErrAuthExpired) {
		return "", err
	}

	var rtm struct {
		URL string `json:"url"`
	}
	if err := c.postForm(ctx, "rtm.connect", url.Values{"batch_presence_aware": {"1"}}, &rtm); err != nil {
		return "", err
	}
	if rtm.URL == "" {
		return "", errors.New("slack returned empty websocket URL")
	}
	return rtm.URL, nil
}

func appendWSParams(rawURL, token string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	q := u.Query()
	if q.Get("token") == "" && token != "" {
		q.Set("token", token)
	}
	if q.Get("batch_presence_aware") == "" {
		q.Set("batch_presence_aware", "1")
	}
	u.RawQuery = q.Encode()
	return u.String()
}
