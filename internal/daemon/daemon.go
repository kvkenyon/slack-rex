package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kvkenyon/slack-rex/internal/auth"
	"github.com/kvkenyon/slack-rex/internal/config"
	"github.com/kvkenyon/slack-rex/internal/embed"
	"github.com/kvkenyon/slack-rex/internal/notify"
	"github.com/kvkenyon/slack-rex/internal/rpc"
	"github.com/kvkenyon/slack-rex/internal/slack"
	"github.com/kvkenyon/slack-rex/internal/store"
	"github.com/kvkenyon/slack-rex/internal/updater"
	"github.com/kvkenyon/slack-rex/internal/version"
)

// maxAroundMessages caps how far back a jump-to-message request widens the timeline.
const maxAroundMessages = 1000

type workspaceRuntime struct {
	creds               auth.WorkspaceCredentials
	client              *slack.Client
	stream              *slack.Stream
	connected           bool
	sectionMu           sync.Mutex // Serialize Slack section reads and edits. Acquire before d.mu.
	sectionUpdates      chan struct{}
	sectionsFresh       bool
	sectionsUnsupported bool
	authErr             string
	ctx                 context.Context // cancelled when these credentials are removed or replaced
	cancel              context.CancelFunc
}

// retired reports whether the workspace's credentials were removed or replaced, in which case
// late results from it must be ignored.
func (rt *workspaceRuntime) retired() bool { return rt.ctx != nil && rt.ctx.Err() != nil }

type pendingMark struct {
	teamID    string
	channelID string
	ts        string
	timer     *time.Timer
}

// Daemon owns all Slack workspace connections, SQLite cache, and the local RPC servers.
type Daemon struct {
	paths        config.Paths
	cfg          config.Config
	authStore    auth.Store
	store        *store.Store
	rpcServer    *rpc.Server
	agentServers []*rpc.Server
	notifier     *notify.Notifier

	mu            sync.RWMutex
	workspaces    map[string]*workspaceRuntime
	markQueue     map[string]*pendingMark
	missingUsers  map[string]time.Time
	presence      map[string]string // teamID+"/"+userID -> "active" | "away"
	lastUse       time.Time         // last user input reported by a TUI
	presenceWake  chan struct{}
	latestVersion string
	updateURL     string
	embedder      embed.Provider
	embedCfgKey   string
	embedNote     string
	stopFn        context.CancelFunc
	runCtx        context.Context // set by Run
	credsMu       sync.Mutex      // serializes reloadCredentials
}

// New constructs a Daemon ready to Run.
func New(paths config.Paths, cfg config.Config, authStore auth.Store, st *store.Store) *Daemon {
	d := &Daemon{
		paths:        paths,
		cfg:          cfg,
		authStore:    authStore,
		store:        st,
		notifier:     notify.New(3 * time.Second),
		workspaces:   make(map[string]*workspaceRuntime),
		markQueue:    make(map[string]*pendingMark),
		missingUsers: make(map[string]time.Time),
		presence:     make(map[string]string),
		presenceWake: make(chan struct{}, 1),
	}
	d.rpcServer = rpc.NewServer(paths.SocketPath, d.handleRPC)
	for _, mode := range []config.AgentPermissions{
		{}, {AllowSend: true}, {AllowSectionEdits: true}, {AllowSend: true, AllowSectionEdits: true},
	} {
		if path := paths.AgentSocket(mode); path != "" {
			d.agentServers = append(d.agentServers, rpc.NewServer(path, d.agentHandler(mode)))
		}
	}
	return d
}

// Run starts all configured Slack workspace streams and serves the Unix socket RPC until ctx cancels.
func (d *Daemon) Run(ctx context.Context) error {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	d.mu.Lock()
	d.stopFn = cancel
	d.runCtx = runCtx
	d.mu.Unlock()

	if err := d.paths.EnsureDirs(); err != nil {
		return err
	}
	if d.paths.DataDir != "" {
		lock, err := acquireInstanceLock(filepath.Join(d.paths.DataDir, "daemon.lock"))
		if err != nil {
			return err
		}
		defer lock.Release()
	}
	_ = os.WriteFile(d.paths.PIDPath, []byte(strconv.Itoa(os.Getpid())), 0o600)
	defer os.Remove(d.paths.PIDPath)

	teams, err := d.reloadCredentials()
	if err != nil {
		log.Printf("daemon: warning reading credentials: %v", err)
	}

	// Periodic lightweight count reconciliation every 60s in case a WS frame was missed.
	go func() {
		ticker := time.NewTicker(60 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				d.syncAllCounts(runCtx)
			}
		}
	}()

	// Watch timed Zen / Focus Mode expiry so notifications resume and a single summary fires.
	go d.runZenWatcher(runCtx)

	go d.runPresence(runCtx)

	// Periodic GitHub release check (for live update notifications & optional auto-update).
	if os.Getenv("SLACK_REX_NO_UPDATE_CHECK") == "" && !version.IsDev() {
		go d.runUpdateChecker(runCtx)
	}

	// Background semantic search indexer (no-op unless Ollama, OPENAI_API_KEY, or GEMINI_API_KEY is available).
	if os.Getenv("SLACK_REX_NO_EMBED") == "" {
		go d.runEmbeddingIndexer(runCtx)
	}

	// Optional cloud snapshot sync (iCloud Drive, Google Drive, Dropbox, or custom folder).
	if d.cfg.CloudSyncDir != "" {
		snapPath := filepath.Join(d.cfg.CloudSyncDir, "cache-snapshot.db")
		if stats, err := d.store.ImportSnapshot(snapPath); err == nil {
			if stats.Messages > 0 || stats.Drafts > 0 {
				log.Printf("daemon: merged cloud snapshot (%d msgs, %d drafts) from %s", stats.Messages, stats.Drafts, snapPath)
			}
		}
		interval := time.Duration(d.cfg.CloudSyncIntervalM) * time.Minute
		if interval < time.Minute {
			interval = 15 * time.Minute
		}
		go func() {
			ticker := time.NewTicker(interval)
			defer ticker.Stop()
			for {
				select {
				case <-runCtx.Done():
					_ = d.store.SnapshotTo(snapPath)
					return
				case <-ticker.C:
					if err := d.store.SnapshotTo(snapPath); err != nil {
						log.Printf("daemon: cloud snapshot failed: %v", err)
					}
				}
			}
		}()
	}

	for _, server := range d.agentServers {
		go func() {
			if err := server.Serve(runCtx); err != nil && runCtx.Err() == nil {
				log.Printf("daemon: agent socket server stopped: %v", err)
			}
		}()
	}

	log.Printf("slack-rex daemon %s listening on %s (%d workspace(s))", version.Version, d.paths.SocketPath, len(teams))
	return d.rpcServer.Serve(runCtx)
}

