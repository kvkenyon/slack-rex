package demo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/kvkenyon/slack-rex/internal/config"
	"github.com/kvkenyon/slack-rex/internal/rpc"
	"github.com/kvkenyon/slack-rex/internal/store"
	"github.com/kvkenyon/slack-rex/internal/version"
)

const (
	demoTeamID   = "T01DEMO"
	demoTeamName = "Acme Engineering"
	demoSelfID   = "U01ALEX"
	demoSelfName = "alex"
)

// Server runs a fully offline, zero-credentials demo RPC server backed by a temporary
// SQLite database and generated local PNG assets so anyone can test-drive or record
// `slack-rex --demo` without touching real Slack workspaces or Keychain credentials.
type Server struct {
	dir        string
	socketPath string
	store      *store.Store
	rpcServer  *rpc.Server
	cancel     context.CancelFunc
	done       chan struct{}

	mu       sync.RWMutex
	cfg      config.Config
	presence map[string]string
	assets   map[string]string
}

// Start creates a temporary demo workspace, seeds realistic channels, threads, attachments,
// inline charts, staged agent drafts, and starts serving RPC over a temp Unix socket.
func Start(parent context.Context) (*Server, error) {
	// Prefer /tmp for a short Unix socket path so macOS never hits its 104-byte sun_path limit.
	dir, err := os.MkdirTemp("/tmp", "srx-demo-*")
	if err != nil {
		dir, err = os.MkdirTemp("", "srx-demo-*")
	}
	if err != nil {
		return nil, fmt.Errorf("create demo temp dir: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}

	filesDir := filepath.Join(dir, "files")
	assets, err := generateDemoAssets(filesDir)
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, fmt.Errorf("generate demo assets: %w", err)
	}

	st, err := store.Open(filepath.Join(dir, "demo.db"))
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, fmt.Errorf("open demo store: %w", err)
	}

	if err := seedDemoWorkspace(st); err != nil {
		_ = st.Close()
		_ = os.RemoveAll(dir)
		return nil, fmt.Errorf("seed demo workspace: %w", err)
	}

	ctx, cancel := context.WithCancel(parent)
	cfg := config.DefaultConfig()
	cfg.UnreadsOnly = false // Show full rich channel list in demo mode right away.

	s := &Server{
		dir:        dir,
		socketPath: filepath.Join(dir, "demo.sock"),
		store:      st,
		cancel:     cancel,
		done:       make(chan struct{}),
		cfg:        cfg,
		assets:     assets,
		presence: map[string]string{
			demoTeamID + "/U01ALEX":  "active",
			demoTeamID + "/U01MAYA":  "active",
			demoTeamID + "/U01SAM":   "active",
			demoTeamID + "/U01ELENA": "away",
			demoTeamID + "/U01BOT":   "active",
		},
	}
	s.rpcServer = rpc.NewServer(s.socketPath, s.handleRPC)

	go func() {
		defer close(s.done)
		_ = s.rpcServer.Serve(ctx)
	}()

	// Wait briefly until the Unix socket is accepting connections.
	cl := rpc.NewClient(s.socketPath)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		pctx, pcancel := context.WithTimeout(ctx, 200*time.Millisecond)
		ok := cl.Ping(pctx)
		pcancel()
		if ok {
			return s, nil
		}
		time.Sleep(25 * time.Millisecond)
	}

	s.Close()
	return nil, errors.New("timed out starting offline demo server")
}

// SocketPath returns the temporary Unix socket path served by the demo server.
func (s *Server) SocketPath() string {
	return s.socketPath
}

// Close shuts down the demo RPC server, closes SQLite, and removes all temp files.
func (s *Server) Close() {
	if s.cancel != nil {
		s.cancel()
	}
	if s.done != nil {
		select {
		case <-s.done:
		case <-time.After(2 * time.Second):
		}
	}
	if s.store != nil {
		_ = s.store.Close()
	}
	if s.dir != "" {
		_ = os.RemoveAll(s.dir)
	}
}

func demoTS(now time.Time, offset time.Duration, seq int) string {
	sec := now.Add(-offset).Unix()
	return fmt.Sprintf("%d.%06d", sec, seq)
}

