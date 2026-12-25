package daemon

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kvkenyon/slack-rex/internal/rpc"
	"github.com/kvkenyon/slack-rex/internal/slack"
	"github.com/kvkenyon/slack-rex/internal/store"
)

func editFixture(t *testing.T, db string, respond func(string) string) *Daemon {
	t.Helper()
	d := sectionDaemon(t, db, sampleSections)
	rt := d.workspaces["T1"]
	rt.client.SetHTTPClient(&http.Client{Transport: mockRT{h: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/client.userBoot":
			io.WriteString(w, `{"ok":true,"channels":[{"id":"C1"},{"id":"C2"}]}`)
		default:
			io.WriteString(w, respond(r.URL.Path))
		}
	})}})
	d.syncWorkspace(context.Background(), rt)
	return d
}

func TestSectionEditCreateLostResponse(t *testing.T) {
	db := filepath.Join(t.TempDir(), "cache.db")
	layout := `{"ok":true,"channel_sections":[]}`
	writes := 0
	d := editFixture(t, db, func(path string) string {
		switch path {
		case "/api/users.channelSections.list":
			return layout
		case "/api/users.channelSections.create":
			writes++
			layout = sampleSections
			return ""
		}
		return `{"ok":true}`
	})
	raw := json.RawMessage(`{"team_id":"T1","action":"create","name":"Focus"}`)
	ctx := context.Background()
	if _, err := d.handleAgentRPC(ctx, "section_edit", raw); err == nil {
		t.Fatal("agent allowed")
	}
	v, err := d.handleRPC(ctx, "section_edit", raw)
	if err != nil {
		t.Fatal(err)
	}
	if got := v.(rpc.SectionLayout); len(got.Sections) != 1 || got.Sections[0].ID != "S1" {
		t.Fatalf("%+v", got)
	}
	if writes != 1 {
		t.Fatal("automatic retry", writes)
	}
	// A second explicit create may use the same name. Without a new ID the
	// original section cannot confirm this second request.
	if _, err = d.handleRPC(ctx, "section_edit", raw); err == nil || writes != 2 {
		t.Fatalf("duplicate: %v, writes %d", err, writes)
	}
	d.store.Close()
	if got := readSections(t, sectionDaemon(t, db, ""))["T1"]; len(got.Sections) != 1 || got.Sections[0].ID != "S1" {
		t.Fatalf("restart: %+v", got)
	}
}

func TestSectionEditOffline(t *testing.T) {
	offline := false
	writes := 0
	d := editFixture(t, filepath.Join(t.TempDir(), "cache.db"), func(path string) string {
		if offline && path == "/api/users.channelSections.list" {
			return ""
		}
		if path == "/api/users.channelSections.create" {
			writes++
		}
		return sampleSections
	})
	rt := d.workspaces["T1"]
	rt.connected = false
	offline = true
	_, err := d.handleRPC(context.Background(), "section_edit", json.RawMessage(`{"team_id":"T1","action":"create","name":"Next"}`))
	rt.connected = true
	offline = false
	d.syncWorkspace(context.Background(), rt)
	if err == nil || writes != 0 {
		t.Fatalf("offline: %v, writes %d", err, writes)
	}
}

func TestSectionEditPartialMove(t *testing.T) {
	layout := sampleSections
	writes := 0
	d := editFixture(t, filepath.Join(t.TempDir(), "cache.db"), func(path string) string {
		switch path {
		case "/api/users.channelSections.list":
			return layout
		case "/api/users.channelSections.channels.bulkUpdate":
			writes++
			layout = strings.Replace(sampleSections, "[]", `["C1"]`, 1)
		}
		return `{"ok":true}`
	})
	move := func(ids string) error {
		_, err := d.handleRPC(context.Background(), "section_edit", json.RawMessage(`{"team_id":"T1","action":"move","section_id":"S1","channel_ids":`+ids+`}`))
		return err
	}
	if err := move(`["C1","foreign"]`); err == nil || writes != 0 {
		t.Fatal("foreign conversation accepted")
	}
	if err := move(`["C1","C2"]`); err == nil || !strings.Contains(err.Error(), "C2") || strings.Contains(err.Error(), "C1") {
		t.Fatalf("partial: %v", err)
	}
	if got := readSections(t, d)["T1"].Sections[0].ChannelIDs; len(got) != 1 || got[0] != "C1" {
		t.Fatal(got)
	}
	if err := move(`["C1"]`); err != nil || writes != 1 {
		t.Fatalf("repeated move: %v writes %d", err, writes)
	}
}

