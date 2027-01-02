package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/kvkenyon/slack-rex/internal/auth"
	"github.com/kvkenyon/slack-rex/internal/config"
	"github.com/kvkenyon/slack-rex/internal/daemon"
	"github.com/kvkenyon/slack-rex/internal/demo"
	"github.com/kvkenyon/slack-rex/internal/mcp"
	"github.com/kvkenyon/slack-rex/internal/rex"
	"github.com/kvkenyon/slack-rex/internal/rpc"
	"github.com/kvkenyon/slack-rex/internal/service"
	"github.com/kvkenyon/slack-rex/internal/slack"
	"github.com/kvkenyon/slack-rex/internal/store"
	"github.com/kvkenyon/slack-rex/internal/termtext"
	"github.com/kvkenyon/slack-rex/internal/tui"
	"github.com/kvkenyon/slack-rex/internal/updater"
	"github.com/kvkenyon/slack-rex/internal/version"
	rexembed "github.com/kvkenyon/slack-rex/lua"
)

func main() {
	paths, err := config.ResolvePaths()
	if err != nil {
		fatal(err)
	}

	if len(os.Args) < 2 && !agentMode() {
		runTUI(paths, nil)
		return
	}

	cmd, args := "help", []string(nil)
	if len(os.Args) > 1 {
		cmd, args = os.Args[1], os.Args[2:]
	}

	if agentMode() {
		if !agentCommands[cmd] {
			fatal(fmt.Errorf("%q is not available to agents (%s is set); stage a reply with `slack-rex draft` for the user to review", cmd, agentModeEnv))
		}
		// The daemon enforces the same limits on this socket.
		paths.SocketPath = paths.AgentSocketPath
	}

	switch cmd {
	case "auth":
		runAuth(paths, args)
	case "daemon":
		runDaemon(paths, args)
	case "demo", "--demo":
		runDemo(args)
	case "tui":
		runTUI(paths, args)
	case "status":
		runStatus(paths, args)
	case "inbox":
		runInbox(paths, args)
	case "sections":
		if err := runSections(rpc.NewClient(paths.SocketPath).Call, os.Stdout, args); err != nil {
			fatal(err)
		}
	case "channels":
		runChannels(paths, args)
	case "read":
		runRead(paths, args)
	case "send":
		runSend(paths, args, false)
	case "reply":
		runSend(paths, args, true)
	case "react":
		runReact(paths, args)
	case "mark-read":
		runMarkRead(paths, args)
	case "mute":
		runMute(paths, args)
	case "search":
		runSearch(paths, args)
	case "upload":
		runUpload(paths, args)
	case "draft":
		runDraft(paths, args)
	case "drafts":
		runDrafts(paths, args)
	case "digest":
		runDigest(paths, args)
	case "sync":
		runSync(paths)
	case "watch":
		runWatch(paths, args)
	case "rex-install":
		runRexInstall(args)
	case "service":
		runService(paths, args)
	case "cloud":
		runCloud(paths, args)
	case "update":
		runUpdate(paths, args)
	case "mcp":
		runMCP(paths, args)
	case "jump":
		runJump(paths, args)
	case "zen":
		runZen(paths, args)
	case "triage":
		runTriage(paths, args)
	case "version", "-v", "--version":
		fmt.Println(version.Summary())
	case "help", "-h", "--help":
		printUsage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", cmd)
		printUsage()
		os.Exit(2)
	}
}

func printUsage() {
	fmt.Println(`slack-rex — Slack client & Rex integration

Usage:
  slack-rex <command> [flags]

Core:
  demo          Launch offline demo mode with realistic mock channels, charts & drafts (no login)
  auth          Add or refresh a Slack workspace (xoxc token + xoxd cookie)
  daemon        Run the persistent multi-workspace Slack sync daemon
  service       Manage OS background daemon (launchd on macOS / systemd --user on Linux)
  cloud         Sync compacted SQLite cache snapshots to iCloud Drive, Google Drive, or a folder
  update        Check for and install the latest GitHub Release (with live daemon restart)
  version       Print build version and commit
  tui           Launch the Bubble Tea Slack TUI (supports --channel / --thread pop-out mode)
  status        Show daemon health and connected workspaces
  sections      List and manage sidebar sections (sections --help)
  sync          Trigger a workspace count/unread refresh

Messaging & Triage (supports --json):
  inbox         List prioritized unread mentions, DMs, drafts, and channels
  triage        List missed messages ranked by importance (P0..P3)
  zen           Pause notifications & Rex pills for focused deep work (e.g. slack-rex zen 1h|off)
  channels      List cached channels and DMs
  read          Read messages in a channel or thread
  send          Send a message to a channel or DM
  reply         Reply to a thread (or channel)
  react         Add or remove an emoji reaction
  mark-read     Mark a channel or DM as read
  mute          Mute or unmute (--unmute) a channel
  search        Search messages (local FTS5 by default, --remote for Slack search)
  upload        Upload a file to a channel or thread
  draft         Stage a draft reply for human review (does not send)
  drafts        List staged drafts
  digest        Export unread conversations & recent messages for agent summarization

AI & MCP Integration:
  mcp           Run a stdio Model Context Protocol (MCP) server for AI agents (safe draft-by-default)
  Set SLACK_REX_AGENT=1 for an agent to limit it to reading and drafting (Agent Handoff does this).

Rex Integration:
  watch         Headless OSC 7501 status bridge for a Rex pane
  jump          Focus the running slack-rex TUI and jump to a channel, thread, or message
  rex-install   Install lua/slack.lua into ~/.config/rex/ and print init.lua snippet`)
}

func fatal(err error) {
	fmt.Fprintf(os.Stderr, "error: %v\n", termtext.Sanitize(err.Error()))
	os.Exit(1)
}

func printJSON(v any) {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		fatal(err)
	}
	if _, err := io.WriteString(os.Stdout, termtext.Sanitize(b.String())); err != nil {
		fatal(err)
	}
}

func desktopImportSummary(candidates, saved, failed int) string {
	// A workspace can have several cached sessions, including expired ones.
	return fmt.Sprintf("Desktop sessions checked: %d, workspaces saved: %d, duplicates: %d, failed checks: %d.\nIf a workspace is missing, run `slack-rex auth --curl` for that workspace.",
		candidates, saved, candidates-saved-failed, failed)
}