func (d *Daemon) runUpdateChecker(ctx context.Context) {
	checkOnce := func() {
		cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		rel, err := updater.CheckLatest(cctx, updater.Options{})
		if err != nil {
			return
		}
		if !version.IsNewer(rel.TagName, version.Version) {
			return
		}
		d.mu.Lock()
		changed := d.latestVersion != rel.TagName
		d.latestVersion = rel.TagName
		d.updateURL = rel.HTMLURL
		autoUpdate := d.cfg.AutoUpdate
		stopFn := d.stopFn
		d.mu.Unlock()

		if changed {
			log.Printf("daemon: new release %s available (%s)", rel.TagName, rel.HTMLURL)
			d.rpcServer.Broadcast(rpc.Event{Type: "update_available"})
		}
		if autoUpdate {
			uctx, ucancel := context.WithTimeout(ctx, 60*time.Second)
			defer ucancel()
			res, err := updater.Apply(uctx, updater.Options{})
			if err != nil {
				log.Printf("daemon: auto-update to %s failed: %v", rel.TagName, err)
				return
			}
			if res.Updated {
				log.Printf("daemon: auto-updated binary to %s (%s); exiting so supervisor restarts daemon", res.LatestVersion, res.BinaryPath)
				if stopFn != nil {
					stopFn()
				}
			}
		}
	}

	select {
	case <-ctx.Done():
		return
	case <-time.After(20 * time.Second):
		checkOnce()
	}

	ticker := time.NewTicker(6 * time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			checkOnce()
		}
	}
}

func (d *Daemon) runZenWatcher(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			d.mu.Lock()
			expired := d.cfg.ZenUntil > 0 && now.Unix() >= d.cfg.ZenUntil
			var cfgCopy config.Config
			if expired {
				d.cfg.ZenUntil = 0
				cfgCopy = d.cfg
			}
			d.mu.Unlock()
			if !expired {
				continue
			}
			if d.paths.ConfigPath != "" {
				_ = config.Save(d.paths.ConfigPath, cfgCopy)
			}
			d.rpcServer.Broadcast(rpc.Event{Type: "zen_changed"})
			d.notifyZenComplete(cfgCopy)
		}
	}
}

func (d *Daemon) notifyZenComplete(cfg config.Config) {
	if d.notifier == nil || !cfg.DesktopNotifications {
		return
	}
	items, _ := d.store.Triage("")
	urgent := 0
	for _, it := range items {
		if it.Tier == "P0" || it.Tier == "P1" {
			urgent++
		}
	}
	subtitle := "Inbox zero — nothing missed"
	body := "Notifications resumed."
	if len(items) > 0 {
		subtitle = fmt.Sprintf("%d missed · %d urgent", len(items), urgent)
		body = "Click to open Priority Triage and blitz through what you missed."
	}
	var clickArgs []string
	if exe, err := os.Executable(); err == nil && exe != "" {
		clickArgs = []string{exe, "jump", "--triage"}
	}
	go d.notifier.NotifyAlert(notify.Alert{
		Key:       "zen-complete",
		Title:     "slack-rex · Zen complete",
		Subtitle:  subtitle,
		Body:      body,
		ClickArgs: clickArgs,
	})
}

// reloadCredentials makes the running workspaces match the credential store and returns the
// team IDs now in use. If the store can't be read, nothing changes.
func (d *Daemon) reloadCredentials() ([]string, error) {
	d.credsMu.Lock()
	defer d.credsMu.Unlock()
	credsList, err := d.authStore.List()
	if err != nil {
		return nil, err
	}
	want := make(map[string]auth.WorkspaceCredentials, len(credsList))
	teams := make([]string, 0, len(credsList))
	for _, c := range credsList {
		want[c.TeamID] = c
		teams = append(teams, c.TeamID)
	}

	d.mu.Lock()
	runCtx := d.runCtx
	for id, rt := range d.workspaces {
		if c, ok := want[id]; ok && c.Token == rt.creds.Token && c.Cookie == rt.creds.Cookie {
			delete(want, id) // unchanged: keep the live connection
			continue
		}
		if rt.cancel != nil {
			rt.cancel()
		}
		delete(d.workspaces, id)
	}
	d.mu.Unlock()
	if runCtx == nil {
		return nil, errors.New("daemon is not running yet")
	}
	for _, c := range want {
		d.startWorkspace(runCtx, c)
	}
	return teams, nil
}

func (d *Daemon) startWorkspace(parent context.Context, creds auth.WorkspaceCredentials) {
	ctx, cancel := context.WithCancel(parent)
	// Standard slack.com/api/ works across workspaces; TeamURL is kept as metadata.
	cl := slack.NewClient(creds.TeamID, creds.Token, creds.Cookie)
	rt := &workspaceRuntime{
		sectionUpdates: make(chan struct{}, 1),
		creds:          creds,
		client:         cl,
		ctx:            ctx,
		cancel:         cancel,
	}
	rt.stream = slack.NewStream(cl, func(ev slack.StreamEvent) {
		if !rt.retired() {
			d.onSlackEvent(ev)
		}
	}, func(syncCtx context.Context) {
		d.syncWorkspace(syncCtx, rt)
	})

	d.mu.Lock()
	d.workspaces[creds.TeamID] = rt
	d.mu.Unlock()

	// Seed workspace record immediately so CLI knows about it even before boot completes.
	_ = d.store.UpsertWorkspace(store.Workspace{
		TeamID:   creds.TeamID,
		Name:     creds.TeamName,
		Domain:   creds.TeamDomain,
		UserID:   creds.UserID,
		UserName: creds.UserName,
	})

	// Directory hydration can outlast the first sidebar reconciliation.
	go d.watchSections(rt, time.Minute)
	go func() {
		d.syncWorkspace(ctx, rt)
		rt.stream.Run(ctx)
	}()
}

func (d *Daemon) syncWorkspace(ctx context.Context, rt *workspaceRuntime) {
	boot, err := rt.client.Boot(ctx)
	if rt.retired() {
		return
	}
	if err != nil {
		if errors.Is(err, slack.ErrAuthExpired) {
			d.setAuthError(rt.creds.TeamID, err.Error())
		} else {
			log.Printf("daemon: boot %s failed: %v", rt.creds.TeamName, err)
		}
		return
	}
	d.clearAuthError(rt.creds.TeamID)
	if boot.Workspace.TeamID != "" {
		_ = d.store.UpsertWorkspace(boot.Workspace)
	}
	if len(boot.Channels) > 0 {
		// Merge any locally muted channels from config.json so mutes never vanish across restarts.
		d.mu.RLock()
		localMuted := make(map[string]bool, len(d.cfg.MutedChannels))
		for _, id := range d.cfg.MutedChannels {
			localMuted[id] = true
		}
		d.mu.RUnlock()
		for i := range boot.Channels {
			if localMuted[boot.Channels[i].ID] {
				boot.Channels[i].IsMuted = true
			}
		}
		_ = d.store.UpsertChannels(boot.Channels)
	}

	// The sidebar can render as soon as conversations are cached. On large
	// workspaces the user directory can take minutes to paginate.
	_ = d.refreshSections(ctx, rt)

	// Hydrate user directory (for DM display names and @mentions).
	if users, err := rt.client.ListUsers(ctx); err == nil && len(users) > 0 {
		_ = d.store.UpsertUsers(users)
	}

	// Hydrate external Slack Connect DM partners not included in users.list.
	var dmUserIDs []string
	for _, ch := range boot.Channels {
		if ch.DMUserID != "" {
			dmUserIDs = append(dmUserIDs, ch.DMUserID)
		}
	}
	if len(dmUserIDs) > 0 {
		d.hydrateMissingUsers(ctx, rt.creds.TeamID, dmUserIDs)
	}

	// Subscribe to real-time WebSocket presence for self, DM partners & workspace users.
	// Self goes first because the subscription is capped.
	subIDs := append([]string{rt.creds.UserID}, dmUserIDs...)
	if cachedUsers, uerr := d.store.ListUsers(rt.creds.TeamID); uerr == nil {
		for _, u := range cachedUsers {
			if !u.IsBot && !u.Deleted {
				subIDs = append(subIDs, u.ID)
			}
		}
	}
	rt.stream.SubscribePresence(subIDs)

	// Hydrate custom workspace emojis & aliases.
	if emojis, err := rt.client.ListEmojis(ctx); err == nil && len(emojis) > 0 {
		_ = d.store.UpsertEmojis(emojis)
	}

	d.syncCounts(ctx, rt)
	d.rpcServer.Broadcast(rpc.Event{Type: "inbox_changed", TeamID: rt.creds.TeamID})
}