func TestSectionEditLifecycle(t *testing.T) {
	const star = `{"channel_section_id":"S2","type":"stars"}`
	const custom = `{"channel_section_id":"S1","type":"standard","name":"Focus","channel_ids_page":{"channel_ids":["C1"]}}`
	layout := func(items string) string { return `{"ok":true,"channel_sections":[` + items + `]}` }
	current := layout(star + "," + custom)
	updated := strings.Replace(custom, `"name":"Focus"`, `"name":"Deep","emoji":"brain"`, 1)
	writes := 0
	d := editFixture(t, filepath.Join(t.TempDir(), "cache.db"), func(path string) string {
		switch path {
		case "/api/stars.list":
			return `{"ok":true,"items":[]}`
		case "/api/users.channelSections.list":
			return current
		case "/api/users.channelSections.set":
			writes++
			switch writes {
			case 1:
				return `{"ok":false,"error":"restricted_action"}`
			case 2:
				current = layout(star + "," + updated)
			case 3:
				current = layout(updated + "," + star)
			}
		case "/api/users.channelSections.delete":
			writes++
			current = layout(star)
		}
		return `{"ok":true}`
	})
	edit := func(params string) error {
		_, err := d.handleRPC(context.Background(), "section_edit", json.RawMessage(`{"team_id":"T1",`+params+`}`))
		return err
	}
	for _, params := range []string{
		`"action":"update","section_id":"S2","name":"New"`,
		`"action":"update","section_id":"S1","emoji":" "`,
		`"action":"sort","section_id":"S1"`,
		`"action":"filter","section_id":"S1"`,
		`"action":"reorder","order":["S1"]`,
		`"action":"delete","section_id":"S2","confirm_count":0`,
		`"action":"delete","section_id":"S1","confirm_count":0`,
	} {
		if err := edit(params); err == nil || writes != 0 {
			t.Fatalf("unsafe edit %s", params)
		}
	}
	change := `"action":"update","section_id":"S1","name":"Deep","emoji":"brain"`
	if err := edit(change); err == nil || !strings.Contains(err.Error(), "restricted_action") || readSections(t, d)["T1"].Sections[1].Name != "Focus" {
		t.Fatalf("rejection: %v", err)
	}
	for _, params := range []string{change, `"action":"reorder","order":["S1","S2"]`, `"action":"delete","section_id":"S1","confirm_count":1`} {
		if err := edit(params); err != nil {
			t.Fatalf("%s: %v", params, err)
		}
	}
	if got := readSections(t, d)["T1"].Sections; len(got) != 1 || got[0].ID != "S2" || writes != 4 {
		t.Fatalf("%+v, writes %d", got, writes)
	}
}

func TestSectionEditUnconfirmedRename(t *testing.T) {
	layout := strings.Replace(sampleSections, "[]", `["C1"]`, 1)
	d := editFixture(t, filepath.Join(t.TempDir(), "cache.db"), func(path string) string {
		switch path {
		case "/api/users.channelSections.list":
			return layout
		case "/api/users.channelSections.set":
			layout = strings.Replace(sampleSections, "Focus", "Deep", 1)
		}
		return `{"ok":true}`
	})
	_, err := d.handleRPC(context.Background(), "section_edit", json.RawMessage(`{"team_id":"T1","action":"update","section_id":"S1","name":"Deep"}`))
	if err == nil || !strings.Contains(err.Error(), "refresh before retrying") {
		t.Fatalf("membership changed: %v", err)
	}
}