func runAuth(paths config.Paths, args []string) {
	fs := flag.NewFlagSet("auth", flag.ExitOnError)
	tokenFlag := fs.String("token", "", "Slack xoxc-... token")
	cookieFlag := fs.String("cookie", "", "Slack d=xoxd-... cookie value")
	fromCurl := fs.Bool("curl", false, "Read a browser 'Copy as cURL' snippet from stdin")
	fromDesktop := fs.Bool("desktop", false, "Import all signed-in workspaces from the local macOS Slack app")
	listFlag := fs.Bool("list", false, "List saved workspaces")
	removeTeam := fs.String("remove", "", "Remove saved credentials for a team ID")
	_ = fs.Parse(args)

	if err := paths.EnsureDirs(); err != nil {
		fatal(err)
	}
	authStore := auth.NewDefaultStore(paths.FallbackKey)

	if *fromDesktop {
		imp, err := auth.ImportFromSlackDesktop()
		if err != nil {
			fatal(err)
		}
		saved := make(map[string]bool)
		failed := 0
		for _, tok := range imp.Tokens {
			cl := slack.NewClient("", tok, imp.Cookie)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			info, err := cl.AuthTest(ctx)
			cancel()
			if err != nil || info.TeamID == "" {
				failed++
				continue
			}
			if saved[info.TeamID] {
				continue
			}
			saved[info.TeamID] = true
			creds := auth.WorkspaceCredentials{
				TeamID:   info.TeamID,
				TeamName: info.Team,
				TeamURL:  info.URL,
				UserID:   info.UserID,
				UserName: info.User,
				Token:    tok,
				Cookie:   imp.Cookie,
			}
			if err := authStore.Save(creds); err != nil {
				fatal(err)
			}
			fmt.Printf("Authenticated workspace %s (%s) as @%s (%s)\n",
				termtext.Sanitize(creds.TeamName), termtext.Sanitize(creds.TeamID),
				termtext.Sanitize(creds.UserName), termtext.Sanitize(creds.UserID))
		}
		fmt.Fprintln(os.Stderr, desktopImportSummary(len(imp.Tokens), len(saved), failed))
		if len(saved) > 0 {
			reloadDaemonAuth(paths)
		} else {
			fatal(fmt.Errorf("found %d token(s) in Slack app, but none passed Slack auth.test (try opening Slack once or using `slack-rex auth --curl`)", len(imp.Tokens)))
		}
		return
	}

	if *listFlag {
		creds, err := authStore.List()
		if err != nil {
			fatal(err)
		}
		if len(creds) == 0 {
			fmt.Println("No Slack workspaces configured. Run `slack-rex auth` to add one.")
			return
		}
		for _, c := range creds {
			fmt.Printf("%s\t%s\t@%s (%s)\n", termtext.Sanitize(c.TeamID), termtext.Sanitize(c.TeamName), termtext.Sanitize(c.UserName), termtext.Sanitize(c.UserID))
		}
		return
	}

	if *removeTeam != "" {
		if err := authStore.Delete(*removeTeam); err != nil {
			fatal(err)
		}
		fmt.Printf("Removed credentials for workspace %s\n", termtext.Sanitize(*removeTeam))
		for _, id := range reloadDaemonAuth(paths) {
			if id == *removeTeam {
				fatal(fmt.Errorf("the daemon still has credentials for %s; check its credential store and restart it", id))
			}
		}
		return
	}

	var token, cookie string
	var err error
	if *fromCurl {
		fmt.Fprintln(os.Stderr, "Paste a 'Copy as cURL' request from https://app.slack.com (then press Ctrl-D):")
		data, rerr := io.ReadAll(os.Stdin)
		if rerr != nil {
			fatal(rerr)
		}
		token, cookie, err = auth.ExtractFromCurl(string(data))
		if err != nil {
			fatal(err)
		}
	} else {
		token = *tokenFlag
		cookie = *cookieFlag
		reader := bufio.NewReader(os.Stdin)
		if token == "" {
			fmt.Print("Paste xoxc-... token (or a full 'Copy as cURL' snippet): ")
			line, _ := reader.ReadString('\n')
			if strings.Contains(line, "curl ") || (strings.Contains(line, "xoxc-") && strings.Contains(line, "xoxd-")) {
				token, cookie, err = auth.ExtractFromCurl(line)
				if err != nil {
					fatal(err)
				}
			} else {
				token = strings.TrimSpace(line)
			}
		}
		if cookie == "" {
			fmt.Print("Paste d=xoxd-... cookie value: ")
			line, _ := reader.ReadString('\n')
			cookie = strings.TrimSpace(line)
		}
		token, err = auth.NormalizeToken(token)
		if err != nil {
			fatal(err)
		}
		cookie, err = auth.NormalizeCookie(cookie)
		if err != nil {
			fatal(err)
		}
	}

	cl := slack.NewClient("", token, cookie)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	info, err := cl.AuthTest(ctx)
	if err != nil {
		fatal(fmt.Errorf("verify credentials with Slack: %w", err))
	}

	creds := auth.WorkspaceCredentials{
		TeamID:   info.TeamID,
		TeamName: info.Team,
		TeamURL:  info.URL,
		UserID:   info.UserID,
		UserName: info.User,
		Token:    token,
		Cookie:   cookie,
	}
	if err := authStore.Save(creds); err != nil {
		fatal(err)
	}
	fmt.Printf("Authenticated workspace %s (%s) as @%s (%s)\n",
		termtext.Sanitize(creds.TeamName), termtext.Sanitize(creds.TeamID),
		termtext.Sanitize(creds.UserName), termtext.Sanitize(creds.UserID))
	reloadDaemonAuth(paths)
}

func daemonFlags(onError flag.ErrorHandling) (fs *flag.FlagSet, autoUpdate *bool) {
	fs = flag.NewFlagSet("daemon", onError)
	// Service definitions installed by Homebrew formulas up to v0.6.1 pass this flag.
	autoUpdate = fs.Bool("auto-update", false, "Install new releases automatically (same as the auto_update setting)")
	return fs, autoUpdate
}

func runDaemon(paths config.Paths, args []string) {
	fs, autoUpdate := daemonFlags(flag.ExitOnError)
	_ = fs.Parse(args)

	if err := paths.EnsureDirs(); err != nil {
		fatal(err)
	}
	cfg, err := config.Load(paths.ConfigPath)
	if err != nil {
		fatal(err)
	}
	if *autoUpdate {
		cfg.AutoUpdate = true
	}
	st, err := store.Open(paths.DBPath)
	if err != nil {
		fatal(err)
	}
	defer st.Close()

	authStore := auth.NewDefaultStore(paths.FallbackKey)
	d := daemon.New(paths, cfg, authStore, st)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := d.Run(ctx); err != nil {
		fatal(err)
	}
}

func runDemo(args []string) {
	fs := flag.NewFlagSet("demo", flag.ExitOnError)
	channel := fs.String("channel", "", "Optional channel to focus in pop-out mode")
	_ = fs.Parse(args)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv, err := demo.Start(ctx)
	if err != nil {
		fatal(err)
	}
	defer srv.Close()

	if err := tui.Run(tui.Options{
		SocketPath: srv.SocketPath(),
		Channel:    *channel,
	}); err != nil {
		fatal(err)
	}
}

func runTUI(paths config.Paths, args []string) {
	fs := flag.NewFlagSet("tui", flag.ExitOnError)
	team := fs.String("team", "", "Filter to workspace team ID")
	channel := fs.String("channel", "", "Focus on a single channel/DM (pop-out mode)")
	threadTS := fs.String("thread", "", "Focus on a specific thread timestamp")
	autostart := fs.Bool("autostart", true, "Automatically start the background daemon if not running")
	demoMode := fs.Bool("demo", false, "Run in offline demo mode with mock workspace data (no credentials required)")
	_ = fs.Parse(args)

	if *demoMode {
		var dArgs []string
		if *channel != "" {
			dArgs = append(dArgs, "--channel", *channel)
		}
		runDemo(dArgs)
		return
	}

	if *autostart {
		ensureDaemonRunning(paths)
	}

	if err := tui.Run(tui.Options{
		SocketPath:   paths.SocketPath,
		CollapsePath: filepath.Join(paths.DataDir, "sidebar-collapse.json"),
		TeamID:       *team,
		Channel:      *channel,
		ThreadTS:     *threadTS,
	}); err != nil {
		fatal(err)
	}
}

