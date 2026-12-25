package daemon

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kvkenyon/slack-rex/internal/auth"
	"github.com/kvkenyon/slack-rex/internal/config"
	"github.com/kvkenyon/slack-rex/internal/rpc"
	"github.com/kvkenyon/slack-rex/internal/slack"
	"github.com/kvkenyon/slack-rex/internal/store"
)

func sectionDaemon(t *testing.T, db string, response string) *Daemon {
	t.Helper()
	st, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	d := New(config.Paths{}, config.DefaultConfig(), nil, st)
	cl := slack.NewClient("T1", "test", "test")
	cl.SetHTTPClient(&http.Client{Transport: mockRT{h: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/client.userBoot":
			io.WriteString(w, `{"ok":true,"channels":[{"id":"C1"}]}`)
		case "/api/users.channelSections.list":
			io.WriteString(w, response)
		default:
			io.WriteString(w, `{"ok":true}`)
		}
	})}})
	d.workspaces["T1"] = &workspaceRuntime{creds: auth.WorkspaceCredentials{TeamID: "T1", UserID: "U1"}, client: cl, stream: slack.NewStream(cl, nil, nil), connected: response != ""}
	return d
}

func readSections(t *testing.T, d *Daemon) map[string]rpc.SectionLayout {
	t.Helper()
	v, err := d.handleAgentRPC(context.Background(), "sections", json.RawMessage(`{"team_id":"T1"}`))
	if err != nil {
		t.Fatal(err)
	}
	return v.(map[string]rpc.SectionLayout)
}

const sampleSections = `{"ok":true,"channel_sections":[{"channel_section_id":"S1","type":"standard","name":"Focus","channel_ids_page":{"channel_ids":[]}}]}`

func TestSectionsVisibleBeforeDirectorySync(t *testing.T) {
	d := sectionDaemon(t, filepath.Join(t.TempDir(), "cache.db"), sampleSections)
	rt := d.workspaces["T1"]
	rt.connected = false
	var checked bool
	rt.client.SetHTTPClient(&http.Client{Transport: mockRT{h: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/client.userBoot":
			io.WriteString(w, `{"ok":true,"channels":[{"id":"C1"}]}`)
		case "/api/users.channelSections.list":
			io.WriteString(w, sampleSections)
		case "/api/users.list":
			checked = true
			layout := readSections(t, d)["T1"]
			if len(layout.Sections) != 1 || !layout.Editable {
				t.Errorf("expected one freshly loaded section during directory pagination, got %+v", layout)
			}
			io.WriteString(w, `{"ok":true,"members":[]}`)
		default:
			io.WriteString(w, `{"ok":true}`)
		}
	})}})
	d.syncWorkspace(t.Context(), rt)
	if !checked {
		t.Fatal("directory sync never started")
	}
}

func TestSectionsOfflineRestart(t *testing.T) {
	db := filepath.Join(t.TempDir(), "cache.db")
	d := sectionDaemon(t, db, sampleSections)
	d.syncWorkspace(context.Background(), d.workspaces["T1"])
	if got := readSections(t, d)["T1"]; !got.Editable || len(got.Sections) != 1 || got.Sections[0].Name != "Focus" {
		t.Fatalf("online: %+v", got)
	}
	d.store.Close()
	offline := sectionDaemon(t, db, "")
	if got := readSections(t, offline)["T1"]; got.Editable || len(got.Sections) != 1 || got.Sections[0].Name != "Focus" {
		t.Fatalf("offline: %+v", got)
	}
}

func TestSectionsRefreshOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name, response    string
		visible, editable bool
		count             int
	}{
		{"temporary", `{"ok":false,"error":"internal_error"}`, true, false, 1},
		{"incomplete", `{"ok":true}`, true, false, 1},
		{"unsupported", `{"ok":false,"error":"unknown_method"}`, false, false, 0},
		{"empty", `{"ok":true,"channel_sections":[]}`, true, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := sectionDaemon(t, filepath.Join(t.TempDir(), "cache.db"), tc.response)
			if err := d.store.ReplaceSections("T1", "U1", []store.Section{{ID: "S1", Type: "standard", Name: "Focus"}}); err != nil {
				t.Fatal(err)
			}
			d.syncWorkspace(context.Background(), d.workspaces["T1"])
			got, ok := readSections(t, d)["T1"]
			if ok != tc.visible || got.Editable != tc.editable || len(got.Sections) != tc.count {
				t.Fatalf("visible=%v layout=%+v", ok, got)
			}
		})
	}
}

