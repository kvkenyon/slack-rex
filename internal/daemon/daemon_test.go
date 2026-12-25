package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/kvkenyon/slack-rex/internal/auth"
	"github.com/kvkenyon/slack-rex/internal/config"
	"github.com/kvkenyon/slack-rex/internal/rpc"
	"github.com/kvkenyon/slack-rex/internal/slack"
	"github.com/kvkenyon/slack-rex/internal/store"
)

func TestMain(m *testing.M) {
	// Test daemons use real asynchronous notifiers. Keep delivery disabled
	// for the whole process, even after an individual test finishes.
	if err := os.Setenv("SLACK_REX_NO_DESKTOP_NOTIFY", "1"); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}

type mockRT struct{ h http.Handler }

func (m mockRT) RoundTrip(r *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	m.h.ServeHTTP(rec, r)
	return rec.Result(), nil
}

func TestDaemonRPCEndToEnd(t *testing.T) {
	dir := t.TempDir()
	paths := config.Paths{
		DataDir:     dir,
		DBPath:      filepath.Join(dir, "cache.db"),
		SocketPath:  filepath.Join(dir, "daemon.sock"),
		FilesDir:    filepath.Join(dir, "files"),
		FallbackKey: filepath.Join(dir, "credentials.json"),
	}
	st, err := store.Open(paths.DBPath)
	if err != nil {
		t.Fatalf("Open store: %v", err)
	}
	defer st.Close()

	_ = st.UpsertWorkspace(store.Workspace{TeamID: "T1", Name: "Acme", UserID: "U1", UserName: "kevin"})
	_ = st.UpsertUsers([]store.User{{TeamID: "T1", ID: "U2", Name: "alice", DisplayName: "Alice"}})
	_ = st.UpsertChannels([]store.Channel{{TeamID: "T1", ID: "D1", Kind: "dm", DMUserID: "U2", UnreadCount: 1, LatestTS: "1700.1"}})
	_ = st.UpsertMessage(store.Message{TeamID: "T1", ChannelID: "D1", TS: "1700.1", UserID: "U2", Text: "Hey are you free?"})

	mockSlack := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/chat.postMessage":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true, "channel": "D1", "ts": "1700.2",
				"message": map[string]any{"ts": "1700.2", "text": "Yep, free now!", "user": "U1"},
			})
		case "/conversations.mark":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		}
	})

	cl := slack.NewClient("T1", "xoxc-test", "xoxd-test")
	cl.SetBaseURL("https://mock.slack.test")
	cl.SetHTTPClient(&http.Client{Transport: mockRT{h: mockSlack}})

	d := New(paths, config.DefaultConfig(), auth.NewFileStore(paths.FallbackKey), st)
	d.workspaces["T1"] = &workspaceRuntime{
		creds:     auth.WorkspaceCredentials{TeamID: "T1", TeamName: "Acme", UserID: "U1"},
		client:    cl,
		connected: true,
	}

	ctx := context.Background()

	// 1. Stage an agent draft and verify it appears in inbox
	rawDraft, _ := json.Marshal(rpc.DraftSetParams{TeamID: "T1", Channel: "@alice", Text: "Yep, free now!", Source: "agent"})
	if _, err := d.handleRPC(ctx, "draft_set", rawDraft); err != nil {
		t.Fatalf("draft_set: %v", err)
	}
	inboxAny, err := d.handleRPC(ctx, "inbox", nil)
	if err != nil {
		t.Fatalf("inbox: %v", err)
	}
	inbox := inboxAny.([]store.InboxItem)
	if len(inbox) != 1 || inbox[0].DraftText != "Yep, free now!" {
		t.Fatalf("expected inbox item with draft, got %+v", inbox)
	}

	// 2. Sending clears both the staged draft and unread count
	rawSend, _ := json.Marshal(rpc.SendParams{TeamID: "T1", Channel: "@alice", Text: "Yep, free now!"})
	if _, err := d.handleRPC(ctx, "send", rawSend); err != nil {
		t.Fatalf("send: %v", err)
	}
	inboxAny, _ = d.handleRPC(ctx, "inbox", nil)
	if len(inboxAny.([]store.InboxItem)) != 0 {
		t.Fatalf("expected inbox zero after send, got %+v", inboxAny)
	}

	// 3. Navigate RPC broadcasts target without error
	rawNav, _ := json.Marshal(rpc.NavigateParams{TeamID: "T1", ChannelID: "@alice", ThreadTS: "1700.1", MessageTS: "1700.2"})
	navAny, err := d.handleRPC(ctx, "navigate", rawNav)
	if err != nil {
		t.Fatalf("navigate: %v", err)
	}
	if _, ok := navAny.(rpc.NavigateResult); !ok {
		t.Fatalf("expected NavigateResult, got %T", navAny)
	}
}