func ensureDaemonRunning(paths config.Paths) {
	cl := rpc.NewClient(paths.SocketPath)
	ping := func(timeout time.Duration) bool {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		return cl.Ping(ctx)
	}
	if ping(1500 * time.Millisecond) {
		return
	}
	// If an OS service (launchd/systemd) is installed, prefer letting it manage the daemon
	// rather than spawning a second unmanaged process.
	if info, err := service.Status(); err == nil && info.Installed {
		if !info.Running {
			_ = service.Restart()
		}
		for i := 0; i < 20; i++ {
			time.Sleep(150 * time.Millisecond)
			if ping(500 * time.Millisecond) {
				return
			}
		}
		return
	}
	bin, err := os.Executable()
	if err != nil {
		return
	}
	_ = paths.EnsureDirs()
	logPath := filepath.Join(paths.DataDir, "daemon.log")
	logFile, _ := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	cmd := exec.Command(bin, "daemon")
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.Env = envWithoutAgentMode(os.Environ())
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		if logFile != nil {
			_ = logFile.Close()
		}
		return
	}
	_ = cmd.Process.Release()
	// Wait briefly for the Unix socket to come up.
	for i := 0; i < 20; i++ {
		time.Sleep(100 * time.Millisecond)
		if ping(300 * time.Millisecond) {
			return
		}
	}
}

func runDigest(paths config.Paths, args []string) {
	fs := flag.NewFlagSet("digest", flag.ExitOnError)
	team := fs.String("team", "", "Filter by workspace team ID")
	limit := fs.Int("limit", 10, "Messages per unread conversation")
	asJSON := fs.Bool("json", false, "Output JSON")
	_ = fs.Parse(args)

	cl := rpc.NewClient(paths.SocketPath)
	var inbox []store.InboxItem
	if err := cl.Call(context.Background(), "inbox", rpc.InboxParams{TeamID: *team}, &inbox); err != nil {
		fatal(err)
	}

	type digestEntry struct {
		Inbox    store.InboxItem `json:"inbox"`
		Messages []store.Message `json:"messages"`
	}
	entries := make([]digestEntry, 0, len(inbox))
	for _, it := range inbox {
		var res rpc.MessagesResult
		if err := cl.Call(context.Background(), "messages", rpc.MessagesParams{
			TeamID:  it.TeamID,
			Channel: it.ChannelID,
			Limit:   *limit,
		}, &res); err == nil {
			entries = append(entries, digestEntry{Inbox: it, Messages: res.Messages})
		}
	}
	if *asJSON {
		printJSON(entries)
		return
	}
	if len(entries) == 0 {
		fmt.Println("No unread Slack conversations.")
		return
	}
	for _, e := range entries {
		fmt.Printf("## %s [%s, unread=%d, mentions=%d]\n", termtext.Sanitize(e.Inbox.ChannelName), termtext.Sanitize(e.Inbox.Priority), e.Inbox.UnreadCount, e.Inbox.MentionCount)
		for _, m := range e.Messages {
			fmt.Printf("  [%s] %s: %s\n", termtext.Sanitize(m.TS), termtext.Sanitize(m.AuthorName), termtext.Sanitize(m.Text))
		}
		fmt.Println()
	}
}

func runStatus(paths config.Paths, args []string) {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	asJSON := fs.Bool("json", false, "Output JSON")
	_ = fs.Parse(args)

	cl := rpc.NewClient(paths.SocketPath)
	var status rpc.StatusResult
	if err := cl.Call(context.Background(), "status", nil, &status); err != nil {
		fatal(err)
	}
	if *asJSON {
		printJSON(status)
		return
	}
	ver := status.Version
	if ver == "" {
		ver = "dev"
	}
	fmt.Printf("slack-rex daemon %s (pid %d) — %d unread, %d mentions\n", ver, status.PID, status.Unread, status.Mentions)
	if status.ZenActive {
		if status.ZenUntil > 0 {
			rem := time.Until(time.Unix(status.ZenUntil, 0)).Round(time.Minute)
			fmt.Printf("  🧘 Zen mode active (%s remaining — until %s)\n", rem, time.Unix(status.ZenUntil, 0).Format("15:04"))
		} else {
			fmt.Printf("  🧘 Zen mode active (indefinite — run `slack-rex zen off` to resume)\n")
		}
	}
	if status.LatestVersion != "" {
		fmt.Printf("  ⬆ update available: %s (run `slack-rex update`)\n", termtext.Sanitize(status.LatestVersion))
	}
	for _, w := range status.Workspaces {
		state := "connected"
		if w.AuthError != "" {
			state = "AUTH ERROR: " + termtext.Sanitize(w.AuthError)
		} else if !w.Connected {
			state = "connecting"
		} else if w.Presence != "" {
			state += ", Slack shows you as " + termtext.Sanitize(w.Presence)
		}
		fmt.Printf("  %s (%s): %s\n", termtext.Sanitize(w.TeamName), termtext.Sanitize(w.TeamID), state)
	}
}

func runInbox(paths config.Paths, args []string) {
	fs := flag.NewFlagSet("inbox", flag.ExitOnError)
	team := fs.String("team", "", "Filter by workspace team ID")
	includeMuted := fs.Bool("all", false, "Include muted channels")
	asJSON := fs.Bool("json", false, "Output JSON")
	_ = fs.Parse(args)

	cl := rpc.NewClient(paths.SocketPath)
	var items []store.InboxItem
	if err := cl.Call(context.Background(), "inbox", rpc.InboxParams{
		TeamID:       *team,
		IncludeMuted: *includeMuted,
	}, &items); err != nil {
		fatal(err)
	}
	if *asJSON {
		if items == nil {
			items = []store.InboxItem{}
		}
		printJSON(items)
		return
	}
	if len(items) == 0 {
		fmt.Println("Inbox zero.")
		return
	}
	for _, it := range items {
		badge := fmt.Sprintf("[%s]", strings.ToUpper(it.Priority))
		if it.MentionCount > 0 {
			badge = fmt.Sprintf("[@%d]", it.MentionCount)
		} else if it.UnreadCount > 0 {
			badge = fmt.Sprintf("[%d]", it.UnreadCount)
		}
		fmt.Printf("%-8s %-24s %s: %s\n", badge, termtext.Sanitize(it.ChannelName), termtext.Sanitize(it.Author), termtext.Sanitize(it.Preview))
	}
}

func runChannels(paths config.Paths, args []string) {
	fs := flag.NewFlagSet("channels", flag.ExitOnError)
	team := fs.String("team", "", "Filter by workspace team ID")
	asJSON := fs.Bool("json", false, "Output JSON")
	_ = fs.Parse(args)

	cl := rpc.NewClient(paths.SocketPath)
	var chans []store.Channel
	if err := cl.Call(context.Background(), "channels", rpc.ChannelsParams{TeamID: *team}, &chans); err != nil {
		fatal(err)
	}
	if *asJSON {
		if chans == nil {
			chans = []store.Channel{}
		}
		printJSON(chans)
		return
	}
	for _, c := range chans {
		fmt.Printf("%s\t%-28s\t%-8s\tunread=%d mentions=%d\n", termtext.Sanitize(c.ID), termtext.Sanitize(c.DisplayName), termtext.Sanitize(c.Kind), c.UnreadCount, c.MentionCount)
	}
}