func (d *Daemon) syncAllCounts(ctx context.Context) {
	d.mu.RLock()
	rts := make([]*workspaceRuntime, 0, len(d.workspaces))
	for _, rt := range d.workspaces {
		rts = append(rts, rt)
	}
	d.mu.RUnlock()
	for _, rt := range rts {
		d.syncCounts(ctx, rt)
		d.rpcServer.Broadcast(rpc.Event{Type: "inbox_changed", TeamID: rt.creds.TeamID})
	}
}

func (d *Daemon) syncCounts(ctx context.Context, rt *workspaceRuntime) {
	if rt.retired() {
		return
	}
	counts, err := rt.client.ClientCounts(ctx)
	if rt.retired() {
		return
	}
	if err != nil {
		if errors.Is(err, slack.ErrAuthExpired) {
			d.setAuthError(rt.creds.TeamID, err.Error())
		}
		return
	}
	apply := func(list []slack.ChannelCount, isDM bool) {
		for _, cc := range list {
			unread := cc.DMCount
			if unread == 0 && cc.HasUnreads {
				unread = 1
			}
			if cc.MentionCount > unread {
				unread = cc.MentionCount
			}
			// Keep DMs tracked via unread_count; Inbox prioritizes dm kind directly.
			mentions := cc.MentionCount
			_ = d.store.UpdateChannelCounts(rt.creds.TeamID, cc.ID, cc.LastRead, cc.Latest, unread, mentions)
		}
	}
	apply(counts.Channels, false)
	apply(counts.MPIMs, true)
	apply(counts.IMs, true)

	// Sync unread subscribed threads so buried thread replies surface in the unified Unreads feed.
	if threads, terr := rt.client.GetUnreadThreads(ctx); terr != nil {
		log.Printf("sync threads (%s): %v", rt.creds.TeamID, terr)
	} else {
		_ = d.store.ReplaceUnreadThreads(rt.creds.TeamID, threads)
	}
}

func (d *Daemon) setAuthError(teamID, msg string) {
	d.mu.Lock()
	if rt, ok := d.workspaces[teamID]; ok {
		rt.connected = false
		rt.sectionsFresh = false
		rt.authErr = msg
	}
	d.mu.Unlock()
	d.rpcServer.Broadcast(rpc.Event{Type: "auth_error", TeamID: teamID, Error: msg})
}

func (d *Daemon) clearAuthError(teamID string) {
	d.mu.Lock()
	if rt, ok := d.workspaces[teamID]; ok {
		rt.authErr = ""
	}
	d.mu.Unlock()
}

func (d *Daemon) onSlackEvent(ev slack.StreamEvent) {
	switch ev.Type {
	case "sections_changed":
		d.mu.RLock()
		if rt := d.workspaces[ev.TeamID]; rt != nil {
			// One pending refresh covers any burst of membership changes.
			select {
			case rt.sectionUpdates <- struct{}{}:
			default:
			}
		}
		d.mu.RUnlock()
	case "connected", "disconnected":
		d.mu.Lock()
		if rt, ok := d.workspaces[ev.TeamID]; ok {
			rt.connected = ev.Type == "connected"
			if rt.connected {
				rt.authErr = ""
			}
		}
		d.mu.Unlock()
		d.wakePresence()
		d.rpcServer.Broadcast(rpc.Event{Type: ev.Type, TeamID: ev.TeamID})
		d.rpcServer.Broadcast(rpc.Event{Type: "sections_changed", TeamID: ev.TeamID})

	case "auth_error":
		d.setAuthError(ev.TeamID, ev.Error)

	case "message":
		if ev.Message == nil {
			return
		}
		_ = d.store.UpsertMessage(*ev.Message)
		if ids := collectUserIDsFromMessages([]store.Message{*ev.Message}); len(ids) > 0 {
			teamID, chID, msgTS := ev.TeamID, ev.ChannelID, ev.TS
			go func() {
				hctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				if d.hydrateMissingUsers(hctx, teamID, ids) {
					d.rpcServer.Broadcast(rpc.Event{Type: "message_changed", TeamID: teamID, ChannelID: chID, TS: msgTS})
				}
			}()
		}

		selfID := d.selfUserID(ev.TeamID)
		isThreadOnly := ev.Message.ThreadTS != "" && ev.Message.ThreadTS != ev.TS && ev.Message.Subtype != "thread_broadcast"
		if isThreadOnly {
			_ = d.store.BumpThreadReply(ev.TeamID, ev.ChannelID, ev.Message.ThreadTS, ev.TS)
		}
		if ev.UserID != "" && ev.UserID != selfID {
			isMention := containsMention(ev.Message.Text, selfID)
			threadParticipates := false
			if isThreadOnly {
				// Thread-only replies do not mark the parent channel unread — track them as unread threads instead.
				threadParticipates = isMention || d.store.UserParticipatesInThread(ev.TeamID, ev.ChannelID, ev.Message.ThreadTS, selfID)
				if threadParticipates {
					_ = d.store.IncrementUnreadThread(ev.TeamID, ev.ChannelID, ev.Message.ThreadTS, ev.TS, ev.Message.Text, isMention)
					d.rpcServer.Broadcast(rpc.Event{Type: "inbox_changed", TeamID: ev.TeamID, ChannelID: ev.ChannelID})
				}
			} else {
				_ = d.store.IncrementUnread(ev.TeamID, ev.ChannelID, ev.TS, isMention)
				d.rpcServer.Broadcast(rpc.Event{Type: "inbox_changed", TeamID: ev.TeamID, ChannelID: ev.ChannelID})
			}
			d.maybeDesktopNotify(ev, isThreadOnly, threadParticipates, isMention)
		}
		d.rpcServer.Broadcast(rpc.Event{
			Type:      "message",
			TeamID:    ev.TeamID,
			ChannelID: ev.ChannelID,
			TS:        ev.TS,
			UserID:    ev.UserID,
			Message:   ev.Message,
		})

	case "message_changed":
		if ev.Message != nil {
			_ = d.store.UpsertMessage(*ev.Message)
			d.rpcServer.Broadcast(rpc.Event{
				Type:      "message_changed",
				TeamID:    ev.TeamID,
				ChannelID: ev.ChannelID,
				TS:        ev.TS,
				Message:   ev.Message,
			})
		}

	case "message_deleted":
		_ = d.store.DeleteMessage(ev.TeamID, ev.ChannelID, ev.TS)
		d.rpcServer.Broadcast(rpc.Event{
			Type:      "message_deleted",
			TeamID:    ev.TeamID,
			ChannelID: ev.ChannelID,
			TS:        ev.TS,
		})

	case "reaction_added", "reaction_removed":
		_ = d.store.UpdateReaction(ev.TeamID, ev.ChannelID, ev.TS, ev.Emoji, ev.UserID, ev.Type == "reaction_added")
		d.rpcServer.Broadcast(rpc.Event{
			Type:      "reaction",
			TeamID:    ev.TeamID,
			ChannelID: ev.ChannelID,
			TS:        ev.TS,
			UserID:    ev.UserID,
		})

	case "marked":
		_ = d.store.MarkChannelRead(ev.TeamID, ev.ChannelID, ev.TS)
		d.rpcServer.Broadcast(rpc.Event{Type: "inbox_changed", TeamID: ev.TeamID, ChannelID: ev.ChannelID})

	case "thread_marked":
		_ = d.store.MarkThreadRead(ev.TeamID, ev.ChannelID, ev.ThreadTS, ev.TS)
		d.rpcServer.Broadcast(rpc.Event{Type: "inbox_changed", TeamID: ev.TeamID, ChannelID: ev.ChannelID})

	case "typing":
		d.rpcServer.Broadcast(rpc.Event{
			Type:      "typing",
			TeamID:    ev.TeamID,
			ChannelID: ev.ChannelID,
			UserID:    ev.UserID,
		})

	case "presence_change":
		changed := false
		d.mu.Lock()
		for _, uid := range ev.Users {
			key := ev.TeamID + "/" + uid
			if d.presence[key] != ev.Presence {
				d.presence[key] = ev.Presence
				changed = true
			}
		}
		d.mu.Unlock()
		if changed {
			d.rpcServer.Broadcast(rpc.Event{
				Type:   "presence_changed",
				TeamID: ev.TeamID,
			})
		}
	}
}