func TestSectionEditStarAndReturnToDefault(t *testing.T) {
	items := "[]"
	d := editFixture(t, filepath.Join(t.TempDir(), "cache.db"), func(path string) string {
		switch path {
		case "/api/users.channelSections.list":
			return `{"ok":true,"channel_sections":[{"channel_section_id":"S2","type":"stars"}]}`
		case "/api/stars.list":
			return `{"ok":true,"items":` + items + `}`
		case "/api/stars.add":
			items = `[{"type":"channel","channel":"C1"}]`
		case "/api/stars.remove":
			items = "[]"
		}
		return `{"ok":true}`
	})
	for _, dest := range []string{"S2", ""} {
		_, err := d.handleRPC(context.Background(), "section_edit", json.RawMessage(`{"team_id":"T1","action":"move","section_id":"`+dest+`","channel_ids":["C1"]}`))
		if err != nil || (dest == "") != (items == "[]") {
			t.Fatalf("move to %q: %v, stars %s", dest, err, items)
		}
	}
}

func TestSectionEditUnresolvedCreate(t *testing.T) {
	writes := 0
	d := editFixture(t, filepath.Join(t.TempDir(), "cache.db"), func(path string) string {
		switch path {
		case "/api/users.channelSections.list":
			if writes > 0 {
				return `{"ok":false,"error":"internal_error"}`
			}
			return sampleSections
		case "/api/users.channelSections.create":
			writes++
			return ""
		}
		return `{"ok":true}`
	})
	raw := json.RawMessage(`{"team_id":"T1","action":"create","name":"Deep"}`)
	if _, err := d.handleRPC(context.Background(), "section_edit", raw); err == nil || !strings.Contains(err.Error(), "refresh before retrying") {
		t.Fatalf("unresolved: %v", err)
	}
	if got := readSections(t, d)["T1"]; got.Editable || len(got.Sections) != 1 {
		t.Fatalf("stale: %+v", got)
	}
	if _, err := d.handleRPC(context.Background(), "section_edit", raw); err == nil || writes != 1 {
		t.Fatalf("retry: %v, writes %d", err, writes)
	}
}

func TestSectionPreferenceReconciliation(t *testing.T) {
	for _, applied := range []bool{true, false} {
		writes := 0
		d := editFixture(t, filepath.Join(t.TempDir(), "cache.db"), func(path string) string {
			switch path {
			case "/api/users.channelSections.list":
				return sampleSections
			case "/api/users.prefs.get":
				if applied && writes > 0 {
					return `{"ok":true,"prefs":{"channel_sections":{"S1":{"sort":"recent","sidebar":"mentions"}},"sidebar_behavior":"hide_read_channels_unless_starred"}}`
				}
				return `{"ok":true,"prefs":{"channel_sections":{},"sidebar_behavior":"hide_read_channels_unless_starred"}}`
			case "/api/users.prefs.set":
				writes++
				if applied {
					return ""
				}
			}
			return `{"ok":true}`
		})
		raw := json.RawMessage(`{"action":"preferences","section_id":"S1","team_id":"T1","sort":"recent","filter":"mentions"}`)
		result, err := d.handleRPC(context.Background(), "section_edit", raw)
		if writes != 1 || (err == nil) != applied {
			t.Fatalf("applied=%v writes=%d err=%v", applied, writes, err)
		}
		if applied {
			s := result.(rpc.SectionLayout).Sections[0]
			if s.Sort != "recent" || s.Filter != "mentions" {
				t.Fatalf("%+v", s)
			}
		}
	}
}