func runRead(paths config.Paths, args []string) {
	fs := flag.NewFlagSet("read", flag.ExitOnError)
	team := fs.String("team", "", "Workspace team ID")
	threadTS := fs.String("thread", "", "Thread parent timestamp")
	limit := fs.Int("limit", 30, "Number of messages")
	refresh := fs.Bool("refresh", false, "Force fetch fresh history from Slack")
	asJSON := fs.Bool("json", false, "Output JSON")
	pos := mustParseArgs(fs, args, noText)

	if len(pos) < 1 {
		fatal(fmt.Errorf("usage: slack-rex read [--thread TS] [--limit N] [--json] <channel>"))
	}
	target := pos[0]

	cl := rpc.NewClient(paths.SocketPath)
	var res rpc.MessagesResult
	var err error
	if *threadTS != "" {
		err = cl.Call(context.Background(), "thread", rpc.ThreadParams{
			TeamID:   *team,
			Channel:  target,
			ThreadTS: *threadTS,
			Refresh:  *refresh,
		}, &res)
	} else {
		err = cl.Call(context.Background(), "messages", rpc.MessagesParams{
			TeamID:  *team,
			Channel: target,
			Limit:   *limit,
			Refresh: *refresh,
		}, &res)
	}
	if err != nil {
		fatal(err)
	}
	if *asJSON {
		printJSON(res)
		return
	}
	fmt.Printf("=== %s (%s) ===\n", termtext.Sanitize(res.Channel.DisplayName), termtext.Sanitize(res.Channel.ID))
	for _, m := range res.Messages {
		fmt.Printf("[%s] %s: %s\n", termtext.Sanitize(m.TS), termtext.Sanitize(m.AuthorName), termtext.Sanitize(m.Text))
	}
}

func runSend(paths config.Paths, args []string, isReply bool) {
	name := "send"
	if isReply {
		name = "reply"
	}
	fs := flag.NewFlagSet(name, flag.ExitOnError)
	team := fs.String("team", "", "Workspace team ID")
	threadTS := fs.String("thread", "", "Thread timestamp to reply in")
	broadcast := fs.Bool("broadcast", false, "Also send thread reply to channel")
	asJSON := fs.Bool("json", false, "Output JSON")
	pos := mustParseArgs(fs, args, 1)

	if len(pos) < 2 {
		fatal(fmt.Errorf("usage: slack-rex %s [--thread TS] <channel> <message...>", name))
	}
	target := pos[0]
	text := strings.Join(pos[1:], " ")

	cl := rpc.NewClient(paths.SocketPath)
	var msg store.Message
	if err := cl.Call(context.Background(), "send", rpc.SendParams{
		TeamID:    *team,
		Channel:   target,
		Text:      text,
		ThreadTS:  *threadTS,
		Broadcast: *broadcast,
	}, &msg); err != nil {
		fatal(err)
	}
	if *asJSON {
		printJSON(msg)
		return
	}
	fmt.Printf("Sent to %s (ts=%s)\n", termtext.Sanitize(target), termtext.Sanitize(msg.TS))
}

func runReact(paths config.Paths, args []string) {
	fs := flag.NewFlagSet("react", flag.ExitOnError)
	team := fs.String("team", "", "Workspace team ID")
	remove := fs.Bool("remove", false, "Remove reaction instead of adding")
	pos := mustParseArgs(fs, args, noText)

	if len(pos) < 3 {
		fatal(fmt.Errorf("usage: slack-rex react [--remove] <channel> <ts> <emoji>"))
	}
	cl := rpc.NewClient(paths.SocketPath)
	if err := cl.Call(context.Background(), "react", rpc.ReactParams{
		TeamID:  *team,
		Channel: pos[0],
		TS:      pos[1],
		Emoji:   pos[2],
		Remove:  *remove,
	}, nil); err != nil {
		fatal(err)
	}
	fmt.Println("OK")
}

func runMarkRead(paths config.Paths, args []string) {
	fs := flag.NewFlagSet("mark-read", flag.ExitOnError)
	team := fs.String("team", "", "Workspace team ID")
	ts := fs.String("ts", "", "Message timestamp (defaults to latest)")
	pos := mustParseArgs(fs, args, noText)

	if len(pos) < 1 {
		fatal(fmt.Errorf("usage: slack-rex mark-read [--ts TS] <channel>"))
	}
	cl := rpc.NewClient(paths.SocketPath)
	if err := cl.Call(context.Background(), "mark_read", rpc.MarkReadParams{
		TeamID:    *team,
		Channel:   pos[0],
		TS:        *ts,
		Immediate: true,
	}, nil); err != nil {
		fatal(err)
	}
	fmt.Println("Marked read")
}

func runMute(paths config.Paths, args []string) {
	fs := flag.NewFlagSet("mute", flag.ExitOnError)
	team := fs.String("team", "", "Workspace team ID")
	unmute := fs.Bool("unmute", false, "Unmute channel instead of muting")
	pos := mustParseArgs(fs, args, noText)

	if len(pos) < 1 {
		fatal(fmt.Errorf("usage: slack-rex mute [--unmute] <channel>"))
	}
	cl := rpc.NewClient(paths.SocketPath)
	if err := cl.Call(context.Background(), "mute", rpc.MuteParams{
		TeamID:  *team,
		Channel: pos[0],
		Muted:   !*unmute,
	}, nil); err != nil {
		fatal(err)
	}
	if *unmute {
		fmt.Printf("Unmuted %s\n", pos[0])
	} else {
		fmt.Printf("Muted %s\n", pos[0])
	}
}

func runSearch(paths config.Paths, args []string) {
	fs := flag.NewFlagSet("search", flag.ExitOnError)
	team := fs.String("team", "", "Workspace team ID")
	limit := fs.Int("limit", 20, "Max results")
	mode := fs.String("mode", "", "Search mode: hybrid | local | semantic | remote")
	remote := fs.Bool("remote", false, "Query Slack server search API instead of local cache")
	asJSON := fs.Bool("json", false, "Output JSON")
	pos := mustParseArgs(fs, args, queryText)

	if len(pos) < 1 {
		fatal(fmt.Errorf("usage: slack-rex search [--mode hybrid|local|semantic|remote] [--remote] [--json] <query...>"))
	}
	q := strings.Join(pos, " ")
	cl := rpc.NewClient(paths.SocketPath)
	var msgs []store.Message
	if err := cl.Call(context.Background(), "search", rpc.SearchParams{
		TeamID: *team,
		Query:  q,
		Mode:   *mode,
		Limit:  *limit,
		Remote: *remote,
	}, &msgs); err != nil {
		fatal(err)
	}
	if *asJSON {
		if msgs == nil {
			msgs = []store.Message{}
		}
		printJSON(msgs)
		return
	}
	for _, m := range msgs {
		fmt.Printf("[%s %s] %s: %s\n", termtext.Sanitize(m.ChannelID), termtext.Sanitize(m.TS), termtext.Sanitize(m.AuthorName), termtext.Sanitize(m.Text))
	}
}