func (d *Daemon) maybeDesktopNotify(ev slack.StreamEvent, isThreadOnly, threadParticipates, isMention bool) {
	if d.notifier == nil || ev.Message == nil {
		return
	}
	d.mu.RLock()
	cfg := d.cfg
	d.mu.RUnlock()
	if !cfg.DesktopNotifications || cfg.IsZenActive(time.Now()) {
		return
	}
	ch, err := d.store.ResolveChannel(ev.TeamID, ev.ChannelID)
	if err != nil || ch.IsMuted {
		return
	}
	isDM := ch.Kind == "dm" || ch.Kind == "mpim"
	shouldNotify := false
	switch {
	case isMention && cfg.NotifyMentions:
		shouldNotify = true
	case isDM && cfg.NotifyDMs:
		shouldNotify = true
	case isThreadOnly && threadParticipates && cfg.NotifyThreads:
		shouldNotify = true
	}
	if !shouldNotify {
		return
	}

	author := ev.Message.Username
	if author == "" && ev.UserID != "" {
		if users, uerr := d.store.ListUsers(ev.TeamID); uerr == nil {
			for _, u := range users {
				if u.ID == ev.UserID {
					author = u.BestName()
					break
				}
			}
		}
	}
	if author == "" {
		author = "Slack"
	}

	title := "slack-rex · " + author
	subtitle := ch.DisplayName
	if isThreadOnly {
		subtitle += " (thread)"
	}
	body := strings.TrimSpace(ev.Message.Text)
	if body == "" && len(ev.Message.Files) > 0 {
		body = "Sent " + ev.Message.Files[0].Name
	}
	key := ev.TeamID + "/" + ev.ChannelID
	var clickArgs []string
	if exe, err := os.Executable(); err == nil && exe != "" {
		clickArgs = []string{exe, "jump", "--team", ev.TeamID, "--channel", ev.ChannelID}
		if isThreadOnly && ev.Message.ThreadTS != "" {
			clickArgs = append(clickArgs, "--thread", ev.Message.ThreadTS)
		}
		if ev.TS != "" {
			clickArgs = append(clickArgs, "--ts", ev.TS)
		}
	}
	go d.notifier.NotifyAlert(notify.Alert{
		Key:       key,
		Title:     title,
		Subtitle:  subtitle,
		Body:      body,
		ClickArgs: clickArgs,
	})
}

func (d *Daemon) selfUserID(teamID string) string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if rt, ok := d.workspaces[teamID]; ok {
		return rt.creds.UserID
	}
	return ""
}

func containsMention(text, selfUserID string) bool {
	if selfUserID != "" && strings.Contains(text, "<@"+selfUserID+">") {
		return true
	}
	if strings.Contains(text, "<!here>") || strings.Contains(text, "<!channel>") || strings.Contains(text, "<!everyone>") {
		return true
	}
	return false
}

var (
	reMentionUserID = regexp.MustCompile(`<@([UW][A-Z0-9]+)(?:\|[^>]+)?>`)
	reBlockUserID   = regexp.MustCompile(`"user_id"\s*:\s*"([UW][A-Z0-9]+)"`)
)