func TestSectionsDelayedRefresh(t *testing.T) {
	d := sectionDaemon(t, filepath.Join(t.TempDir(), "cache.db"), sampleSections)
	rt := d.workspaces["T1"]
	started, release := make(chan struct{}), make(chan struct{})
	var first atomic.Bool
	rt.client.SetHTTPClient(&http.Client{Transport: mockRT{h: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/client.userBoot":
			io.WriteString(w, `{"ok":true,"channels":[{"id":"C1"}]}`)
		case "/api/users.channelSections.list":
			if first.CompareAndSwap(false, true) {
				close(started)
				<-release
				io.WriteString(w, sampleSections)
				return
			}
			io.WriteString(w, `{"ok":true,"channel_sections":[]}`)
		default:
			io.WriteString(w, `{"ok":true}`)
		}
	})}})
	var refreshes sync.WaitGroup
	refresh := func() { d.syncWorkspace(context.Background(), rt) }
	refreshes.Go(refresh)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		close(release)
		refreshes.Wait()
		t.Fatal("initial sync never requested sections")
	}
	time.AfterFunc(1500*time.Millisecond, func() { close(release) })
	refreshes.Go(refresh)
	refreshes.Wait()
	if got := readSections(t, d)["T1"]; !got.Editable || len(got.Sections) != 0 {
		t.Fatalf("delayed response restored a deleted section: %+v", got)
	}
}