func runUpload(paths config.Paths, args []string) {
	fs := flag.NewFlagSet("upload", flag.ExitOnError)
	team := fs.String("team", "", "Workspace team ID")
	threadTS := fs.String("thread", "", "Thread timestamp")
	comment := fs.String("comment", "", "Optional message comment")
	pos := mustParseArgs(fs, args, noText)

	if len(pos) < 2 {
		fatal(fmt.Errorf("usage: slack-rex upload [--thread TS] [--comment TEXT] <channel> <file-path>"))
	}
	cl := rpc.NewClient(paths.SocketPath)
	var res map[string]string
	if err := cl.Call(context.Background(), "upload", rpc.UploadParams{
		TeamID:   *team,
		Channel:  pos[0],
		ThreadTS: *threadTS,
		FilePath: pos[1],
		Comment:  *comment,
	}, &res); err != nil {
		fatal(err)
	}
	fmt.Printf("Uploaded file %s\n", termtext.Sanitize(res["file_id"]))
}

func runDraft(paths config.Paths, args []string) {
	// `draft set <channel> <text>` is an alias for `draft <channel> <text>`.
	if len(args) > 0 && args[0] == "set" {
		args = args[1:]
	}
	fs := flag.NewFlagSet("draft", flag.ExitOnError)
	team := fs.String("team", "", "Workspace team ID")
	threadTS := fs.String("thread", "", "Thread timestamp")
	source := fs.String("source", "agent", "Draft author: user or agent")
	del := fs.Bool("delete", false, "Delete draft instead of saving")
	asJSON := fs.Bool("json", false, "Output JSON")
	pos := mustParseArgs(fs, args, 1)

	if len(pos) < 1 {
		fatal(fmt.Errorf("usage: slack-rex draft [set] [--thread TS] [--source agent|user] <channel> <text...>"))
	}
	cl := rpc.NewClient(paths.SocketPath)
	if *del {
		if err := cl.Call(context.Background(), "draft_delete", rpc.DraftDeleteParams{
			TeamID:   *team,
			Channel:  pos[0],
			ThreadTS: *threadTS,
		}, nil); err != nil {
			fatal(err)
		}
		fmt.Println("Draft deleted")
		return
	}
	if len(pos) < 2 {
		fatal(fmt.Errorf("draft text is required"))
	}
	var d store.Draft
	if err := cl.Call(context.Background(), "draft_set", rpc.DraftSetParams{
		TeamID:   *team,
		Channel:  pos[0],
		ThreadTS: *threadTS,
		Text:     strings.Join(pos[1:], " "),
		Source:   *source,
	}, &d); err != nil {
		fatal(err)
	}
	if *asJSON {
		printJSON(d)
		return
	}
	fmt.Printf("Staged %s draft for %s\n", termtext.Sanitize(d.Source), termtext.Sanitize(d.ChannelID))
}

func runDrafts(paths config.Paths, args []string) {
	fs := flag.NewFlagSet("drafts", flag.ExitOnError)
	team := fs.String("team", "", "Workspace team ID")
	asJSON := fs.Bool("json", false, "Output JSON")
	_ = fs.Parse(args)

	cl := rpc.NewClient(paths.SocketPath)
	var drafts []store.Draft
	if err := cl.Call(context.Background(), "draft_list", rpc.ChannelsParams{TeamID: *team}, &drafts); err != nil {
		fatal(err)
	}
	if *asJSON {
		if drafts == nil {
			drafts = []store.Draft{}
		}
		printJSON(drafts)
		return
	}
	if len(drafts) == 0 {
		fmt.Println("No staged drafts.")
		return
	}
	for _, d := range drafts {
		fmt.Printf("[%s] %s (thread=%s): %s\n", termtext.Sanitize(d.Source), termtext.Sanitize(d.ChannelID), termtext.Sanitize(d.ThreadTS), termtext.Sanitize(d.Text))
	}
}

func runSync(paths config.Paths) {
	cl := rpc.NewClient(paths.SocketPath)
	if err := cl.Call(context.Background(), "sync", nil, nil); err != nil {
		fatal(err)
	}
	fmt.Println("Sync triggered")
}

func runWatch(paths config.Paths, args []string) {
	fs := flag.NewFlagSet("watch", flag.ExitOnError)
	team := fs.String("team", "", "Filter by workspace team ID")
	_ = fs.Parse(args)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cl := rpc.NewClient(paths.SocketPath)
	tracker := rex.NewStatusTracker(os.Stdout)
	defer tracker.ClearAll()

	bin, err := os.Executable()
	if err != nil {
		bin = "slack-rex"
	}
	resumeArgv := []string{bin, "watch"}
	if *team != "" {
		resumeArgv = append(resumeArgv, "--team", *team)
	}
	rex.EmitResume(os.Stdout, resumeArgv)
	defer rex.EmitResumeClear(os.Stdout)
	fmt.Fprint(os.Stdout, rex.WindowTitle("Slack Watch"))

	refresh := func() {
		var st rpc.StatusResult
		_ = cl.Call(ctx, "status", nil, &st)
		if st.ZenActive {
			tracker.SyncZen(st.ZenUntil)
			return
		}
		var items []store.InboxItem
		_ = cl.Call(ctx, "inbox", rpc.InboxParams{TeamID: *team}, &items)
		tracker.Sync(items, st.Workspaces)
	}

	refresh()
	events, err := cl.Subscribe(ctx)
	if err != nil {
		fatal(err)
	}
	fmt.Println("Watching Slack events (emitting OSC 7501 status to Rex). Press Ctrl-C to stop.")
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			refresh()
		case ev, ok := <-events:
			if !ok {
				return
			}
			switch ev.Type {
			case "inbox_changed", "auth_error", "connected", "draft_changed":
				refresh()
			}
		}
	}
}

func runRexInstall(args []string) {
	fs := flag.NewFlagSet("rex-install", flag.ExitOnError)
	dir := fs.String("dir", "", "Target Rex config directory (default: ~/.config/rex)")
	_ = fs.Parse(args)

	targetDir := *dir
	if targetDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			fatal(err)
		}
		targetDir = filepath.Join(home, ".config", "rex")
	}
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		fatal(err)
	}
	dest := filepath.Join(targetDir, "slack.lua")
	if err := os.WriteFile(dest, []byte(rexembed.SlackLua), 0o644); err != nil {
		fatal(err)
	}
	bin, _ := os.Executable()
	if bin == "" {
		bin = "slack-rex"
	}
	fmt.Printf("Installed %s\n\nAdd the following to %s/init.lua and run `rex config reload`:\n\n", dest, targetDir)
	fmt.Printf("  local slack = require(\"slack\")\n")
	fmt.Printf("  slack.setup({ bin = %q })\n", bin)
	fmt.Printf("  rex.set(\"resume.trust.slack_rex\", {\n")
	fmt.Printf("    command = { %q, \"tui\" },\n", bin)
	fmt.Printf("    flags = {\n")
	fmt.Printf("      [\"--team\"]    = { \"keep\", values = 1 },\n")
	fmt.Printf("      [\"--channel\"] = { \"keep\", values = 1 },\n")
	fmt.Printf("      [\"--thread\"]  = { \"keep\", values = 1 },\n")
	fmt.Printf("    },\n")
	fmt.Printf("  })\n\n")
	fmt.Println("Default shortcuts:")
	fmt.Println("  Alt+Cmd+L  Open or jump to dedicated Slack session in Rex")
	fmt.Println("  Alt+Cmd+S  Slack Inbox & Quick Reply (rex.ui.pick -> rex.ui.input)")
	fmt.Println("  Alt+Cmd+M  Send to any channel/DM")
	fmt.Println("  Alt+Cmd+K  Open floating Slack TUI overlay")
	fmt.Println("  Alt+Cmd+O  Pop out a channel/DM into its own Rex tab")
}

