package slack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/kvkenyon/slack-rex/internal/store"
)

// StreamEvent represents a normalized real-time Slack event delivered by the WebSocket.
type StreamEvent struct {
	TeamID    string         `json:"team_id"`
	Type      string         `json:"type"` // message | message_changed | message_deleted | reaction_added | reaction_removed | marked | thread_marked | typing | presence_change | connected | disconnected | sections_changed | auth_error
	ChannelID string         `json:"channel_id,omitempty"`
	TS        string         `json:"ts,omitempty"`
	ThreadTS  string         `json:"thread_ts,omitempty"`
	UserID    string         `json:"user_id,omitempty"`
	Users     []string       `json:"users,omitempty"`
	Presence  string         `json:"presence,omitempty"`
	Emoji     string         `json:"emoji,omitempty"`
	Message   *store.Message `json:"message,omitempty"`
	Error     string         `json:"error,omitempty"`
}

// Stream maintains a resilient WebSocket connection to a single Slack workspace.
type Stream struct {
	client *Client
	onEv   func(StreamEvent)
	onSync func(context.Context)
	pingID atomic.Int64

	writeMu     sync.Mutex
	conn        *websocket.Conn
	presenceIDs []string
}

// NewStream creates a real-time Slack stream handler for a workspace.
func NewStream(client *Client, onEvent func(StreamEvent), onReconnectSync func(context.Context)) *Stream {
	return &Stream{
		client: client,
		onEv:   onEvent,
		onSync: onReconnectSync,
	}
}

// Run blocks until ctx is cancelled, automatically reconnecting with exponential backoff.
func (s *Stream) Run(ctx context.Context) {
	const minBackoff = 2 * time.Second
	const maxBackoff = 60 * time.Second
	backoff := minBackoff

	for {
		if ctx.Err() != nil {
			return
		}
		started := time.Now()
		err := s.connectOnce(ctx)
		if ctx.Err() != nil {
			return
		}
		// Reset backoff if the session stayed connected long enough to be considered healthy.
		if time.Since(started) > 20*time.Second {
			backoff = minBackoff
		}
		if err != nil {
			log.Printf("slack ws (%s) disconnected: %v (reconnecting in %s)", s.client.TeamID(), err, backoff)
		}
		if errors.Is(err, ErrAuthExpired) {
			s.emit(StreamEvent{
				TeamID: s.client.TeamID(),
				Type:   "auth_error",
				Error:  err.Error(),
			})
			backoff = 30 * time.Second
		}

		t := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}

		if !errors.Is(err, ErrAuthExpired) && backoff < maxBackoff {
			backoff *= 2
			if backoff > maxBackoff {
				backoff = maxBackoff
			}
		}
	}
}

func (s *Stream) connectOnce(ctx context.Context) error {
	wsURL, err := s.client.GetWebSocketURL(ctx)
	if err != nil {
		return err
	}
	headers := http.Header{}
	headers.Set("Cookie", "d="+url.QueryEscape(s.client.Cookie()))
	headers.Set("Origin", "https://app.slack.com")
	headers.Set("User-Agent", UserAgent())

	dialer := websocket.Dialer{
		HandshakeTimeout: 15 * time.Second,
	}
	conn, _, err := dialer.DialContext(ctx, wsURL, headers)
	if err != nil {
		return fmt.Errorf("ws dial: %w", err)
	}
	s.writeMu.Lock()
	s.conn = conn
	savedIDs := append([]string(nil), s.presenceIDs...)
	s.writeMu.Unlock()
	defer func() {
		s.writeMu.Lock()
		if s.conn == conn {
			s.conn = nil
		}
		s.writeMu.Unlock()
		_ = conn.Close()
		if ctx.Err() == nil {
			s.emit(StreamEvent{TeamID: s.client.TeamID(), Type: "disconnected"})
		}
	}()

	// Re-subscribe to presence updates on reconnect if we already have user IDs.
	if len(savedIDs) > 0 {
		go s.sendPresenceFrames(savedIDs)
	}

	// Close the socket promptly when context is cancelled.
	go func() {
		<-ctx.Done()
		_ = conn.Close()
	}()

	// Periodic ping keepalive + fast wake-from-sleep detection.
	pingDone := make(chan struct{})
	go func() {
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		lastTick := time.Now()
		for {
			select {
			case <-pingDone:
				return
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				slept := now.Sub(lastTick) > 35*time.Second
				lastTick = now
				if slept {
					// System likely woke from sleep; force immediate reconnect so we never sit on a half-open TCP socket.
					_ = conn.Close()
					return
				}
				id := s.pingID.Add(1)
				if err := s.writeJSON(map[string]any{"id": id, "type": "ping", "time": now.Unix()}); err != nil {
					_ = conn.Close()
					return
				}
			}
		}
	}()
	defer close(pingDone)

	for {
		_ = conn.SetReadDeadline(time.Now().Add(45 * time.Second))
		_, payload, err := conn.ReadMessage()
		if err != nil {
			return err
		}
		s.handleRawFrame(ctx, payload)
	}
}

