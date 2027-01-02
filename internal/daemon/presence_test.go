package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/kvkenyon/slack-rex/internal/config"
	"github.com/kvkenyon/slack-rex/internal/rpc"
	"github.com/kvkenyon/slack-rex/internal/slack"
)

// fakeSlack is the far end of the daemon's Slack websocket.
type fakeSlack struct {
	frames chan string // type of each frame the daemon sent
	push   chan string // raw frames to send to the daemon; dropConnection hangs up instead
}

const dropConnection = ""

func newPresenceDaemon(t *testing.T) (*Daemon, *fakeSlack) {
	t.Helper()
	fake := &fakeSlack{frames: make(chan string, 64), push: make(chan string)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := (&websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		go func() {
			for raw := range fake.push {
				if raw == dropConnection {
					conn.Close()
					return
				}
				_ = conn.WriteMessage(websocket.TextMessage, []byte(raw))
			}
		}()
		for {
			var frame struct{ Type string }
			if conn.ReadJSON(&frame) != nil {
				return
			}
			fake.frames <- frame.Type
		}
	}))
	t.Cleanup(srv.Close)

	d, _, _ := newTestDaemon(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "primary_websocket_url": "ws" + strings.TrimPrefix(srv.URL, "http")})
	}))
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	rt := d.workspaces["T1"]
	rt.connected = false
	rt.creds.Token, rt.creds.Cookie = "xoxc-test", "xoxd-test"
	rt.stream = slack.NewStream(rt.client, d.onSlackEvent, nil)
	go rt.stream.Run(ctx)
	fake.push <- `{"type":"hello"}`
	select {
	case <-d.presenceWake: // consumed here so that later wakes are the test's own
	case <-time.After(5 * time.Second):
		t.Fatal("connecting did not re-evaluate presence")
	}
	return d, fake
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func workspaceStatus(t *testing.T, d *Daemon) rpc.WorkspaceStatus {
	t.Helper()
	res, err := d.handleRPC(context.Background(), "status", nil)
	if err != nil {
		t.Fatal(err)
	}
	return res.(rpc.StatusResult).Workspaces[0]
}

// signalsAt reports whether Slack is told the user is active when presence is evaluated at now.
// The presence_sub that follows marks the end of what signalPresence sent.
func (f *fakeSlack) signalsAt(t *testing.T, d *Daemon, now time.Time) bool {
	t.Helper()
	d.signalPresence(now)
	d.workspaces["T1"].stream.SubscribePresence([]string{"U1"})
	var got []string
	for {
		select {
		case typ := <-f.frames:
			if typ == "presence_query" {
				return slices.Contains(got, "tickle")
			}
			got = append(got, typ)
		case <-time.After(5 * time.Second):
			t.Fatalf("daemon went quiet after %v", got)
		}
	}
}

func setConfig(t *testing.T, d *Daemon, change func(*config.Config)) {
	t.Helper()
	d.mu.RLock()
	cfg := d.cfg
	d.mu.RUnlock()
	change(&cfg)
	raw, _ := json.Marshal(cfg)
	if _, err := d.handleRPC(context.Background(), "config_set", raw); err != nil {
		t.Fatal(err)
	}
}

func TestPresenceWhileInUse(t *testing.T) {
	d, fake := newPresenceDaemon(t)
	now := time.Now()
	if fake.signalsAt(t, d, now) {
		t.Error("shown as active before slack-rex was used")
	}
	if _, err := d.handleRPC(context.Background(), "activity", nil); err != nil {
		t.Fatal(err)
	}
	if !fake.signalsAt(t, d, now.Add(9*time.Minute)) {
		t.Error("not kept active within the idle period")
	}
	if fake.signalsAt(t, d, now.Add(-2*time.Hour)) {
		t.Error("active after the clock was set back")
	}
	if fake.signalsAt(t, d, now.Add(11*time.Minute)) {
		t.Error("kept active after the idle period")
	}
	setConfig(t, d, func(c *config.Config) { c.PresenceIdleM = 30 })
	if !fake.signalsAt(t, d, now.Add(29*time.Minute)) {
		t.Error("longer idle period ignored")
	}
	if fake.signalsAt(t, d, now.Add(31*time.Minute)) {
		t.Error("kept active after the longer idle period")
	}
}

func TestPresenceModesAndZen(t *testing.T) {
	d, fake := newPresenceDaemon(t)
	now := time.Now()
	setConfig(t, d, func(c *config.Config) { c.PresenceMode = config.PresenceAlways })
	if !fake.signalsAt(t, d, now) {
		t.Error("always: not active without use")
	}
	setConfig(t, d, func(c *config.Config) { c.ZenUntil = -1 })
	if fake.signalsAt(t, d, now) {
		t.Error("always: active during Zen Mode")
	}
	setConfig(t, d, func(c *config.Config) { c.ZenUntil = 0; c.PresenceMode = config.PresenceOff })
	d.noteUse(now)
	if fake.signalsAt(t, d, now) {
		t.Error("off: active after use")
	}

	// A TUI from before the upgrade saves a config without the presence settings.
	if _, err := d.handleRPC(context.Background(), "config_set", json.RawMessage(`{"notify_dms":true}`)); err != nil {
		t.Fatal(err)
	}
	if fake.signalsAt(t, d, now) {
		t.Error("off: turned back on by an older TUI")
	}
}

func TestRunSignalsWithoutWaitingForInterval(t *testing.T) {
	t.Setenv("TMPDIR", "/tmp") // macOS's own temp dir makes the socket path too long to bind
	t.Setenv("SLACK_REX_NO_UPDATE_CHECK", "1")
	t.Setenv("SLACK_REX_NO_EMBED", "1")
	d, fake := newPresenceDaemon(t)
	if err := d.authStore.Save(d.workspaces["T1"].creds); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- d.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	// Settings can't change until the daemon serves its socket.
	waitFor(t, "daemon socket", func() bool { return rpc.NewClient(d.paths.SocketPath).Ping(ctx) })

	expectSignal := func(after string) {
		t.Helper()
		select {
		case typ := <-fake.frames:
			if typ != "tickle" {
				t.Fatalf("got %q frame after %s, want tickle", typ, after)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("no signal after %s", after)
		}
	}
	if _, err := d.handleRPC(ctx, "activity", nil); err != nil {
		t.Fatal(err)
	}
	expectSignal("use")
	setConfig(t, d, func(c *config.Config) { c.PresenceMode = config.PresenceAlways })
	expectSignal("a settings change")
	fake.push <- dropConnection
	fake.push <- `{"type":"hello"}`
	expectSignal("a reconnect")
}

func TestStatusReportsPresenceFromSlack(t *testing.T) {
	d, fake := newPresenceDaemon(t)
	if got := workspaceStatus(t, d).Presence; got != "" {
		t.Fatalf("presence = %q before Slack reported it", got)
	}
	for _, want := range []string{"active", "away"} {
		fake.push <- `{"type":"presence_change","user":"U1","presence":"` + want + `"}`
		waitFor(t, want, func() bool { return workspaceStatus(t, d).Presence == want })
	}
}

func TestAgentsCannotSignalActivity(t *testing.T) {
	d, _, _ := newTestDaemon(t, nil)
	if _, err := d.handleAgentRPC(context.Background(), "activity", nil); err == nil {
		t.Fatal("agent socket accepted activity")
	}
}