func stopUnmanagedDaemon(paths config.Paths) {
	cl := rpc.NewClient(paths.SocketPath)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	_ = cl.Call(ctx, "shutdown", nil, nil)
	cancel()

	// Wait briefly for the old process to release the socket; fallback to SIGTERM via PID file if older binary lacked `shutdown` RPC.
	for i := 0; i < 15; i++ {
		c, ccancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		alive := cl.Ping(c)
		ccancel()
		if !alive {
			return
		}
		if i == 5 {
			if raw, err := os.ReadFile(paths.PIDPath); err == nil {
				var pid int
				if _, perr := fmt.Sscanf(strings.TrimSpace(string(raw)), "%d", &pid); perr == nil && pid > 1 {
					if proc, ferr := os.FindProcess(pid); ferr == nil {
						_ = proc.Signal(syscall.SIGTERM)
					}
				}
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
}

func runService(paths config.Paths, args []string) {
	if len(args) == 0 {
		fmt.Println("Usage: slack-rex service <install|uninstall|restart|status> [flags]")
		os.Exit(2)
	}
	sub := args[0]
	subArgs := args[1:]

	switch sub {
	case "install":
		fs := flag.NewFlagSet("service install", flag.ExitOnError)
		binPath := fs.String("bin", "", "Path to slack-rex binary (default: current executable)")
		autoUpdate := fs.Bool("auto-update", false, "Enable automatic background release updates in config.json")
		_ = fs.Parse(subArgs)

		if err := paths.EnsureDirs(); err != nil {
			fatal(err)
		}
		if *autoUpdate {
			cfg, err := config.Load(paths.ConfigPath)
			if err != nil {
				fatal(err)
			}
			cfg.AutoUpdate = true
			if err := config.Save(paths.ConfigPath, cfg); err != nil {
				fatal(err)
			}
		}

		// Stop any unmanaged foreground/detached daemon before handing ownership to launchd/systemd.
		stopUnmanagedDaemon(paths)

		info, err := service.Install(*binPath, paths.LogPath)
		if err != nil {
			fatal(err)
		}
		// Wait briefly for socket readiness so immediate `slack-rex status` works.
		cl := rpc.NewClient(paths.SocketPath)
		for i := 0; i < 20; i++ {
			c, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			ready := cl.Ping(c)
			cancel()
			if ready {
				break
			}
			time.Sleep(150 * time.Millisecond)
		}
		fmt.Printf("Installed %s service (%s)\n", info.Manager, info.Label)
		fmt.Printf("  Unit:   %s\n", info.UnitPath)
		if info.BinPath != "" {
			fmt.Printf("  Binary: %s\n", info.BinPath)
		}
		if paths.LogPath != "" {
			fmt.Printf("  Logs:   %s\n", paths.LogPath)
		}
		if *autoUpdate {
			fmt.Println("  Auto-update: enabled (checks GitHub Releases every 6h and restarts automatically)")
		}
		if info.PID > 0 {
			fmt.Printf("  Status: running (pid %d)\n", info.PID)
		}

	case "uninstall":
		if err := service.Uninstall(); err != nil {
			fatal(err)
		}
		fmt.Println("Uninstalled slack-rex OS service.")

	case "restart":
		if err := service.Restart(); err != nil {
			fatal(err)
		}
		fmt.Println("Restarted slack-rex service.")

	case "status":
		fs := flag.NewFlagSet("service status", flag.ExitOnError)
		asJSON := fs.Bool("json", false, "Output JSON")
		_ = fs.Parse(subArgs)

		info, err := service.Status()
		if err != nil && !info.Installed {
			fatal(err)
		}
		if *asJSON {
			printJSON(info)
			return
		}
		state := "not installed"
		if info.Installed && info.Running {
			state = fmt.Sprintf("running (pid %d)", info.PID)
		} else if info.Installed {
			state = "installed (stopped)"
		}
		fmt.Printf("slack-rex service [%s]: %s\n", info.Manager, state)
		fmt.Printf("  Unit:   %s\n", info.UnitPath)
		if info.BinPath != "" {
			fmt.Printf("  Binary: %s\n", info.BinPath)
		}
		if info.LogPath != "" {
			fmt.Printf("  Logs:   %s\n", info.LogPath)
		}

	default:
		fmt.Fprintf(os.Stderr, "unknown service command %q (expected install, uninstall, restart, status)\n", sub)
		os.Exit(2)
	}
}

func runUpdate(paths config.Paths, args []string) {
	fs := flag.NewFlagSet("update", flag.ExitOnError)
	checkOnly := fs.Bool("check", false, "Only check whether a newer release is available")
	force := fs.Bool("force", false, "Reinstall latest release even if already on the same version")
	asJSON := fs.Bool("json", false, "Output JSON")
	noRestart := fs.Bool("no-restart", false, "Do not restart the daemon after updating")
	_ = fs.Parse(args)

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	res, err := updater.Apply(ctx, updater.Options{
		CheckOnly: *checkOnly,
		Force:     *force,
	})
	if err != nil {
		fatal(err)
	}

	restarted := ""
	if res.Updated && !*noRestart {
		if info, serr := service.Status(); serr == nil && info.Installed {
			if rerr := service.Restart(); rerr != nil {
				fmt.Fprintf(os.Stderr, "warning: updated binary but failed to restart %s service: %v\n", info.Manager, rerr)
			} else {
				restarted = info.Manager
			}
		} else {
			// Restart standalone detached daemon if one was running.
			cl := rpc.NewClient(paths.SocketPath)
			pctx, pcancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			wasRunning := cl.Ping(pctx)
			pcancel()
			if wasRunning {
				stopUnmanagedDaemon(paths)
				ensureDaemonRunning(paths)
				restarted = "daemon"
			}
		}
	}

	if *asJSON {
		printJSON(res)
		return
	}
	if *checkOnly {
		if res.Available {
			fmt.Printf("Update available: %s -> %s (%s)\nRun `slack-rex update` to install.\n", res.CurrentVersion, res.LatestVersion, res.ReleaseURL)
		} else {
			fmt.Printf("Up to date (%s; latest release is %s)\n", res.CurrentVersion, res.LatestVersion)
		}
		return
	}
	if !res.Updated {
		fmt.Printf("Already up to date (%s).\n", res.CurrentVersion)
		return
	}
	fmt.Printf("Updated slack-rex %s -> %s (%s)\n", res.CurrentVersion, res.LatestVersion, res.BinaryPath)
	if restarted != "" {
		fmt.Printf("Restarted %s service — open Rex TUI sessions will reconnect automatically.\n", restarted)
	}
}

func runCloud(paths config.Paths, args []string) {
	if len(args) == 0 {
		fmt.Println("Usage: slack-rex cloud <setup|push|pull|status> [flags]")
		os.Exit(2)
	}
	sub := args[0]
	subArgs := args[1:]

	switch sub {
	case "setup":
		fs := flag.NewFlagSet("cloud setup", flag.ExitOnError)
		useICloud := fs.Bool("icloud", false, "Sync snapshots to iCloud Drive (macOS)")
		useGDrive := fs.Bool("gdrive", false, "Sync snapshots to Google Drive (macOS)")
		customDir := fs.String("dir", "", "Sync snapshots to a custom folder (Dropbox, Syncthing, NAS, etc.)")
		intervalM := fs.Int("interval", 15, "Snapshot interval in minutes")
		disable := fs.Bool("disable", false, "Disable cloud snapshot sync")
		_ = fs.Parse(subArgs)

		cfg, err := config.Load(paths.ConfigPath)
		if err != nil {
			fatal(err)
		}
		if *disable {
			cfg.CloudSyncDir = ""
			if err := config.Save(paths.ConfigPath, cfg); err != nil {
				fatal(err)
			}
			fmt.Println("Disabled cloud snapshot sync.")
			return
		}

		dir := strings.TrimSpace(*customDir)
		switch {
		case *useICloud:
			d, ok := config.DetectICloudDir()
			if !ok {
				fatal(fmt.Errorf("iCloud Drive folder not found; pass --dir <path> explicitly"))
			}
			dir = d
		case *useGDrive:
			d, ok := config.DetectGoogleDriveDir()
			if !ok {
				fatal(fmt.Errorf("Google Drive folder not found under ~/Library/CloudStorage; pass --dir <path> explicitly"))
			}
			dir = d
		}
		if dir == "" {
			fatal(fmt.Errorf("specify --icloud, --gdrive, --dir <path>, or --disable"))
		}
		if strings.HasPrefix(dir, "~/") {
			if home, herr := os.UserHomeDir(); herr == nil {
				dir = filepath.Join(home, dir[2:])
			}
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			fatal(err)
		}
		cfg.CloudSyncDir = dir
		if *intervalM > 0 {
			cfg.CloudSyncIntervalM = *intervalM
		}
		if err := config.Save(paths.ConfigPath, cfg); err != nil {
			fatal(err)
		}
		fmt.Printf("Configured safe SQLite snapshot sync -> %s (every %dm)\n", dir, cfg.CloudSyncIntervalM)
		fmt.Println("Note: credentials stay in macOS Keychain and are never written to cloud storage.")
		fmt.Println("Warning: cache-snapshot.db stores cached Slack messages, DMs, and drafts in plaintext in your chosen cloud folder.")
		// Sync config to running daemon and perform an initial snapshot right away.
		cl := rpc.NewClient(paths.SocketPath)
		_ = cl.Call(context.Background(), "config_set", cfg, nil)
		var res map[string]any
		if err := cl.Call(context.Background(), "cloud_sync", map[string]string{"action": "push"}, &res); err == nil {
			fmt.Printf("Saved initial snapshot: %v\n", res["path"])
		}
		if info, serr := service.Status(); serr == nil && info.Installed {
			_ = service.Restart()
		}

	case "push", "pull":
		fs := flag.NewFlagSet("cloud "+sub, flag.ExitOnError)
		customDir := fs.String("dir", "", "Override configured cloud sync folder")
		_ = fs.Parse(subArgs)

		cl := rpc.NewClient(paths.SocketPath)
		var res map[string]any
		if err := cl.Call(context.Background(), "cloud_sync", map[string]string{"action": sub, "dir": *customDir}, &res); err != nil {
			fatal(err)
		}
		if sub == "push" {
			fmt.Printf("Saved compacted snapshot to %v\n", res["path"])
		} else {
			fmt.Printf("Merged snapshot from %v (%v)\n", res["path"], res["imported"])
		}

	case "status":
		cfg, err := config.Load(paths.ConfigPath)
		if err != nil {
			fatal(err)
		}
		if cfg.CloudSyncDir == "" {
			fmt.Println("Cloud snapshot sync: disabled")
			if d, ok := config.DetectICloudDir(); ok {
				fmt.Printf("  Detected iCloud Drive: %s (enable with `slack-rex cloud setup --icloud`)\n", d)
			}
			if d, ok := config.DetectGoogleDriveDir(); ok {
				fmt.Printf("  Detected Google Drive: %s (enable with `slack-rex cloud setup --gdrive`)\n", d)
			}
			return
		}
		interval := cfg.CloudSyncIntervalM
		if interval <= 0 {
			interval = 15
		}
		snapPath := filepath.Join(cfg.CloudSyncDir, "cache-snapshot.db")
		fmt.Printf("Cloud snapshot sync: enabled (every %dm)\n", interval)
		fmt.Printf("  Folder:   %s\n", cfg.CloudSyncDir)
		if info, err := os.Stat(snapPath); err == nil {
			fmt.Printf("  Snapshot: %s (%d KB, updated %s)\n", snapPath, info.Size()/1024, info.ModTime().Format(time.RFC3339))
		} else {
			fmt.Printf("  Snapshot: not created yet (run `slack-rex cloud push`)\n")
		}

	default:
		fmt.Fprintf(os.Stderr, "unknown cloud command %q (expected setup, push, pull, status)\n", sub)
		os.Exit(2)
	}
}

func runMCP(paths config.Paths, args []string) {
	fs := flag.NewFlagSet("mcp", flag.ExitOnError)
	var opts mcp.Options
	fs.BoolVar(&opts.AllowSend, "allow-send", false, "Expose slack_send and slack_react")
	fs.BoolVar(&opts.AllowSectionEdits, "allow-section-edits", false, "Expose slack_section_edit")
	_ = fs.Parse(args)
	if agentMode() && (opts.AllowSend || opts.AllowSectionEdits) {
		fatal(fmt.Errorf("%s restricts MCP to read and draft access", agentModeEnv))
	}

	// Ensure the local daemon is running (silently, never writing to stdout which carries MCP JSON-RPC).
	ensureDaemonRunning(paths)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cl := rpc.NewClient(paths.AgentSocket(opts))
	srv := mcp.NewServer(cl, opts)
	if err := srv.ServeStdio(ctx, os.Stdin, os.Stdout); err != nil && ctx.Err() == nil {
		fmt.Fprintf(os.Stderr, "slack-rex mcp: %v\n", termtext.Sanitize(err.Error()))
		os.Exit(1)
	}
}

func runJump(paths config.Paths, args []string) {
	fs := flag.NewFlagSet("jump", flag.ExitOnError)
	team := fs.String("team", "", "Workspace team ID")
	channel := fs.String("channel", "", "Channel or DM ID/name to open")
	threadTS := fs.String("thread", "", "Optional thread root timestamp")
	msgTS := fs.String("ts", "", "Optional specific message timestamp to highlight")
	triage := fs.Bool("triage", false, "Open Priority Triage queue in the running TUI")
	noFocus := fs.Bool("no-focus", false, "Do not activate/focus Rex or terminal app")
	_ = fs.Parse(args)

	ch := strings.TrimSpace(*channel)
	if ch == "" && fs.NArg() > 0 {
		ch = strings.TrimSpace(fs.Arg(0))
	}
	if !*triage && ch == "" {
		fatal(fmt.Errorf("usage: slack-rex jump --channel <id|name> [--team <id>] [--thread <ts>] [--ts <ts>] | --triage"))
	}

	cl := rpc.NewClient(paths.SocketPath)
	params := rpc.NavigateParams{
		TeamID:    strings.TrimSpace(*team),
		ChannelID: ch,
		ThreadTS:  strings.TrimSpace(*threadTS),
		MessageTS: strings.TrimSpace(*msgTS),
		Triage:    *triage,
	}

	callNav := func() (rpc.NavigateResult, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		var res rpc.NavigateResult
		err := cl.Call(ctx, "navigate", params, &res)
		return res, err
	}

	res, err := callNav()
	if !*noFocus {
		focusSlackHostApp()
	}
	if err != nil || res.Delivered == 0 {
		// If focusing Rex just created the Slack session, wait briefly for the TUI to subscribe and deliver the jump.
		for i := 0; i < 16; i++ {
			time.Sleep(250 * time.Millisecond)
			if r2, e2 := callNav(); e2 == nil && r2.Delivered > 0 {
				return
			}
		}
		if err != nil {
			fatal(err)
		}
	}
}

func focusSlackHostApp() {
	if runtime.GOOS != "darwin" {
		return
	}
	// If Rex is installed/running, switch its macOS app client directly to the Slack session.
	if rexBin := rex.FindBin(); rexBin != "" {
		if sessionID := findSlackRexSessionID(rexBin); sessionID != "" {
			if clientID := findRexAppClientID(rexBin); clientID != "" {
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				_ = exec.CommandContext(ctx, rexBin, "-C", clientID, "do", "session.select", "session_id="+sessionID).Run()
				cancel()
			}
		}
	}
	if _, err := os.Stat("/Applications/Rex.app"); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = exec.CommandContext(ctx, "open", "-a", "Rex").Run()
		cancel()
		return
	}
	// Standalone fallback: activate a common macOS terminal if running.
	for _, app := range []string{"Ghostty", "WezTerm", "kitty", "iTerm", "Terminal"} {
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		err := exec.CommandContext(ctx, "pgrep", "-x", app).Run()
		cancel()
		if err == nil {
			ctx2, cancel2 := context.WithTimeout(context.Background(), 2*time.Second)
			_ = exec.CommandContext(ctx2, "open", "-a", app).Run()
			cancel2()
			return
		}
	}
}

func findSlackRexSessionID(rexBin string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, rexBin, "session", "list", "--json").Output()
	if err != nil {
		return ""
	}
	var payload struct {
		Sessions []struct {
			SessionID string `json:"session_id"`
			Label     string `json:"label"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(out, &payload); err != nil {
		return ""
	}
	for _, s := range payload.Sessions {
		if strings.EqualFold(strings.TrimSpace(s.Label), "slack") {
			return s.SessionID
		}
	}
	return ""
}

func findRexAppClientID(rexBin string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, rexBin, "client", "list", "--json").Output()
	if err != nil {
		return ""
	}
	var payload struct {
		Clients []struct {
			ClientID string `json:"client_id"`
			Info     struct {
				Kind     string `json:"kind"`
				Platform string `json:"platform"`
			} `json:"info"`
		} `json:"clients"`
	}
	if err := json.Unmarshal(out, &payload); err != nil {
		return ""
	}
	var fallback string
	for _, c := range payload.Clients {
		if c.Info.Kind == "app" {
			if c.Info.Platform == "macos" {
				return c.ClientID
			}
			if fallback == "" {
				fallback = c.ClientID
			}
		}
	}
	return fallback
}

func runZen(paths config.Paths, args []string) {
	fs := flag.NewFlagSet("zen", flag.ExitOnError)
	asJSON := fs.Bool("json", false, "Output JSON")
	_ = fs.Parse(args)

	cl := rpc.NewClient(paths.SocketPath)
	arg := ""
	if fs.NArg() > 0 {
		arg = strings.ToLower(strings.TrimSpace(fs.Arg(0)))
	}

	if arg == "" || arg == "status" {
		var st rpc.StatusResult
		if err := cl.Call(context.Background(), "status", nil, &st); err != nil {
			fatal(err)
		}
		if *asJSON {
			printJSON(map[string]any{"active": st.ZenActive, "until": st.ZenUntil})
			return
		}
		if !st.ZenActive {
			fmt.Println("Zen mode is off. Enable with: `slack-rex zen 30m`, `slack-rex zen 1h`, or `slack-rex zen on`")
			return
		}
		if st.ZenUntil > 0 {
			rem := time.Until(time.Unix(st.ZenUntil, 0)).Round(time.Minute)
			fmt.Printf("🧘 Zen mode active (%s remaining — ends %s)\n", rem, time.Unix(st.ZenUntil, 0).Format("15:04"))
		} else {
			fmt.Println("🧘 Zen mode active (indefinite — run `slack-rex zen off` to resume)")
		}
		return
	}

	var params rpc.ZenSetParams
	switch arg {
	case "off", "end", "stop", "0":
		params.Off = true
	case "on", "indefinite", "forever":
		params.Indefinite = true
	case "tomorrow":
		now := time.Now()
		tom := time.Date(now.Year(), now.Month(), now.Day()+1, 9, 0, 0, 0, now.Location())
		params.Until = tom.Unix()
	default:
		d, err := time.ParseDuration(arg)
		if err != nil || d <= 0 {
			fatal(fmt.Errorf("invalid zen duration %q (use e.g. 30m, 1h, 2h, tomorrow, on, off)", arg))
		}
		params.DurationS = int(d.Seconds())
	}

	var res rpc.ZenResult
	if err := cl.Call(context.Background(), "zen_set", params, &res); err != nil {
		fatal(err)
	}
	if *asJSON {
		printJSON(res)
		return
	}
	if !res.Active {
		fmt.Printf("Zen mode ended. %d missed item(s) (%d urgent) — run `slack-rex jump --triage` or press T in slack-rex.\n", res.Missed, res.Urgent)
		return
	}
	if res.Until > 0 {
		fmt.Printf("🧘 Zen mode enabled until %s (notifications & Rex pills paused)\n", time.Unix(res.Until, 0).Format("15:04"))
	} else {
		fmt.Println("🧘 Zen mode enabled indefinitely (notifications & Rex pills paused)")
	}
}

func runTriage(paths config.Paths, args []string) {
	fs := flag.NewFlagSet("triage", flag.ExitOnError)
	team := fs.String("team", "", "Filter by workspace team ID")
	asJSON := fs.Bool("json", false, "Output JSON")
	_ = fs.Parse(args)

	cl := rpc.NewClient(paths.SocketPath)
	var items []store.TriageItem
	if err := cl.Call(context.Background(), "triage", rpc.TriageParams{TeamID: *team}, &items); err != nil {
		fatal(err)
	}
	if *asJSON {
		printJSON(items)
		return
	}
	if len(items) == 0 {
		fmt.Println("✨ All caught up — no missed Slack messages to triage.")
		return
	}
	for _, it := range items {
		reasons := termtext.Sanitize(strings.Join(it.Reasons, ", "))
		fmt.Printf("[%s %-12s %3d] %-24s (%s)  %s\n", termtext.Sanitize(it.Tier), termtext.Sanitize(it.TierLabel), it.Score, termtext.Sanitize(it.ChannelName), reasons, termtext.Sanitize(it.Preview))
	}
}