func (s *Stream) writeJSON(v any) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.conn == nil {
		return errors.New("websocket not connected")
	}
	_ = s.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	return s.conn.WriteJSON(v)
}

// SubscribePresence registers a set of user IDs for real-time presence_change events
// and requests their initial presence state via Slack's WebSocket presence protocol.
func (s *Stream) SubscribePresence(userIDs []string) {
	seen := make(map[string]bool, len(userIDs))
	cleaned := make([]string, 0, len(userIDs))
	for _, id := range userIDs {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		if !strings.HasPrefix(id, "U") && !strings.HasPrefix(id, "W") {
			continue
		}
		seen[id] = true
		cleaned = append(cleaned, id)
		if len(cleaned) >= 500 {
			break
		}
	}
	if len(cleaned) == 0 {
		return
	}
	s.writeMu.Lock()
	s.presenceIDs = cleaned
	s.writeMu.Unlock()
	s.sendPresenceFrames(cleaned)
}

// SendActivity tells Slack the user is active, which should reset Slack's auto-away timer. Slack
// doesn't document this frame; another third-party client uses it for the same purpose.
func (s *Stream) SendActivity() error {
	return s.writeJSON(map[string]any{"type": "tickle"})
}

func (s *Stream) sendPresenceFrames(ids []string) {
	if len(ids) == 0 {
		return
	}
	_ = s.writeJSON(map[string]any{"type": "presence_sub", "ids": ids})
	_ = s.writeJSON(map[string]any{"type": "presence_query", "ids": ids})
}