func TestSectionsExternalChanges(t *testing.T) {
	db := filepath.Join(t.TempDir(), "cache.db")
	d := sectionDaemon(t, db, `{"ok":true,"channel_sections":[
	{"channel_section_id":"S1","type":"standard","name":"Before","next_channel_section_id":"S2","channel_ids_page":{"channel_ids":["C1"]}},
	{"channel_section_id":"S2","type":"standard","name":"Later","next_channel_section_id":"S3","channel_ids_page":{"channel_ids":[]}},
	{"channel_section_id":"S3","type":"standard","name":"Deleted","channel_ids_page":{"channel_ids":[]}}]}`)
	rt := d.workspaces["T1"]
	d.syncWorkspace(context.Background(), rt)
	if got := readSections(t, d)["T1"]; len(got.Sections) != 3 {
		t.Fatal(got)
	}
	rt.client.SetHTTPClient(&http.Client{Transport: mockRT{h: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"ok":true,"channel_sections":[
	{"channel_section_id":"S2","type":"standard","name":"Later","next_channel_section_id":"S1","channel_ids_page":{"channel_ids":["C1"]}},
	{"channel_section_id":"S1","type":"standard","name":"After","channel_ids_page":{"channel_ids":[]}}]}`)
	})}})
	stop := watchTestSections(t, d, rt, time.Hour)
	d.onSlackEvent(slack.StreamEvent{TeamID: "T1", Type: "sections_changed"})
	want := []store.Section{{ID: "S2", Type: "standard", Name: "Later", ChannelIDs: []string{"C1"}}, {ID: "S1", Type: "standard", Name: "After", ChannelIDs: []string{}}}
	for until := time.Now().Add(2 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		got := readSections(t, d)["T1"]
		if reflect.DeepEqual(got.Sections, want) {
			break
		}
		if time.Now().After(until) {
			t.Fatalf("external update missing: %+v", got)
		}
	}
	stop()
	d.store.Close()
	if got := readSections(t, sectionDaemon(t, db, ""))["T1"]; !reflect.DeepEqual(got.Sections, want) {
		t.Fatal(got)
	}
}

func watchTestSections(t *testing.T, d *Daemon, rt *workspaceRuntime, interval time.Duration) func() {
	rt.ctx, rt.cancel = context.WithCancel(t.Context())
	rt.sectionUpdates = make(chan struct{}, 1)
	done := make(chan struct{})
	go func() { defer close(done); d.watchSections(rt, interval) }()
	stop := func() { rt.cancel(); <-done }
	t.Cleanup(stop)
	return stop
}

func TestSectionsDisconnectAndReconcile(t *testing.T) {
	d := sectionDaemon(t, filepath.Join(t.TempDir(), "cache.db"), sampleSections)
	rt := d.workspaces["T1"]
	d.syncWorkspace(context.Background(), rt)
	other := sectionDaemon(t, filepath.Join(t.TempDir(), "other.db"), sampleSections).workspaces["T1"]
	other.creds.TeamID = "T2"
	d.workspaces["T2"] = other
	d.onSlackEvent(slack.StreamEvent{TeamID: "T1", Type: "disconnected"})
	watchTestSections(t, d, rt, time.Hour)
	watchTestSections(t, d, other, 50*time.Millisecond)
	for until := time.Now().Add(2 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		v, err := d.handleAgentRPC(context.Background(), "sections", json.RawMessage(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		layouts := v.(map[string]rpc.SectionLayout)
		if layouts["T2"].Editable && len(layouts["T2"].Sections) == 1 {
			if got := layouts["T1"]; !got.Editable || len(got.Sections) != 1 {
				t.Fatalf("disconnected workspace: %+v", got)
			}
			break
		}
		if time.Now().After(until) {
			t.Fatalf("missing periodic refresh: %+v", layouts)
		}
	}
	d.setAuthError("T1", "expired")
	d.onSlackEvent(slack.StreamEvent{TeamID: "T1", Type: "connected"})
	if got := readSections(t, d)["T1"]; got.Editable {
		t.Fatal("stale layout editable before reconnect sync")
	}
	d.syncWorkspace(t.Context(), rt)
	if got := readSections(t, d)["T1"]; !got.Editable {
		t.Fatal("still offline after reconnect sync")
	}
}

func TestSectionsCacheEffectivePreferences(t *testing.T) {
	db := filepath.Join(t.TempDir(), "cache.db")
	d := editFixture(t, db, func(path string) string {
		switch path {
		case "/api/users.channelSections.list":
			return `{"ok":true,"channel_sections":[{"channel_section_id":"S1","type":"standard","name":"Focus","channel_ids_page":{"channel_ids":[]}},{"channel_section_id":"S2","type":"direct_messages"}]}`
		case "/api/users.prefs.get":
			return `{"ok":true,"prefs":{"channel_sections":{"S1":{"sidebar":"all","c":"1","secret":"ignored"}},"sidebar_behavior":"show_mentions_only","channel_sort":"recent_dms"}}`
		}
		return `{"ok":true}`
	})
	d.store.Close()
	got := readSections(t, sectionDaemon(t, db, ""))["T1"]
	want := []store.Section{{ID: "S1", Type: "standard", Name: "Focus", ChannelIDs: []string{}, Sort: "alphabetical", Filter: "mentions"}, {ID: "S2", Type: "direct_messages", Sort: "recent", Filter: "unread"}}
	if got.Editable || !reflect.DeepEqual(got.Sections, want) {
		t.Fatalf("cached layout %+v", got)
	}
}

func TestSectionSortReconcilesWithoutStream(t *testing.T) {
	var recent atomic.Bool
	d := editFixture(t, filepath.Join(t.TempDir(), "cache.db"), func(path string) string {
		switch path {
		case "/api/users.channelSections.list":
			return sampleSections
		case "/api/users.prefs.get":
			if recent.Load() {
				return `{"ok":true,"prefs":{"channel_sections":{"S1":{"sort":"recent"}}}}`
			}
			return `{"ok":true,"prefs":{"channel_sections":{"S1":{"sort":"default"}}}}`
		}
		return `{"ok":true}`
	})
	rt := d.workspaces["T1"]
	if got := readSections(t, d)["T1"].Sections[0].Sort; got != "alphabetical" {
		t.Fatal(got)
	}
	d.onSlackEvent(slack.StreamEvent{TeamID: "T1", Type: "disconnected"})
	recent.Store(true)
	watchTestSections(t, d, rt, 20*time.Millisecond)
	for until := time.Now().Add(time.Second); ; time.Sleep(10 * time.Millisecond) {
		layout := readSections(t, d)["T1"]
		if !layout.Editable {
			t.Fatal("stream disconnect blocked HTTP section edits")
		}
		if layout.Sections[0].Sort == "recent" {
			return
		}
		if time.Now().After(until) {
			t.Fatalf("Desktop changed sort to recent, cache still has %q", layout.Sections[0].Sort)
		}
	}
}