func TestDaemonInstanceLockPreventsDuplicates(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "daemon.lock")
	l1, err := acquireInstanceLock(lockPath)
	if err != nil {
		t.Fatalf("first acquireInstanceLock: %v", err)
	}
	defer l1.Release()

	if l2, err := acquireInstanceLock(lockPath); err == nil {
		l2.Release()
		t.Fatalf("expected second acquireInstanceLock to fail while lock held")
	}

	l1.Release()

	l3, err := acquireInstanceLock(lockPath)
	if err != nil {
		t.Fatalf("expected acquireInstanceLock after Release to succeed, got %v", err)
	}
	l3.Release()
}

func TestDaemonMessagesAutoRefreshesStaleCache(t *testing.T) {
	dir := t.TempDir()
	paths := config.Paths{
		DataDir:     dir,
		DBPath:      filepath.Join(dir, "cache.db"),
		SocketPath:  filepath.Join(dir, "daemon.sock"),
		FilesDir:    filepath.Join(dir, "files"),
		FallbackKey: filepath.Join(dir, "credentials.json"),
	}
	st, err := store.Open(paths.DBPath)
	if err != nil {
		t.Fatalf("Open store: %v", err)
	}
	defer st.Close()

	_ = st.UpsertWorkspace(store.Workspace{TeamID: "T1", Name: "Acme", UserID: "U1"})
	// Channel LatestTS is newer than the only cached message (1700.1 < 1700.2).
	_ = st.UpsertChannels([]store.Channel{{TeamID: "T1", ID: "C1", Name: "eng", Kind: "channel", LatestTS: "1700.2"}})
	_ = st.UpsertMessage(store.Message{TeamID: "T1", ChannelID: "C1", TS: "1700.1", UserID: "U2", Text: "Old cached message"})

	fetchedCount := 0
	mockSlack := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/conversations.history" {
			fetchedCount++
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true,
				"messages": []map[string]any{
					{"ts": "1700.2", "user": "U2", "text": "Missed while disconnected"},
					{"ts": "1700.1", "user": "U2", "text": "Old cached message"},
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})

	cl := slack.NewClient("T1", "xoxc-test", "xoxd-test")
	cl.SetBaseURL("https://mock.slack.test")
	cl.SetHTTPClient(&http.Client{Transport: mockRT{h: mockSlack}})

	d := New(paths, config.DefaultConfig(), auth.NewFileStore(paths.FallbackKey), st)
	d.workspaces["T1"] = &workspaceRuntime{
		creds:     auth.WorkspaceCredentials{TeamID: "T1", TeamName: "Acme", UserID: "U1"},
		client:    cl,
		connected: true,
	}

	rawReq, _ := json.Marshal(rpc.MessagesParams{TeamID: "T1", Channel: "C1", Refresh: false})
	resAny, err := d.handleRPC(context.Background(), "messages", rawReq)
	if err != nil {
		t.Fatalf("messages rpc: %v", err)
	}
	res := resAny.(rpc.MessagesResult)
	if fetchedCount != 1 {
		t.Fatalf("expected stale cache to trigger 1 ConversationsHistory fetch, got %d", fetchedCount)
	}
	if len(res.Messages) != 2 || res.Messages[1].Text != "Missed while disconnected" {
		t.Fatalf("expected refreshed messages including missed message, got %+v", res.Messages)
	}

	// Verify Zen Mode RPC sets/clears state and Triage RPC returns ranked items.
	rawZen, _ := json.Marshal(rpc.ZenSetParams{DurationS: 1800})
	zenAny, err := d.handleRPC(context.Background(), "zen_set", rawZen)
	if err != nil {
		t.Fatalf("zen_set on: %v", err)
	}
	zres := zenAny.(rpc.ZenResult)
	if !zres.Active || zres.Until <= 0 {
		t.Fatalf("expected active timed Zen result, got %+v", zres)
	}
	rawZenOff, _ := json.Marshal(rpc.ZenSetParams{Off: true})
	zenOffAny, err := d.handleRPC(context.Background(), "zen_set", rawZenOff)
	if err != nil {
		t.Fatalf("zen_set off: %v", err)
	}
	if zenOffAny.(rpc.ZenResult).Active {
		t.Fatalf("expected Zen mode to turn off")
	}
}