func isSlackUserID(id string) bool {
	if len(id) < 4 {
		return false
	}
	if id[0] != 'U' && id[0] != 'W' {
		return false
	}
	for i := 1; i < len(id); i++ {
		c := id[i]
		if !((c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
}

func collectUserIDsFromMessages(msgs []store.Message) []string {
	var ids []string
	seen := make(map[string]bool)
	add := func(id string) {
		if isSlackUserID(id) && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	for _, m := range msgs {
		add(m.UserID)
		for _, sub := range reMentionUserID.FindAllStringSubmatch(m.Text, -1) {
			if len(sub) > 1 {
				add(sub[1])
			}
		}
		for _, b := range m.Blocks {
			for _, sub := range reBlockUserID.FindAllStringSubmatch(string(b), -1) {
				if len(sub) > 1 {
					add(sub[1])
				}
			}
		}
	}
	return ids
}

// hydrateMissingUsers fetches any user IDs (e.g. Slack Connect external users) missing from
// the local users table via Slack's users.info API, caching them in SQLite.
func (d *Daemon) hydrateMissingUsers(ctx context.Context, teamID string, rawIDs []string) bool {
	if teamID == "" || len(rawIDs) == 0 {
		return false
	}
	missing, err := d.store.MissingUserIDs(teamID, rawIDs)
	if err != nil || len(missing) == 0 {
		return false
	}
	rt, err := d.getRuntime(teamID)
	if err != nil {
		return false
	}

	now := time.Now()
	d.mu.RLock()
	var toFetch []string
	for _, uid := range missing {
		if !isSlackUserID(uid) {
			continue
		}
		key := teamID + "/" + uid
		if exp, ok := d.missingUsers[key]; ok && now.Before(exp) {
			continue
		}
		toFetch = append(toFetch, uid)
		if len(toFetch) >= 15 {
			break
		}
	}
	d.mu.RUnlock()
	if len(toFetch) == 0 {
		return false
	}

	var resolved []store.User
	for _, uid := range toFetch {
		uctx, cancel := context.WithTimeout(ctx, 6*time.Second)
		u, uerr := rt.client.GetUserInfo(uctx, uid)
		cancel()
		if uerr != nil {
			if errors.Is(uerr, slack.ErrAuthExpired) {
				break
			}
			d.mu.Lock()
			d.missingUsers[teamID+"/"+uid] = time.Now().Add(30 * time.Minute)
			d.mu.Unlock()
			continue
		}
		resolved = append(resolved, u)
	}
	if len(resolved) == 0 {
		return false
	}
	if err := d.store.UpsertUsers(resolved); err != nil {
		return false
	}
	d.rpcServer.Broadcast(rpc.Event{Type: "users_changed", TeamID: teamID})
	return true
}

func (d *Daemon) getRuntime(teamID string) (*workspaceRuntime, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if teamID != "" {
		rt, ok := d.workspaces[teamID]
		if !ok {
			return nil, fmt.Errorf("workspace %q not connected", teamID)
		}
		return rt, nil
	}
	if d.cfg.DefaultTeamID != "" {
		if rt, ok := d.workspaces[d.cfg.DefaultTeamID]; ok {
			return rt, nil
		}
	}
	for _, rt := range d.workspaces {
		return rt, nil
	}
	return nil, errors.New("no Slack workspaces configured; run `slack-rex auth` first")
}

// agentAllowedMethods defines the daemon-enforced policy for agent.sock:
// read-only inspection, local draft staging, navigation, and read-cursor updates.
// Direct sends, edits, deletes, reactions, file uploads/downloads, config mutation,
// cloud sync, and shutdown are strictly rejected on the agent socket.
var agentAllowedMethods = map[string]bool{
	"status":           true,
	"workspaces":       true,
	"inbox":            true,
	"triage":           true,
	"channels":         true,
	"sections":         true,
	"users":            true,
	"emojis":           true,
	"presence":         true,
	"messages":         true,
	"thread":           true,
	"unread_threads":   true,
	"search":           true,
	"search_v2":        true,
	"config_get":       true,
	"navigate":         true,
	"draft_list":       true,
	"draft_set":        true,
	"draft_delete":     true,
	"mark_read":        true,
	"mark_thread_read": true,
}

func (d *Daemon) agentHandler(mode config.AgentPermissions) rpc.Handler {
	return func(ctx context.Context, method string, raw json.RawMessage) (any, error) {
		canSend := mode.AllowSend && (method == "send" || method == "react")
		canEdit := mode.AllowSectionEdits && method == "section_edit"
		if canSend || canEdit {
			return d.handleRPC(context.WithValue(ctx, agentCallKey{}, true), method, raw)
		}
		return d.handleAgentRPC(ctx, method, raw)
	}
}

func (d *Daemon) handleAgentRPC(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	if !agentAllowedMethods[method] {
		return nil, fmt.Errorf("method %q is not permitted on this agent socket", method)
	}
	if method == "draft_set" {
		// The caller's word isn't enough: everything staged over this socket is an agent draft.
		var p rpc.DraftSetParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		p.Source = "agent"
		var err error
		if raw, err = json.Marshal(p); err != nil {
			return nil, err
		}
	}
	return d.handleRPC(context.WithValue(ctx, agentCallKey{}, true), method, raw)
}

// agentCallKey marks a context as serving a request from an agent socket.
type agentCallKey struct{}

func (d *Daemon) deleteCallerDraft(ctx context.Context, teamID, channelID, threadTS string) error {
	if ctx.Value(agentCallKey{}) != nil {
		return d.store.DeleteAgentDraft(teamID, channelID, threadTS)
	}
	return d.store.DeleteDraft(teamID, channelID, threadTS)
}

func resolveAllowedSyncDir(configured, requested, action string) (string, error) {
	configured = strings.TrimSpace(configured)
	if configured == "" {
		return "", errors.New("cloud sync directory is not configured; run `slack-rex cloud setup --icloud|--gdrive|--dir <path>`")
	}
	cfgAbs, err := filepath.Abs(configured)
	if err != nil {
		return "", fmt.Errorf("resolve configured cloud sync dir: %w", err)
	}
	cfgAbs = filepath.Clean(cfgAbs)

	req := strings.TrimSpace(requested)
	if req == "" {
		return cfgAbs, nil
	}
	reqAbs, err := filepath.Abs(req)
	if err != nil {
		return "", fmt.Errorf("resolve requested cloud sync dir: %w", err)
	}
	reqAbs = filepath.Clean(reqAbs)

	if action != "pull" {
		if reqAbs != cfgAbs {
			return "", errors.New("cloud_sync push cannot override configured cloud_sync_dir via RPC")
		}
		return cfgAbs, nil
	}
	rel, err := filepath.Rel(cfgAbs, reqAbs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("cloud_sync pull path must be within configured cloud_sync_dir")
	}
	return reqAbs, nil
}

func (d *Daemon) handleRPC(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	switch method {
	case "status":
		d.mu.RLock()
		ws := make([]rpc.WorkspaceStatus, 0, len(d.workspaces))
		for _, rt := range d.workspaces {
			ws = append(ws, rpc.WorkspaceStatus{
				TeamID:    rt.creds.TeamID,
				TeamName:  rt.creds.TeamName,
				UserID:    rt.creds.UserID,
				Connected: rt.connected,
				AuthError: rt.authErr,
				Presence:  d.presence[rt.creds.TeamID+"/"+rt.creds.UserID],
			})
		}
		latestVer := d.latestVersion
		updateURL := d.updateURL
		zenUntil := d.cfg.ZenUntil
		zenActive := d.cfg.IsZenActive(time.Now())
		d.mu.RUnlock()
		inbox, _ := d.store.Inbox("", false)
		unread, mentions := 0, 0
		for _, it := range inbox {
			unread += it.UnreadCount
			mentions += it.MentionCount
		}
		return rpc.StatusResult{
			PID:           os.Getpid(),
			Version:       version.Version,
			LatestVersion: latestVer,
			UpdateURL:     updateURL,
			Workspaces:    ws,
			Unread:        unread,
			Mentions:      mentions,
			ZenActive:     zenActive,
			ZenUntil:      zenUntil,
		}, nil

	case "shutdown":
		d.mu.RLock()
		stopFn := d.stopFn
		d.mu.RUnlock()
		if stopFn != nil {
			go func() {
				time.Sleep(50 * time.Millisecond)
				stopFn()
			}()
		}
		return map[string]bool{"ok": true}, nil

	case "activity":
		d.noteUse(time.Now())
		return map[string]bool{"ok": true}, nil

	case "navigate":
		var p rpc.NavigateParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		if !p.Triage && strings.TrimSpace(p.ChannelID) == "" {
			return nil, errors.New("channel_id or triage is required")
		}
		teamID, chanID := p.TeamID, p.ChannelID
		if chanID != "" {
			if ch, err := d.store.ResolveChannel(p.TeamID, p.ChannelID); err == nil {
				teamID = ch.TeamID
				chanID = ch.ID
			}
		}
		delivered := d.rpcServer.SubscriberCount()
		d.rpcServer.Broadcast(rpc.Event{
			Type:      "navigate",
			TeamID:    teamID,
			ChannelID: chanID,
			ThreadTS:  p.ThreadTS,
			TS:        p.MessageTS,
			Triage:    p.Triage,
		})
		return rpc.NavigateResult{Delivered: delivered}, nil

	case "triage":
		var p rpc.TriageParams
		_ = json.Unmarshal(raw, &p)
		return d.store.Triage(p.TeamID)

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
		default:
			nextUntil = 0
		}
		d.mu.Lock()
		d.cfg.ZenUntil = nextUntil
		cfgCopy := d.cfg
		d.mu.Unlock()
		if d.paths.ConfigPath != "" {
			_ = config.Save(d.paths.ConfigPath, cfgCopy)
		}
		d.rpcServer.Broadcast(rpc.Event{Type: "zen_changed"})
		triageItems, _ := d.store.Triage("")
		urgent := 0
		for _, it := range triageItems {
			if it.Tier == "P0" || it.Tier == "P1" {
				urgent++
			}
		}
		return rpc.ZenResult{
			Active: cfgCopy.IsZenActive(time.Now()),
			Until:  cfgCopy.ZenUntil,
			Missed: len(triageItems),
			Urgent: urgent,
		}, nil

	case "cloud_sync":
		var p struct {
			Action string `json:"action"` // push | pull
			Dir    string `json:"dir,omitempty"`
		}
		_ = json.Unmarshal(raw, &p)
		d.mu.RLock()
		defaultSyncDir := d.cfg.CloudSyncDir
		d.mu.RUnlock()
		syncDir, err := resolveAllowedSyncDir(defaultSyncDir, p.Dir, p.Action)
		if err != nil {
			return nil, err
		}
		snapPath := filepath.Join(syncDir, "cache-snapshot.db")
		switch p.Action {
		case "pull":
			stats, err := d.store.ImportSnapshot(snapPath)
			if err != nil {
				return nil, err
			}
			d.rpcServer.Broadcast(rpc.Event{Type: "inbox_changed"})
			return map[string]any{"path": snapPath, "imported": stats}, nil
		default:
			if err := d.store.SnapshotTo(snapPath); err != nil {
				return nil, err
			}
			return map[string]any{"path": snapPath, "ok": true}, nil
		}

	case "config_get":
		d.mu.RLock()
		cfgCopy := d.cfg
		d.mu.RUnlock()
		return cfgCopy, nil

	case "config_set":
		// A TUI still running from before an upgrade omits settings it doesn't know. Keep those.
		d.mu.RLock()
		nextCfg := config.Config{PresenceMode: d.cfg.PresenceMode, PresenceIdleM: d.cfg.PresenceIdleM}
		d.mu.RUnlock()
		if err := json.Unmarshal(raw, &nextCfg); err != nil {
			return nil, err
		}
		if nextCfg.MarkReadDebounceS < 0 {
			nextCfg.MarkReadDebounceS = 0
		}
		if nextCfg.CloudSyncIntervalM <= 0 {
			nextCfg.CloudSyncIntervalM = 15
		}
		if err := config.Validate(nextCfg); err != nil {
			return nil, err
		}
		d.mu.Lock()
		// Preserve muted channels list if caller omitted it.
		if nextCfg.MutedChannels == nil {
			nextCfg.MutedChannels = d.cfg.MutedChannels
		}
		d.cfg = nextCfg
		d.mu.Unlock()
		d.wakePresence()
		d.resetEmbedderCache()
		if err := config.Save(d.paths.ConfigPath, nextCfg); err != nil {
			return nil, err
		}
		return nextCfg, nil

	case "workspaces":
		return d.store.ListWorkspaces()

	case "inbox":
		var p rpc.InboxParams
		_ = json.Unmarshal(raw, &p)
		return d.store.Inbox(p.TeamID, p.IncludeMuted)

	case "section_edit":
		var p rpc.SectionEditParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		return d.editSection(ctx, p)

	case "sections":
		var p rpc.SectionsParams
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &p); err != nil {
				return nil, err
			}
		}
		return d.sectionLayouts(p.TeamID)

	case "channels":
		var p rpc.ChannelsParams
		_ = json.Unmarshal(raw, &p)
		return d.store.ListChannels(p.TeamID)

	case "users":
		var p rpc.UsersParams
		_ = json.Unmarshal(raw, &p)
		return d.store.ListUsers(p.TeamID)

	case "emojis":
		var p rpc.UsersParams
		_ = json.Unmarshal(raw, &p)
		return d.store.ListEmojis(p.TeamID)

	case "presence":
		var p rpc.UsersParams
		_ = json.Unmarshal(raw, &p)
		d.mu.RLock()
		out := make(map[string]string, len(d.presence))
		for k, v := range d.presence {
			teamID, uid, ok := strings.Cut(k, "/")
			if !ok {
				continue
			}
			if p.TeamID != "" && teamID != p.TeamID {
				continue
			}
			out[uid] = v
		}
		d.mu.RUnlock()
		return out, nil

	case "cached_messages":
		// A preview uses exact IDs from the sidebar. Do not resolve names,
		// fetch stale history, or hydrate users on this path.
		var p rpc.MessagesParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		if p.TeamID == "" || p.Channel == "" {
			return nil, fmt.Errorf("channel preview requires workspace and channel IDs")
		}
		return d.store.ListMessages(p.TeamID, p.Channel, 60)

	case "messages":
		var p rpc.MessagesParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		ch, err := d.store.ResolveChannel(p.TeamID, p.Channel)
		if err != nil {
			return nil, err
		}
		limit := p.Limit
		if limit <= 0 {
			limit = 50
		}
		msgs, err := d.store.ListMessages(ch.TeamID, ch.ID, limit)
		if err != nil {
			return nil, err
		}
		staleCache := len(msgs) == 0 || (ch.LatestTS != "" && msgs[len(msgs)-1].TS < ch.LatestTS)
		if p.Refresh || staleCache {
			if rt, rerr := d.getRuntime(ch.TeamID); rerr == nil {
				if fetched, ferr := rt.client.ConversationsHistory(ctx, ch.ID, "", limit); ferr == nil {
					for _, m := range fetched {
						_ = d.store.UpsertMessage(m)
					}
					msgs, _ = d.store.ListMessages(ch.TeamID, ch.ID, limit)
				}
			}
		}
		list := func() ([]store.Message, error) { return d.store.ListMessages(ch.TeamID, ch.ID, limit) }
		if p.Around != "" {
			// Jumping to a search hit: make sure the target is cached, then widen
			// the window so it is included.
			if ok, _ := d.store.HasMessage(ch.TeamID, ch.ID, p.Around); !ok {
				if rt, rerr := d.getRuntime(ch.TeamID); rerr == nil {
					if fetched, ferr := rt.client.ConversationsHistoryAt(ctx, ch.ID, p.Around, 20); ferr == nil {
						for _, m := range fetched {
							_ = d.store.UpsertMessage(m)
						}
					}
				}
			}
			list = func() ([]store.Message, error) {
				return d.store.ListMessagesThrough(ch.TeamID, ch.ID, p.Around, 10, limit, maxAroundMessages)
			}
			if around, aerr := list(); aerr == nil {
				msgs = around
			}
		}
		if d.hydrateMissingUsers(ctx, ch.TeamID, collectUserIDsFromMessages(msgs)) {
			msgs, _ = list()
		}
		return rpc.MessagesResult{Channel: ch, Messages: msgs}, nil

	case "messages_before":
		var p rpc.MessagesBeforeParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		return d.messagesBefore(ctx, p)

	case "thread":
		var p rpc.ThreadParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		ch, err := d.store.ResolveChannel(p.TeamID, p.Channel)
		if err != nil {
			return nil, err
		}
		msgs, err := d.store.ListThreadReplies(ch.TeamID, ch.ID, p.ThreadTS, 200)
		if err != nil {
			return nil, err
		}
		threadStale := len(msgs) <= 1
		if !threadStale && len(msgs) > 0 {
			root := msgs[0]
			latestCached := msgs[len(msgs)-1].TS
			if (root.ReplyCount > 0 && len(msgs)-1 < root.ReplyCount) || (root.LatestReply != "" && latestCached < root.LatestReply) {
				threadStale = true
			}
		}
		if p.Refresh || threadStale {
			if rt, rerr := d.getRuntime(ch.TeamID); rerr == nil {
				if fetched, ferr := rt.client.ConversationsReplies(ctx, ch.ID, p.ThreadTS, 200); ferr == nil {
					for _, m := range fetched {
						_ = d.store.UpsertMessage(m)
					}
					msgs, _ = d.store.ListThreadReplies(ch.TeamID, ch.ID, p.ThreadTS, 200)
				}
			}
		}
		if d.hydrateMissingUsers(ctx, ch.TeamID, collectUserIDsFromMessages(msgs)) {
			msgs, _ = d.store.ListThreadReplies(ch.TeamID, ch.ID, p.ThreadTS, 200)
		}
		return rpc.MessagesResult{Channel: ch, Messages: msgs}, nil

	case "send":
		var p rpc.SendParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		ch, err := d.store.ResolveChannelExact(p.TeamID, p.Channel)
		if err != nil {
			return nil, err
		}
		rt, err := d.getRuntime(ch.TeamID)
		if err != nil {
			return nil, err
		}
		msg, err := rt.client.PostMessage(ctx, ch.ID, p.Text, p.ThreadTS, p.Broadcast)
		if err != nil {
			return nil, err
		}
		if msg.UserID == "" {
			msg.UserID = rt.creds.UserID
		}
		if err := d.store.UpsertMessage(msg); err != nil {
			log.Printf("daemon: upsert sent message failed: %v", err)
		}
		if p.ThreadTS != "" && p.ThreadTS != msg.TS {
			_ = d.store.BumpThreadReply(ch.TeamID, ch.ID, p.ThreadTS, msg.TS)
		}
		_ = d.deleteCallerDraft(ctx, ch.TeamID, ch.ID, p.ThreadTS)
		_ = d.store.MarkChannelRead(ch.TeamID, ch.ID, msg.TS)
		d.scheduleMarkRead(ch.TeamID, ch.ID, msg.TS, false)
		d.rpcServer.Broadcast(rpc.Event{Type: "message", TeamID: ch.TeamID, ChannelID: ch.ID, TS: msg.TS, Message: &msg})
		d.rpcServer.Broadcast(rpc.Event{Type: "inbox_changed", TeamID: ch.TeamID, ChannelID: ch.ID})
		return msg, nil

	case "edit":
		var p rpc.EditParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		ch, err := d.store.ResolveChannelExact(p.TeamID, p.Channel)
		if err != nil {
			return nil, err
		}
		rt, err := d.getRuntime(ch.TeamID)
		if err != nil {
			return nil, err
		}
		if err := rt.client.UpdateMessage(ctx, ch.ID, p.TS, p.Text); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, nil

	case "delete":
		var p rpc.DeleteParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		ch, err := d.store.ResolveChannelExact(p.TeamID, p.Channel)
		if err != nil {
			return nil, err
		}
		rt, err := d.getRuntime(ch.TeamID)
		if err != nil {
			return nil, err
		}
		if err := rt.client.DeleteMessage(ctx, ch.ID, p.TS); err != nil {
			return nil, err
		}
		_ = d.store.DeleteMessage(ch.TeamID, ch.ID, p.TS)
		d.rpcServer.Broadcast(rpc.Event{Type: "message_deleted", TeamID: ch.TeamID, ChannelID: ch.ID, TS: p.TS})
		return map[string]bool{"ok": true}, nil

	case "permalink":
		var p rpc.PermalinkParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		ch, err := d.store.ResolveChannelExact(p.TeamID, p.Channel)
		if err != nil {
			return nil, err
		}
		rt, err := d.getRuntime(ch.TeamID)
		if err != nil {
			return nil, err
		}
		return rt.client.MessagePermalink(ctx, ch.ID, p.TS)

	case "react":
		var p rpc.ReactParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		ch, err := d.store.ResolveChannelExact(p.TeamID, p.Channel)
		if err != nil {
			return nil, err
		}
		rt, err := d.getRuntime(ch.TeamID)
		if err != nil {
			return nil, err
		}
		if p.Remove {
			err = rt.client.RemoveReaction(ctx, ch.ID, p.TS, p.Emoji)
		} else {
			err = rt.client.AddReaction(ctx, ch.ID, p.TS, p.Emoji)
		}
		if err != nil {
			return nil, err
		}
		_ = d.store.UpdateReaction(ch.TeamID, ch.ID, p.TS, strings.Trim(p.Emoji, ":"), rt.creds.UserID, !p.Remove)
		d.rpcServer.Broadcast(rpc.Event{Type: "reaction", TeamID: ch.TeamID, ChannelID: ch.ID, TS: p.TS})
		return map[string]bool{"ok": true}, nil

	case "unread_threads":
		var p rpc.InboxParams
		_ = json.Unmarshal(raw, &p)
		return d.store.ListUnreadThreads(p.TeamID, p.IncludeMuted)

	case "mark_thread_read":
		var p rpc.MarkThreadReadParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		ch, err := d.store.ResolveChannelExact(p.TeamID, p.Channel)
		if err != nil {
			return nil, err
		}
		rt, err := d.getRuntime(ch.TeamID)
		if err != nil {
			return nil, err
		}
		readTS := p.TS
		if readTS == "" {
			readTS = p.ThreadTS
		}
		_ = d.store.MarkThreadRead(ch.TeamID, ch.ID, p.ThreadTS, readTS)
		d.rpcServer.Broadcast(rpc.Event{Type: "inbox_changed", TeamID: ch.TeamID, ChannelID: ch.ID})
		if err := rt.client.MarkThreadRead(ctx, ch.ID, p.ThreadTS, readTS); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, nil

	case "mark_read":
		var p rpc.MarkReadParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		ch, err := d.store.ResolveChannelExact(p.TeamID, p.Channel)
		if err != nil {
			return nil, err
		}
		ts := p.TS
		if ts == "" {
			ts = ch.LatestTS
		}
		if ts == "" {
			if msgs, _ := d.store.ListMessages(ch.TeamID, ch.ID, 1); len(msgs) > 0 {
				ts = msgs[len(msgs)-1].TS
			}
		}
		_ = d.store.MarkChannelRead(ch.TeamID, ch.ID, ts)
		d.rpcServer.Broadcast(rpc.Event{Type: "inbox_changed", TeamID: ch.TeamID, ChannelID: ch.ID})
		if ts != "" {
			d.scheduleMarkRead(ch.TeamID, ch.ID, ts, p.Immediate)
		}
		return map[string]any{"channel_id": ch.ID, "ts": ts}, nil

	case "mute":
		var p rpc.MuteParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		ch, err := d.store.ResolveChannelExact(p.TeamID, p.Channel)
		if err != nil {
			return nil, err
		}
		if err := d.store.SetChannelMuted(ch.TeamID, ch.ID, p.Muted); err != nil {
			return nil, err
		}
		// Persist local mute preference in config.json as well so restarts never drop mutes.
		d.mu.Lock()
		nextList := make([]string, 0, len(d.cfg.MutedChannels)+1)
		seen := false
		for _, id := range d.cfg.MutedChannels {
			if id == ch.ID {
				seen = true
				if !p.Muted {
					continue
				}
			}
			nextList = append(nextList, id)
		}
		if p.Muted && !seen {
			nextList = append(nextList, ch.ID)
		}
		d.cfg.MutedChannels = nextList
		cfgCopy := d.cfg
		d.mu.Unlock()
		_ = config.Save(d.paths.ConfigPath, cfgCopy)

		d.rpcServer.Broadcast(rpc.Event{Type: "inbox_changed", TeamID: ch.TeamID, ChannelID: ch.ID})
		if rt, rerr := d.getRuntime(ch.TeamID); rerr == nil {
			go func() {
				mctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				if merr := rt.client.SetChannelMuted(mctx, ch.ID, p.Muted); merr != nil {
					log.Printf("daemon: sync mute %s to Slack failed: %v", ch.ID, merr)
				}
			}()
		}
		return map[string]any{"channel_id": ch.ID, "muted": p.Muted}, nil

	case "search":
		var p rpc.SearchParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		res, err := d.runSearch(ctx, p)
		if err != nil {
			return nil, err
		}
		return res.Results, nil

	case "search_v2":
		var p rpc.SearchParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		return d.runSearch(ctx, p)

	case "upload":
		var p rpc.UploadParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		ch, err := d.store.ResolveChannelExact(p.TeamID, p.Channel)
		if err != nil {
			return nil, err
		}
		rt, err := d.getRuntime(ch.TeamID)
		if err != nil {
			return nil, err
		}
		fileID, err := rt.client.UploadFile(ctx, ch.ID, p.ThreadTS, p.FilePath, p.Comment)
		if err != nil {
			return nil, err
		}
		return map[string]string{"file_id": fileID}, nil

	case "download":
		var p rpc.DownloadParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		rt, err := d.getRuntime(p.TeamID)
		if err != nil {
			return nil, err
		}
		dest := downloadCachePath(d.paths.FilesDir, p.URL, p.Filename)
		if _, err := os.Stat(dest); err != nil {
			if derr := rt.client.DownloadFile(ctx, p.URL, dest); derr != nil {
				return nil, derr
			}
		}
		return rpc.DownloadResult{Path: dest}, nil

	case "draft_set":
		var p rpc.DraftSetParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		ch, err := d.store.ResolveChannelExact(p.TeamID, p.Channel)
		if err != nil {
			return nil, err
		}
		dObj, err := d.store.UpsertDraft(store.Draft{
			TeamID:    ch.TeamID,
			ChannelID: ch.ID,
			ThreadTS:  p.ThreadTS,
			Text:      p.Text,
			Source:    p.Source,
		})
		if err != nil {
			return nil, err
		}
		d.rpcServer.Broadcast(rpc.Event{Type: "draft_changed", TeamID: ch.TeamID, ChannelID: ch.ID})
		d.rpcServer.Broadcast(rpc.Event{Type: "inbox_changed", TeamID: ch.TeamID, ChannelID: ch.ID})
		return dObj, nil

	case "draft_list":
		var p rpc.ChannelsParams
		_ = json.Unmarshal(raw, &p)
		return d.store.ListDrafts(p.TeamID)

	case "draft_delete":
		var p rpc.DraftDeleteParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		ch, err := d.store.ResolveChannelExact(p.TeamID, p.Channel)
		if err != nil {
			return nil, err
		}

		if err := d.deleteCallerDraft(ctx, ch.TeamID, ch.ID, p.ThreadTS); err != nil {
			return nil, err
		}
		d.rpcServer.Broadcast(rpc.Event{Type: "draft_changed", TeamID: ch.TeamID, ChannelID: ch.ID})
		d.rpcServer.Broadcast(rpc.Event{Type: "inbox_changed", TeamID: ch.TeamID, ChannelID: ch.ID})
		return map[string]bool{"ok": true}, nil

	case "auth_reload":
		teams, err := d.reloadCredentials()
		if err != nil {
			return nil, err
		}
		d.rpcServer.Broadcast(rpc.Event{Type: "inbox_changed"})
		return rpc.AuthReloadResult{TeamIDs: teams}, nil

	case "sync":
		go d.syncAllCounts(context.Background())
		return map[string]bool{"ok": true}, nil

	default:
		return nil, fmt.Errorf("unknown rpc method %q", method)
	}
}

func downloadCachePath(filesDir, rawURL, filename string) string {
	name := filepath.Base(strings.TrimSpace(filename))
	if name == "" || name == "." || name == ".." || name == "/" || strings.ContainsAny(name, `/\`) {
		name = "file"
	}
	sum := sha256.Sum256([]byte(rawURL))
	prefix := hex.EncodeToString(sum[:6])
	return filepath.Join(filesDir, prefix+"-"+name)
}

func (d *Daemon) scheduleMarkRead(teamID, channelID, ts string, immediate bool) {
	if immediate {
		go d.flushMarkRead(teamID, channelID, ts)
		return
	}
	d.mu.RLock()
	debounceS := d.cfg.MarkReadDebounceS
	d.mu.RUnlock()
	if debounceS <= 0 {
		go d.flushMarkRead(teamID, channelID, ts)
		return
	}
	key := teamID + "/" + channelID
	delay := time.Duration(debounceS) * time.Second
	d.mu.Lock()
	if existing, ok := d.markQueue[key]; ok {
		existing.timer.Stop()
	}
	pm := &pendingMark{teamID: teamID, channelID: channelID, ts: ts}
	pm.timer = time.AfterFunc(delay, func() {
		d.mu.Lock()
		delete(d.markQueue, key)
		d.mu.Unlock()
		d.flushMarkRead(teamID, channelID, ts)
	})
	d.markQueue[key] = pm
	d.mu.Unlock()
}

func (d *Daemon) flushMarkRead(teamID, channelID, ts string) {
	rt, err := d.getRuntime(teamID)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = rt.client.MarkConversation(ctx, channelID, ts)
}