func seedDemoWorkspace(st *store.Store) error {
	now := time.Now()

	if err := st.UpsertWorkspace(store.Workspace{
		TeamID:    demoTeamID,
		Name:      demoTeamName,
		Domain:    "acme-eng",
		UserID:    demoSelfID,
		UserName:  demoSelfName,
		UpdatedAt: now.Unix(),
	}); err != nil {
		return err
	}

	if err := st.UpsertUsers([]store.User{
		{TeamID: demoTeamID, ID: "U01ALEX", Name: "alex", RealName: "Alex Rivera", DisplayName: "Alex", Title: "Staff Engineer", AvatarURL: "https://demo.slack-rex.local/avatars/alex.png"},
		{TeamID: demoTeamID, ID: "U01MAYA", Name: "maya", RealName: "Maya Lin", DisplayName: "Maya Lin", Title: "Infrastructure Lead", StatusEmoji: ":rocket:", StatusText: "Shipping v0.6", AvatarURL: "https://demo.slack-rex.local/avatars/maya.png"},
		{TeamID: demoTeamID, ID: "U01SAM", Name: "sam", RealName: "Sam Patel", DisplayName: "Sam", Title: "Systems Engineer", AvatarURL: "https://demo.slack-rex.local/avatars/sam.png"},
		{TeamID: demoTeamID, ID: "U01ELENA", Name: "elena", RealName: "Elena Novak", DisplayName: "Elena", Title: "Design Lead", AvatarURL: "https://demo.slack-rex.local/avatars/elena.png"},
		{TeamID: demoTeamID, ID: "U01BOT", Name: "deploy-bot", RealName: "Deploy Bot", DisplayName: "Deploy Bot", IsBot: true, AvatarURL: "https://demo.slack-rex.local/avatars/bot.png"},
	}); err != nil {
		return err
	}

	tsDep1 := demoTS(now, 42*time.Minute, 100)
	tsDep2 := demoTS(now, 18*time.Minute, 200)
	tsDep3 := demoTS(now, 6*time.Minute, 300)
	tsDepReply1 := demoTS(now, 5*time.Minute, 310)
	tsDepReply2 := demoTS(now, 3*time.Minute, 320)

	tsInc1 := demoTS(now, 24*time.Minute, 400)
	tsInc2 := demoTS(now, 11*time.Minute, 410)

	tsEng1 := demoTS(now, 55*time.Minute, 500)
	tsEng2 := demoTS(now, 31*time.Minute, 510)
	tsEng3 := demoTS(now, 9*time.Minute, 520)

	tsMaya1 := demoTS(now, 14*time.Minute, 600)
	tsMaya2 := demoTS(now, 4*time.Minute, 610)

	tsSam1 := demoTS(now, 2*time.Hour, 700)
	tsDes1 := demoTS(now, 3*time.Hour, 800)
	tsGen1 := demoTS(now, 5*time.Hour, 900)

	if err := st.UpsertChannels([]store.Channel{
		{TeamID: demoTeamID, ID: "C01DEPLOY", Name: "deployments", Kind: "channel", IsMember: true, Topic: "Production rollouts, release checksums & latency dashboards", LatestTS: tsDep3, UnreadCount: 2, MentionCount: 1},
		{TeamID: demoTeamID, ID: "C01INCIDENTS", Name: "incidents", Kind: "channel", IsMember: true, Topic: "Live alerts & postmortems — zero-downtime target", LatestTS: tsInc2, UnreadCount: 1, MentionCount: 1},
		{TeamID: demoTeamID, ID: "C01ENG", Name: "engineering", Kind: "channel", IsMember: true, Topic: "Architecture, Go perf, SQLite FTS5 & terminal tooling", LatestTS: tsEng3, UnreadCount: 2, MentionCount: 0},
		{TeamID: demoTeamID, ID: "D01MAYA", Name: "maya", Kind: "dm", IsMember: true, DMUserID: "U01MAYA", LatestTS: tsMaya2, UnreadCount: 1, MentionCount: 0},
		{TeamID: demoTeamID, ID: "D01SAM", Name: "sam", Kind: "dm", IsMember: true, DMUserID: "U01SAM", LatestTS: tsSam1, UnreadCount: 0, MentionCount: 0},
		{TeamID: demoTeamID, ID: "C01DESIGN", Name: "design", Kind: "channel", IsMember: true, Topic: "TUI themes, layout polish & typography", LatestTS: tsDes1, UnreadCount: 0, MentionCount: 0},
		{TeamID: demoTeamID, ID: "C01GENERAL", Name: "general", Kind: "channel", IsMember: true, Topic: "Company updates & demos", LatestTS: tsGen1, UnreadCount: 0, MentionCount: 0},
	}); err != nil {
		return err
	}

	if err := st.ReplaceSections(demoTeamID, demoSelfID, []store.Section{
		{ID: "S1", Type: "standard", Name: "Release crew", Emoji: "rocket", ChannelIDs: []string{"C01DEPLOY", "C01INCIDENTS"}, Sort: "alphabetical", Filter: "all"},
		{ID: "S2", Type: "standard", Name: "Product studio", Emoji: "bulb", ChannelIDs: []string{"C01DESIGN", "C01ENG"}, Sort: "alphabetical", Filter: "all"},
	}); err != nil {
		return err
	}

	messages := []store.Message{
		// #deployments — PR card + live inline latency chart + thread replies
		{
			TeamID: demoTeamID, ChannelID: "C01DEPLOY", TS: tsDep1, UserID: "U01BOT", Username: "GitHub",
			Text: "Merged release PR into `main` — signed binary artifacts published.",
			Attachments: []store.Attachment{
				{
					Color:      "good",
					AuthorName: "kvkenyon/slack-rex",
					AuthorLink: "https://github.com/kvkenyon/slack-rex",
					Title:      "PR #46: release v0.6.0 — signed updates, agent.sock policy & offline demo mode",
					TitleLink:  "https://github.com/kvkenyon/slack-rex/releases",
					Text:       "All 8 CI checks passed (`macos-latest`, `ubuntu-latest`, 4-target cross-compile). Ed25519 signature verified in `checksums.txt.sig`.",
					Fields: []store.AttachmentField{
						{Title: "Status", Value: "✓ Deployed to prod", Short: true},
						{Title: "Binary RAM", Value: "38 MB (vs 1.5 GB Electron)", Short: true},
					},
					Footer: "GitHub Actions · Ed25519 Signed",
				},
			},
			Reactions: []store.Reaction{{Name: "rocket", Count: 4, Users: []string{"U01MAYA", "U01SAM", "U01ELENA", "U01ALEX"}}, {Name: "white_check_mark", Count: 3, Users: []string{"U01MAYA", "U01SAM", "U01ELENA"}}},
		},
		{
			TeamID: demoTeamID, ChannelID: "C01DEPLOY", TS: tsDep2, UserID: "U01MAYA",
			Text: "Look at the p99 latency drop right after switching the search index to pure-Go SQLite FTS5 :chart_with_downwards_trend:\nPress `v` on this message to zoom fullscreen!",
			Files: []store.FileAttachment{
				{
					ID:                 "F01CHART1",
					Name:               "deploy-latency.png",
					Title:              "p99 Latency: 412ms -> 18ms (-95%)",
					Mimetype:           "image/png",
					Filetype:           "png",
					Size:               14820,
					OriginalW:          640,
					OriginalH:          280,
					URLPrivate:         "https://demo.slack-rex.local/files/deploy-latency.png",
					URLPrivateDownload: "https://demo.slack-rex.local/files/deploy-latency.png",
					Thumb720:           "https://demo.slack-rex.local/files/deploy-latency.png",
				},
			},
			Reactions: []store.Reaction{{Name: "fire", Count: 5, Users: []string{"U01MAYA", "U01SAM", "U01ELENA", "U01ALEX"}}, {Name: "eyes", Count: 2, Users: []string{"U01MAYA", "U01SAM"}}},
		},
		{
			TeamID: demoTeamID, ChannelID: "C01DEPLOY", TS: tsDep3, UserID: "U01SAM",
			Text:        "<@U01ALEX> canary looks rock solid — zero race warnings and memory stayed flat at 38 MB. Ready to announce in <#C01GENERAL|general>?",
			ReplyCount:  2,
			LatestReply: tsDepReply2,
			Reactions:   []store.Reaction{{Name: "thumbsup", Count: 2, Users: []string{"U01MAYA", "U01SAM"}}},
		},
		{
			TeamID: demoTeamID, ChannelID: "C01DEPLOY", TS: tsDepReply1, ThreadTS: tsDep3, UserID: "U01ALEX",
			Text: "Awesome, checking the Ed25519 signature on `checksums.txt.sig` now!",
		},
		{
			TeamID: demoTeamID, ChannelID: "C01DEPLOY", TS: tsDepReply2, ThreadTS: tsDep3, UserID: "U01MAYA",
			Text: "Verified on macOS arm64 + Linux amd64 — `slack-rex update --force` swapped cleanly in 1.2s :tada:",
		},

		// #incidents — Sentry-style danger card + @mention
		{
			TeamID: demoTeamID, ChannelID: "C01INCIDENTS", TS: tsInc1, UserID: "U01BOT", Username: "Sentry",
			Text: "Alert resolved automatically after connection pool fix.",
			Attachments: []store.Attachment{
				{
					Color:     "danger",
					Title:     "INC-402: SQLite reader contention during bulk semantic indexing",
					TitleLink: "https://github.com/kvkenyon/slack-rex",
					Text:      "Pre-resolving channel filters before opening cursor eliminated single-connection stalls.",
					Fields: []store.AttachmentField{
						{Title: "Severity", Value: "P1 → Resolved", Short: true},
						{Title: "Duration", Value: "4m 12s", Short: true},
					},
					Footer: "Acme Monitoring",
				},
			},
		},
		{
			TeamID: demoTeamID, ChannelID: "C01INCIDENTS", TS: tsInc2, UserID: "U01MAYA",
			Text: "<@U01ALEX> added a regression test covering 200+ filtered messages so this can never regress. Can you give the postmortem a quick glance?",
		},

		// #engineering — code block + rich mrkdwn
		{
			TeamID: demoTeamID, ChannelID: "C01ENG", TS: tsEng1, UserID: "U01SAM",
			Text: "Just switched my daily driver off Electron Slack — reclaimed *1.4 GB of RAM* immediately and local FTS5 search (`in:#deployments latency`) returns in `< 5ms`.",
		},
		{
			TeamID: demoTeamID, ChannelID: "C01ENG", TS: tsEng2, UserID: "U01ELENA",
			Text:      "Love that MCP connects to `agent.sock` by default so agents can only read & stage drafts:\n```sh\nslack-rex mcp          # read + draft-only over agent.sock\nslack-rex triage       # P0..P3 missed message queue\n```",
			Reactions: []store.Reaction{{Name: "sparkles", Count: 3, Users: []string{"U01MAYA", "U01SAM", "U01ELENA"}}},
		},
		{
			TeamID: demoTeamID, ChannelID: "C01ENG", TS: tsEng3, UserID: "U01MAYA",
			Text: "Try pressing `T` for Priority Triage, `Z` for Zen Mode, `/` for Search, or `A` for Agent Handoff!",
		},

		// @maya DM — active DM + pre-staged Agent draft!
		{
			TeamID: demoTeamID, ChannelID: "D01MAYA", TS: tsMaya1, UserID: "U01MAYA",
			Text: "Hey! Did you get a chance to check the Keychain isolation fix for `SLACK_REX_HOME` before we cut the release?",
		},
		{
			TeamID: demoTeamID, ChannelID: "D01MAYA", TS: tsMaya2, UserID: "U01MAYA",
			Text: "Also feel free to use the agent draft I staged — just hit Enter when ready :slightly_smiling_face:",
		},

		// @sam DM, #design, #general
		{
			TeamID: demoTeamID, ChannelID: "D01SAM", TS: tsSam1, UserID: "U01SAM",
			Text: "Trackpad momentum scrolling in Bubble Tea v2 feels buttery smooth in Ghostty and Rex.",
		},
		{
			TeamID: demoTeamID, ChannelID: "C01DESIGN", TS: tsDes1, UserID: "U01ELENA",
			Text: "Updated the Tokyo Night palette and compact thread drawer borders — check out the contrast on attachment stripes!",
		},
		{
			TeamID: demoTeamID, ChannelID: "C01GENERAL", TS: tsGen1, UserID: "U01ALEX",
			Text: "Welcome to `slack-rex --demo`! Everything here runs 100% locally offline — try sending a message, pressing `T` (Triage), `Z` (Zen), `/` (Search), `Ctrl+K` (Quick Switcher), or `,` (Settings).",
		},
	}

	for _, m := range messages {
		if err := st.UpsertMessage(m); err != nil {
			return err
		}
	}

	// Seed an unread subscribed thread so the Unreads feed & Triage show threaded replies too.
	_ = st.IncrementUnreadThread(demoTeamID, "C01DEPLOY", tsDep3, tsDepReply2, "Verified on macOS arm64 + Linux amd64 — slack-rex update --force swapped cleanly in 1.2s", false)

	// Pre-stage an AI Agent draft in @maya's DM so the human-in-the-loop draft banner is immediately visible.
	_, _ = st.UpsertDraft(store.Draft{
		TeamID:    demoTeamID,
		ChannelID: "D01MAYA",
		Text:      "Yep! Verified isolated Keychain service names per SLACK_REX_HOME + stdin writes via security -i, and all 8 CI checks are green.",
		Source:    "agent",
	})

	return nil
}