func (s *Stream) handleRawFrame(ctx context.Context, payload []byte) {
	var envelope struct {
		Name        string          `json:"name"`
		Type        string          `json:"type"`
		Subtype     string          `json:"subtype"`
		Channel     string          `json:"channel"`
		TS          string          `json:"ts"`
		ThreadTS    string          `json:"thread_ts"`
		User        string          `json:"user"`
		Users       []string        `json:"users"`
		Presence    string          `json:"presence"`
		BotID       string          `json:"bot_id"`
		Username    string          `json:"username"`
		UserProfile *rawUserProfile `json:"user_profile"`
		Icons       *rawIcons       `json:"icons"`
		BotProfile  *struct {
			Name  string    `json:"name"`
			Icons *rawIcons `json:"icons"`
		} `json:"bot_profile"`
		Text      string          `json:"text"`
		Reaction  string          `json:"reaction"`
		DeletedTS string          `json:"deleted_ts"`
		Message   json.RawMessage `json:"message"`
		Item      struct {
			Type    string `json:"type"`
			Channel string `json:"channel"`
			TS      string `json:"ts"`
		} `json:"item"`
		Subscription *struct {
			Channel  string `json:"channel"`
			ThreadTS string `json:"thread_ts"`
			LastRead string `json:"last_read"`
		} `json:"subscription"`
		Files       []store.FileAttachment `json:"files"`
		Attachments []store.Attachment     `json:"attachments"`
		Blocks      []json.RawMessage      `json:"blocks"`
	}
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return
	}

	teamID := s.client.TeamID()
	switch envelope.Type {
	case "pref_change":
		// Read the complete layout instead of applying partial preference payloads.
		switch envelope.Name {
		case "channel_sections", "channel_sort", "sidebar_behavior", "filter_dormant_channels":
			s.emit(StreamEvent{TeamID: teamID, Type: "sections_changed"})
		}
	case "channel_section_upserted", "channel_section_deleted", "channel_sections_channels_upserted",
		"channel_sections_channels_removed", "star_added", "star_removed":
		s.emit(StreamEvent{TeamID: teamID, Type: "sections_changed"})
	case "hello":
		s.emit(StreamEvent{TeamID: teamID, Type: "connected"})
		if s.onSync != nil {
			go s.onSync(ctx)
		}

	case "message":
		switch envelope.Subtype {
		case "message_changed", "message_replied":
			var inner rawMessage
			if err := json.Unmarshal(envelope.Message, &inner); err == nil && inner.TS != "" {
				msg := convertRawMessage(teamID, envelope.Channel, inner)
				s.emit(StreamEvent{
					TeamID:    teamID,
					Type:      "message_changed",
					ChannelID: envelope.Channel,
					TS:        msg.TS,
					Message:   &msg,
				})
			}
		case "message_deleted":
			ts := envelope.DeletedTS
			if ts == "" {
				ts = envelope.TS
			}
			s.emit(StreamEvent{
				TeamID:    teamID,
				Type:      "message_deleted",
				ChannelID: envelope.Channel,
				TS:        ts,
			})
		default:
			if envelope.TS == "" {
				return
			}
			username := envelope.Username
			if username == "" && envelope.BotProfile != nil && envelope.BotProfile.Name != "" {
				username = envelope.BotProfile.Name
			}
			if username == "" && envelope.UserProfile != nil {
				username = envelope.UserProfile.bestName()
			}
			avatarURL := envelope.Icons.bestURL()
			if avatarURL == "" && envelope.BotProfile != nil {
				avatarURL = envelope.BotProfile.Icons.bestURL()
			}
			if avatarURL == "" && envelope.UserProfile != nil {
				avatarURL = envelope.UserProfile.bestAvatar()
			}
			msg := store.Message{
				TeamID:      teamID,
				ChannelID:   envelope.Channel,
				TS:          envelope.TS,
				ThreadTS:    envelope.ThreadTS,
				UserID:      envelope.User,
				BotID:       envelope.BotID,
				Username:    username,
				AvatarURL:   avatarURL,
				Text:        envelope.Text,
				Subtype:     envelope.Subtype,
				Files:       envelope.Files,
				Attachments: envelope.Attachments,
				Blocks:      envelope.Blocks,
				CreatedAt:   time.Now().Unix(),
			}
			s.emit(StreamEvent{
				TeamID:    teamID,
				Type:      "message",
				ChannelID: envelope.Channel,
				TS:        envelope.TS,
				UserID:    envelope.User,
				Message:   &msg,
			})
		}

	case "reaction_added", "reaction_removed":
		if envelope.Item.Type == "message" && envelope.Item.Channel != "" {
			s.emit(StreamEvent{
				TeamID:    teamID,
				Type:      envelope.Type,
				ChannelID: envelope.Item.Channel,
				TS:        envelope.Item.TS,
				UserID:    envelope.User,
				Emoji:     envelope.Reaction,
			})
		}

	case "channel_marked", "im_marked", "group_marked", "mpim_marked":
		s.emit(StreamEvent{
			TeamID:    teamID,
			Type:      "marked",
			ChannelID: envelope.Channel,
			TS:        envelope.TS,
		})

	case "thread_marked":
		chID := envelope.Channel
		threadTS := envelope.ThreadTS
		readTS := envelope.TS
		if envelope.Subscription != nil {
			if chID == "" {
				chID = envelope.Subscription.Channel
			}
			if threadTS == "" {
				threadTS = envelope.Subscription.ThreadTS
			}
			if readTS == "" {
				readTS = envelope.Subscription.LastRead
			}
		}
		if chID != "" && threadTS != "" {
			s.emit(StreamEvent{
				TeamID:    teamID,
				Type:      "thread_marked",
				ChannelID: chID,
				ThreadTS:  threadTS,
				TS:        readTS,
			})
		}

	case "user_typing":
		s.emit(StreamEvent{
			TeamID:    teamID,
			Type:      "typing",
			ChannelID: envelope.Channel,
			UserID:    envelope.User,
		})

	case "presence_change":
		ids := make([]string, 0, len(envelope.Users)+1)
		ids = append(ids, envelope.Users...)
		if envelope.User != "" {
			ids = append(ids, envelope.User)
		}
		if len(ids) > 0 && envelope.Presence != "" {
			s.emit(StreamEvent{
				TeamID:   teamID,
				Type:     "presence_change",
				Users:    ids,
				Presence: envelope.Presence,
			})
		}
	}
}

func (s *Stream) emit(ev StreamEvent) {
	if s.onEv != nil {
		s.onEv(ev)
	}
}