func TestSectionReorderRejectsStalePreview(t *testing.T) {
	writes := 0
	d := editFixture(t, filepath.Join(t.TempDir(), "cache.db"), func(path string) string {
		if path == "/api/users.channelSections.set" {
			writes++
		}
		return `{"ok":true,"channel_sections":[{"channel_section_id":"S2","type":"standard","name":"Home","channel_ids_page":{"channel_ids":[]}},{"channel_section_id":"S1","type":"standard","name":"Work","channel_ids_page":{"channel_ids":[]}}]}`
	})
	_, err := d.handleRPC(t.Context(), "section_edit", json.RawMessage(`{"team_id":"T1","action":"reorder","expected_order":["S1","S2"],"order":["S2","S1"]}`))
	if err == nil || !strings.Contains(err.Error(), "order changed") || writes != 0 {
		t.Fatalf("stale preview: err=%v writes=%d", err, writes)
	}
}

func TestSectionReorderRejectsLostFields(t *testing.T) {
	const a = `{"channel_section_id":"S1","type":"standard","name":"Plan","emoji":"gear","channel_ids_page":{"channel_ids":["C1"]}}`
	const b = `{"channel_section_id":"S2","type":"standard","name":"Home","channel_ids_page":{"channel_ids":[]}}`
	for _, changed := range []string{strings.Replace(a, "Plan", "Other", 1), strings.Replace(a, "gear", "", 1), strings.Replace(a, `"C1"`, "", 1)} {
		current := b + "," + a
		d := editFixture(t, filepath.Join(t.TempDir(), "cache.db"), func(path string) string {
			switch path {
			case "/api/users.channelSections.list":
				return `{"ok":true,"channel_sections":[` + current + `]}`
			case "/api/users.channelSections.set":
				current = changed + "," + b
			}
			return `{"ok":true}`
		})
		_, err := d.handleRPC(context.Background(), "section_edit", json.RawMessage(`{"team_id":"T1","action":"reorder","order":["S1","S2"]}`))
		if err == nil || !strings.Contains(err.Error(), "refresh before retrying") {
			t.Fatalf("changed section confirmed: %v", err)
		}
	}
}

func TestSectionRPCDoesNotExposeSlackErrors(t *testing.T) {
	d := editFixture(t, filepath.Join(t.TempDir(), "cache.db"), func(path string) string {
		switch path {
		case "/api/users.channelSections.list":
			return sampleSections
		case "/api/users.prefs.get":
			return `{"ok":true,"prefs":{"channel_sections":{}}}`
		case "/api/users.prefs.set", "/api/users.channelSections.set":
			return `{"ok":false,"error":"SENTINEL_PRIVATE_RESPONSE"}`
		}
		return `{"ok":true}`
	})
	for _, action := range []string{`"action":"update","name":"Plan"`, `"action":"preferences","sort":"recent"`} {
		_, err := d.handleRPC(context.Background(), "section_edit", json.RawMessage(`{"team_id":"T1","section_id":"S1",`+action+`}`))
		if err == nil || strings.Contains(err.Error(), "SENTINEL_PRIVATE_RESPONSE") {
			t.Fatalf("unexpected error: %v", err)
		}
	}
}

func TestMoveRequiresLiveSectionsDuringReconnect(t *testing.T) {
	layout := sampleSections
	writes := 0
	d := editFixture(t, filepath.Join(t.TempDir(), "cache.db"), func(path string) string {
		switch path {
		case "/api/users.channelSections.list":
			return layout
		case "/api/users.channelSections.channels.bulkUpdate":
			writes++
			layout = strings.Replace(sampleSections, "[]", `["C1"]`, 1)
		}
		return `{"ok":true}`
	})
	rt := d.workspaces["T1"]
	rt.connected = false
	rt.sectionsFresh = false
	move := func() error {
		_, err := d.editSection(context.Background(), rpc.SectionEditParams{TeamID: "T1", Action: "move", SectionID: "S1", ChannelIDs: []string{"C1"}})
		return err
	}
	layout = ""
	if err := move(); err == nil || writes != 0 {
		t.Fatal("offline move", err, writes)
	}
	layout = sampleSections
	if err := move(); err != nil || writes != 1 {
		t.Fatal("live move", err, writes)
	}
}