func (s *Server) handleRPC(_ context.Context, method string, raw json.RawMessage) (any, error) {
	switch method {
	case "status":
		s.mu.RLock()
		zenUntil := s.cfg.ZenUntil
		zenActive := s.cfg.IsZenActive(time.Now())
		s.mu.RUnlock()
		inbox, _ := s.store.Inbox("", false)
		unread, mentions := 0, 0
		for _, it := range inbox {
			unread += it.UnreadCount
			mentions += it.MentionCount
		}
		return rpc.StatusResult{
			PID:     os.Getpid(),
			Version: version.Version + "-demo",
			Workspaces: []rpc.WorkspaceStatus{
				{TeamID: demoTeamID, TeamName: demoTeamName, UserID: demoSelfID, Connected: true},
			},
			Unread:    unread,
			Mentions:  mentions,
			ZenActive: zenActive,
			ZenUntil:  zenUntil,
		}, nil

	case "sections":
		var p rpc.SectionsParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		layouts := map[string]rpc.SectionLayout{}
		if p.TeamID == "" || p.TeamID == demoTeamID {
			sections, err := s.store.Sections(demoTeamID, demoSelfID)
			if err != nil {
				return nil, err
			}
			layouts[demoTeamID] = rpc.SectionLayout{Editable: true, Sections: sections}
		}
		return layouts, nil
	case "section_edit":
		var p rpc.SectionEditParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		return s.editSection(p)
	case "workspaces":
		return s.store.ListWorkspaces()

	case "inbox":
		var p rpc.InboxParams
		_ = json.Unmarshal(raw, &p)
		return s.store.Inbox(p.TeamID, p.IncludeMuted)

	case "triage":
		var p rpc.TriageParams
		_ = json.Unmarshal(raw, &p)
		return s.store.Triage(p.TeamID)

	case "channels":
		var p rpc.ChannelsParams
		_ = json.Unmarshal(raw, &p)
		return s.store.ListChannels(p.TeamID)

	case "users":
		var p rpc.UsersParams
		_ = json.Unmarshal(raw, &p)
		return s.store.ListUsers(p.TeamID)

	case "emojis":
		var p rpc.UsersParams
		_ = json.Unmarshal(raw, &p)
		return s.store.ListEmojis(p.TeamID)

	case "presence":
		s.mu.RLock()
		out := make(map[string]string, len(s.presence))
		for k, v := range s.presence {
			out[k] = v
		}
		s.mu.RUnlock()
		return out, nil

	case "unread_threads":
		var p rpc.InboxParams
		_ = json.Unmarshal(raw, &p)
		return s.store.ListUnreadThreads(p.TeamID, p.IncludeMuted)

	case "cached_messages":
		var p rpc.MessagesParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		if p.TeamID == "" || p.Channel == "" {
			return nil, fmt.Errorf("channel preview requires workspace and channel IDs")
		}
		return s.store.ListMessages(p.TeamID, p.Channel, 60)

	case "messages":
		var p rpc.MessagesParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		ch, err := s.store.ResolveChannel(p.TeamID, p.Channel)
		if err != nil {
			return nil, err
		}
		limit := p.Limit
		if limit <= 0 {
			limit = 50
		}
		msgs, err := s.store.ListMessages(ch.TeamID, ch.ID, limit)
		if err != nil {
			return nil, err
		}
		return rpc.MessagesResult{Channel: ch, Messages: msgs}, nil

	case "messages_before":
		var p rpc.MessagesBeforeParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		ch, err := s.store.ResolveChannel(p.TeamID, p.Channel)
		if err != nil {
			return nil, err
		}
		limit := p.Limit
		if limit <= 0 {
			limit = 50
		}
		msgs, err := s.store.ListMessagesBefore(ch.TeamID, ch.ID, p.Before, "", limit)
		if err != nil {
			return nil, err
		}
		return rpc.MessagesBeforeResult{Channel: ch, Messages: msgs, HasMore: len(msgs) == limit}, nil

	case "thread":
		var p rpc.ThreadParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		ch, err := s.store.ResolveChannel(p.TeamID, p.Channel)
		if err != nil {
			return nil, err
		}
		msgs, err := s.store.ListThreadReplies(ch.TeamID, ch.ID, p.ThreadTS, 200)
		if err != nil {
			return nil, err
		}
		return rpc.MessagesResult{Channel: ch, Messages: msgs}, nil

	case "send":
		var p rpc.SendParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		ch, err := s.store.ResolveChannelExact(p.TeamID, p.Channel)
		if err != nil {
			return nil, err
		}
		ts := fmt.Sprintf("%d.%06d", time.Now().Unix(), time.Now().Nanosecond()/1000)
		msg := store.Message{
			TeamID:     ch.TeamID,
			ChannelID:  ch.ID,
			TS:         ts,
			ThreadTS:   p.ThreadTS,
			UserID:     demoSelfID,
			AuthorName: "Alex",
			AvatarURL:  "https://demo.slack-rex.local/avatars/alex.png",
			Text:       p.Text,
			CreatedAt:  time.Now().Unix(),
		}
		if p.Broadcast && p.ThreadTS != "" {
			msg.Subtype = "thread_broadcast"
		}
		if err := s.store.UpsertMessage(msg); err != nil {
			return nil, err
		}
		if p.ThreadTS != "" {
			_ = s.store.BumpThreadReply(ch.TeamID, ch.ID, p.ThreadTS, ts)
			_ = s.store.MarkThreadRead(ch.TeamID, ch.ID, p.ThreadTS, ts)
		} else {
			_ = s.store.MarkChannelRead(ch.TeamID, ch.ID, ts)
		}
		_ = s.store.DeleteDraft(ch.TeamID, ch.ID, p.ThreadTS)
		s.rpcServer.Broadcast(rpc.Event{Type: "message", TeamID: ch.TeamID, ChannelID: ch.ID, TS: ts, Message: &msg})
		s.rpcServer.Broadcast(rpc.Event{Type: "inbox_changed", TeamID: ch.TeamID, ChannelID: ch.ID})
		return msg, nil

	case "edit":
		var p rpc.EditParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		ch, err := s.store.ResolveChannelExact(p.TeamID, p.Channel)
		if err != nil {
			return nil, err
		}
		msgs, _ := s.store.ListMessages(ch.TeamID, ch.ID, 200)
		for _, m := range msgs {
			if m.TS == p.TS {
				m.Text = p.Text
				m.EditedTS = fmt.Sprintf("%d.000000", time.Now().Unix())
				_ = s.store.UpsertMessage(m)
				s.rpcServer.Broadcast(rpc.Event{Type: "message_changed", TeamID: ch.TeamID, ChannelID: ch.ID, TS: p.TS, Message: &m})
				return m, nil
			}
		}
		return map[string]bool{"ok": true}, nil

	case "delete":
		var p rpc.DeleteParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		ch, err := s.store.ResolveChannelExact(p.TeamID, p.Channel)
		if err != nil {
			return nil, err
		}
		_ = s.store.DeleteMessage(ch.TeamID, ch.ID, p.TS)
		s.rpcServer.Broadcast(rpc.Event{Type: "message_deleted", TeamID: ch.TeamID, ChannelID: ch.ID, TS: p.TS})
		return map[string]bool{"ok": true}, nil

	case "permalink":
		var p rpc.PermalinkParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		ch, err := s.store.ResolveChannelExact(p.TeamID, p.Channel)
		if err != nil {
			return nil, err
		}
		link := "https://acme-eng.slack.com/archives/" + ch.ID + "/p" + strings.ReplaceAll(p.TS, ".", "")
		if p.ThreadTS != "" && p.ThreadTS != p.TS {
			link += "?thread_ts=" + p.ThreadTS + "&cid=" + ch.ID
		}
		return link, nil

	case "react":
		var p rpc.ReactParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		ch, err := s.store.ResolveChannelExact(p.TeamID, p.Channel)
		if err != nil {
			return nil, err
		}
		_ = s.store.UpdateReaction(ch.TeamID, ch.ID, p.TS, strings.Trim(p.Emoji, ":"), demoSelfID, !p.Remove)
		s.rpcServer.Broadcast(rpc.Event{Type: "reaction", TeamID: ch.TeamID, ChannelID: ch.ID, TS: p.TS})
		return map[string]bool{"ok": true}, nil

	case "mark_read":
		var p rpc.MarkReadParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		ch, err := s.store.ResolveChannelExact(p.TeamID, p.Channel)
		if err != nil {
			return nil, err
		}
		ts := p.TS
		if ts == "" {
			ts = ch.LatestTS
		}
		_ = s.store.MarkChannelRead(ch.TeamID, ch.ID, ts)
		s.rpcServer.Broadcast(rpc.Event{Type: "inbox_changed", TeamID: ch.TeamID, ChannelID: ch.ID})
		return map[string]bool{"ok": true}, nil

	case "mark_thread_read":
		var p rpc.MarkThreadReadParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		ch, err := s.store.ResolveChannelExact(p.TeamID, p.Channel)
		if err != nil {
			return nil, err
		}
		_ = s.store.MarkThreadRead(ch.TeamID, ch.ID, p.ThreadTS, p.TS)
		s.rpcServer.Broadcast(rpc.Event{Type: "inbox_changed", TeamID: ch.TeamID, ChannelID: ch.ID})
		return map[string]bool{"ok": true}, nil

	case "mute":
		var p rpc.MuteParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		ch, err := s.store.ResolveChannelExact(p.TeamID, p.Channel)
		if err != nil {
			return nil, err
		}
		_ = s.store.SetChannelMuted(ch.TeamID, ch.ID, p.Muted)
		s.rpcServer.Broadcast(rpc.Event{Type: "inbox_changed", TeamID: ch.TeamID, ChannelID: ch.ID})
		return map[string]any{"channel_id": ch.ID, "muted": p.Muted}, nil

	case "search":
		var p rpc.SearchParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		return s.store.SearchLocal(p.TeamID, p.Query, p.Limit)

	case "search_v2":
		var p rpc.SearchParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		hits, err := s.store.SearchLocal(p.TeamID, p.Query, p.Limit)
		if err != nil {
			return nil, err
		}
		return rpc.SearchResult{
			Results:      hits,
			Mode:         "local",
			SemanticNote: "Demo mode uses local SQLite FTS5 search",
		}, nil

	case "download":
		var p rpc.DownloadParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		s.mu.RLock()
		localPath, ok := s.assets[p.URL]
		s.mu.RUnlock()
		if !ok {
			return nil, fmt.Errorf("demo asset not found: %s", p.URL)
		}
		return rpc.DownloadResult{Path: localPath}, nil

	case "upload":
		var p rpc.UploadParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		ch, err := s.store.ResolveChannelExact(p.TeamID, p.Channel)
		if err != nil {
			return nil, err
		}
		ts := fmt.Sprintf("%d.%06d", time.Now().Unix(), time.Now().Nanosecond()/1000)
		name := filepath.Base(p.FilePath)
		text := p.Comment
		if text == "" {
			text = "Uploaded " + name + " (demo)"
		}
		msg := store.Message{
			TeamID: ch.TeamID, ChannelID: ch.ID, TS: ts, ThreadTS: p.ThreadTS,
			UserID: demoSelfID, AuthorName: "Alex", Text: text, CreatedAt: time.Now().Unix(),
		}
		_ = s.store.UpsertMessage(msg)
		s.rpcServer.Broadcast(rpc.Event{Type: "message", TeamID: ch.TeamID, ChannelID: ch.ID, TS: ts, Message: &msg})
		return map[string]string{"file_id": "F_DEMO_UPLOAD"}, nil

	case "draft_list":
		var p rpc.ChannelsParams
		_ = json.Unmarshal(raw, &p)
		return s.store.ListDrafts(p.TeamID)

	case "draft_set":
		var p rpc.DraftSetParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		ch, err := s.store.ResolveChannelExact(p.TeamID, p.Channel)
		if err != nil {
			return nil, err
		}
		dObj, err := s.store.UpsertDraft(store.Draft{
			TeamID: ch.TeamID, ChannelID: ch.ID, ThreadTS: p.ThreadTS, Text: p.Text, Source: p.Source,
		})
		if err != nil {
			return nil, err
		}
		s.rpcServer.Broadcast(rpc.Event{Type: "draft_changed", TeamID: ch.TeamID, ChannelID: ch.ID})
		s.rpcServer.Broadcast(rpc.Event{Type: "inbox_changed", TeamID: ch.TeamID, ChannelID: ch.ID})
		return dObj, nil

	case "draft_delete":
		var p rpc.DraftDeleteParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		ch, err := s.store.ResolveChannelExact(p.TeamID, p.Channel)
		if err != nil {
			return nil, err
		}
		_ = s.store.DeleteDraft(ch.TeamID, ch.ID, p.ThreadTS)
		s.rpcServer.Broadcast(rpc.Event{Type: "draft_changed", TeamID: ch.TeamID, ChannelID: ch.ID})
		s.rpcServer.Broadcast(rpc.Event{Type: "inbox_changed", TeamID: ch.TeamID, ChannelID: ch.ID})
		return map[string]bool{"ok": true}, nil

	case "config_get":
		s.mu.RLock()
		cfgCopy := s.cfg
		s.mu.RUnlock()
		return cfgCopy, nil

	case "config_set":
		var nextCfg config.Config
		if err := json.Unmarshal(raw, &nextCfg); err != nil {
			return nil, err
		}
		if err := config.Validate(nextCfg); err != nil {
			return nil, err
		}
		s.mu.Lock()
		s.cfg = nextCfg
		s.mu.Unlock()
		return nextCfg, nil

	case "zen_set":
		var p rpc.ZenSetParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		var nextUntil int64
		switch {
		case p.Off:
			nextUntil = 0
		case p.Indefinite:
			nextUntil = -1
		case p.Until > 0:
			nextUntil = p.Until
		case p.DurationS > 0:
			nextUntil = time.Now().Add(time.Duration(p.DurationS) * time.Second).Unix()
		}
		s.mu.Lock()
		s.cfg.ZenUntil = nextUntil
		cfgCopy := s.cfg
		s.mu.Unlock()
		s.rpcServer.Broadcast(rpc.Event{Type: "zen_changed"})
		items, _ := s.store.Triage("")
		urgent := 0
		for _, it := range items {
			if it.Tier == "P0" || it.Tier == "P1" {
				urgent++
			}
		}
		return rpc.ZenResult{
			Active: cfgCopy.IsZenActive(time.Now()),
			Until:  cfgCopy.ZenUntil,
			Missed: len(items),
			Urgent: urgent,
		}, nil

	case "navigate":
		var p rpc.NavigateParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		delivered := s.rpcServer.SubscriberCount()
		s.rpcServer.Broadcast(rpc.Event{
			Type: "navigate", TeamID: p.TeamID, ChannelID: p.ChannelID, ThreadTS: p.ThreadTS, TS: p.MessageTS, Triage: p.Triage,
		})
		return rpc.NavigateResult{Delivered: delivered}, nil

	case "sync", "shutdown":
		return map[string]bool{"ok": true}, nil

	default:
		return nil, fmt.Errorf("demo mode: unsupported rpc method %q", method)
	}
}