func TestMoveAliasRequiresMatchingLogin(t *testing.T) {
	layout := sampleSections
	writes := 0
	d := editFixture(t, filepath.Join(t.TempDir(), "cache.db"), func(path string) string {
		switch path {
		case "/api/users.channelSections.list":
			return layout
		case "/api/users.channelSections.channels.bulkUpdate":
			writes++
			layout = strings.Replace(sampleSections, "[]", `["C3"]`, 1)
		}
		return `{"ok":true}`
	})
	rt := d.workspaces["T1"]
	delete(d.workspaces, "T1")
	rt.creds.TeamID = "E1"
	rt.creds.TeamName = "Test"
	d.workspaces["E1"] = rt
	source := &workspaceRuntime{creds: rt.creds}
	source.creds.TeamID = "T1"
	source.creds.UserID = "other"
	d.workspaces["T1"] = source
	if err := d.store.UpsertChannels([]store.Channel{{TeamID: "E1", ID: "C1", Kind: "channel"}, {TeamID: "T1", ID: "C3", Kind: "channel"}}); err != nil {
		t.Fatal(err)
	}
	if err := d.store.ReplaceSections("T1", "U1", nil); err != nil {
		t.Fatal(err)
	}
	p := rpc.SectionEditParams{Action: "move", TeamID: "E1", SourceTeamID: "T1", ChannelIDs: []string{"C3"}, SectionID: "S1"}
	if _, err := d.editSection(context.Background(), p); err == nil || writes != 0 {
		t.Fatal("wrong account", err, writes)
	}
	source.creds.UserID = "U1"
	if _, err := d.editSection(context.Background(), p); err != nil || writes != 1 {
		t.Fatal("combined login", err, writes)
	}
}

func TestSectionSortWithoutEventStream(t *testing.T) {
	writes := 0
	available := true
	d := editFixture(t, filepath.Join(t.TempDir(), "cache.db"), func(path string) string {
		switch path {
		case "/api/users.channelSections.list":
			if !available {
				return `{"ok":false,"error":"internal_error"}`
			}
			return sampleSections
		case "/api/users.prefs.get":
			if writes == 0 {
				return `{"ok":true,"prefs":{"channel_sections":{"S1":{"sort":"recent"}}}}`
			}
			return `{"ok":true,"prefs":{"channel_sections":{"S1":{"sort":"default"}}}}`
		case "/api/users.prefs.set":
			writes++
		}
		return `{"ok":true}`
	})
	rt := d.workspaces["T1"]
	d.onSlackEvent(slack.StreamEvent{TeamID: "T1", Type: "disconnected"})
	if !readSections(t, d)["T1"].Editable {
		t.Error("stream disconnect blocked the section menu")
	}
	if err := d.refreshSections(t.Context(), rt); err != nil {
		t.Fatal(err)
	}
	if !readSections(t, d)["T1"].Editable {
		t.Error("successful HTTP refresh left the section menu read-only")
	}
	p := rpc.SectionEditParams{TeamID: "T1", SectionID: "S1", Action: "preferences", Sort: "alphabetical"}
	layout, err := d.editSection(t.Context(), p)
	if err != nil || writes != 1 || layout.Sections[0].Sort != "alphabetical" {
		t.Fatalf("sort failed: %v, writes %d", err, writes)
	}
	available = false
	p.Sort = "recent"
	if _, err = d.editSection(t.Context(), p); err == nil || writes != 1 || readSections(t, d)["T1"].Editable {
		t.Fatal("failed preflight must block writes and disable editing")
	}
	available = true
	if err = d.refreshSections(t.Context(), rt); err != nil {
		t.Fatal(err)
	}
	d.setAuthError("T1", "expired")
	if _, err = d.editSection(t.Context(), p); err == nil || writes != 1 || readSections(t, d)["T1"].Editable {
		t.Fatal("authentication failure must block writes")
	}
}
