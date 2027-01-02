package demo

import (
	"context"
	"image/png"
	"os"
	"testing"

	"github.com/kvkenyon/slack-rex/internal/rpc"
	"github.com/kvkenyon/slack-rex/internal/store"
)

func TestDemoServerOfflineLifecycle(t *testing.T) {
	ctx := context.Background()
	srv, err := Start(ctx)
	if err != nil {
		t.Fatalf("demo.Start: %v", err)
	}
	dir := srv.dir
	defer srv.Close()

	cl := rpc.NewClient(srv.SocketPath())

	// 1. Status & seeded channels/inbox/triage/drafts.
	var st rpc.StatusResult
	if err := cl.Call(ctx, "status", nil, &st); err != nil {
		t.Fatalf("status: %v", err)
	}
	if len(st.Workspaces) != 1 || st.Workspaces[0].TeamName != demoTeamName {
		t.Fatalf("unexpected workspaces: %+v", st.Workspaces)
	}

	var triage []store.TriageItem
	if err := cl.Call(ctx, "triage", rpc.TriageParams{}, &triage); err != nil || len(triage) == 0 {
		t.Fatalf("expected seeded triage items, got %d err=%v", len(triage), err)
	}

	var drafts []store.Draft
	if err := cl.Call(ctx, "draft_list", rpc.ChannelsParams{}, &drafts); err != nil || len(drafts) != 1 || drafts[0].Source != "agent" {
		t.Fatalf("expected seeded agent draft, got %+v err=%v", drafts, err)
	}

	// 2. Generated PNG inline chart decodes cleanly via download RPC.
	var dl rpc.DownloadResult
	if err := cl.Call(ctx, "download", rpc.DownloadParams{
		TeamID:   demoTeamID,
		URL:      "https://demo.slack-rex.local/files/deploy-latency.png",
		Filename: "deploy-latency.png",
	}, &dl); err != nil {
		t.Fatalf("download chart: %v", err)
	}
	f, err := os.Open(dl.Path)
	if err != nil {
		t.Fatalf("open chart png: %v", err)
	}
	img, err := png.Decode(f)
	_ = f.Close()
	if err != nil || img.Bounds().Dx() != 640 || img.Bounds().Dy() != 280 {
		t.Fatalf("invalid chart png: err=%v bounds=%v", err, img.Bounds())
	}

	// 3. Offline send, search, and zen_set work without Slack API.
	var sent store.Message
	if err := cl.Call(ctx, "send", rpc.SendParams{
		TeamID:  demoTeamID,
		Channel: "#deployments",
		Text:    "Shipped demo mode!",
	}, &sent); err != nil || sent.Text != "Shipped demo mode!" {
		t.Fatalf("send: %+v err=%v", sent, err)
	}

	var searchRes rpc.SearchResult
	if err := cl.Call(ctx, "search_v2", rpc.SearchParams{Query: "in:#deployments latency"}, &searchRes); err != nil || len(searchRes.Results) == 0 {
		t.Fatalf("search_v2: %+v err=%v", searchRes, err)
	}

	var zen rpc.ZenResult
	if err := cl.Call(ctx, "zen_set", rpc.ZenSetParams{DurationS: 1800}, &zen); err != nil || !zen.Active {
		t.Fatalf("zen_set: %+v err=%v", zen, err)
	}

	// 4. Close cleans up temporary directory.
	srv.Close()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("expected demo temp dir %s to be removed on Close", dir)
	}
}

func TestDemoCachedMessagesRequiresBothIDs(t *testing.T) {
	srv, err := Start(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	cl := rpc.NewClient(srv.SocketPath())
	var msgs []store.Message
	for _, p := range []rpc.MessagesParams{{TeamID: demoTeamID}, {Channel: "C01DEPLOY"}} {
		if err := cl.Call(t.Context(), "cached_messages", p, &msgs); err == nil {
			t.Errorf("accepted incomplete preview request: %+v", p)
		}
	}
	p := rpc.MessagesParams{TeamID: demoTeamID, Channel: "C01DEPLOY"}
	if err := cl.Call(t.Context(), "cached_messages", p, &msgs); err != nil || len(msgs) == 0 {
		t.Fatalf("preview: %d messages, err=%v", len(msgs), err)
	}
}

func TestDemoMessagesBeforeDefaultLimit(t *testing.T) {
	ctx := context.Background()
	srv, err := Start(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	cl := rpc.NewClient(srv.SocketPath())
	var drafts []store.Draft
	if err := cl.Call(ctx, "draft_list", rpc.ChannelsParams{}, &drafts); err != nil || len(drafts) == 0 {
		t.Fatalf("drafts: %d, %v", len(drafts), err)
	}
	var res rpc.MessagesBeforeResult
	if err := cl.Call(ctx, "messages_before", rpc.MessagesBeforeParams{
		TeamID: demoTeamID, Channel: drafts[0].ChannelID, Before: "1",
	}, &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Messages) != 0 || res.HasMore {
		t.Fatalf("before the first message: %d messages, hasMore=%v", len(res.Messages), res.HasMore)
	}
}

func TestDemoSectionEdits(t *testing.T) {
	srv, err := Start(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	cl := rpc.NewClient(srv.SocketPath())
	read := func() rpc.SectionLayout {
		t.Helper()
		var layouts map[string]rpc.SectionLayout
		if err := cl.Call(t.Context(), "sections", rpc.SectionsParams{}, &layouts); err != nil {
			t.Fatal(err)
		}
		return layouts[demoTeamID]
	}
	l := read()
	if !l.Editable || len(l.Sections) != 2 {
		t.Fatal(l)
	}
	edit := func(p rpc.SectionEditParams) error {
		p.TeamID = demoTeamID
		return cl.Call(t.Context(), "section_edit", p, &l)
	}
	if err := edit(rpc.SectionEditParams{Action: "update", SectionID: "S1", Name: "Launch"}); err != nil {
		t.Fatal(err)
	}
	if err := edit(rpc.SectionEditParams{Action: "move", SectionID: "S2", ChannelIDs: []string{"C01DEPLOY"}}); err != nil {
		t.Fatal(err)
	}
	if err := edit(rpc.SectionEditParams{Action: "move", SectionID: "S1", ChannelIDs: []string{"C01DEPLOY", "unknown"}}); err == nil {
		t.Fatal("invalid move succeeded")
	}
	got := read().Sections
	if got[0].Name != "Launch" || len(got[0].ChannelIDs) != 1 || len(got[1].ChannelIDs) != 3 || got[1].ChannelIDs[2] != "C01DEPLOY" {
		t.Fatal(got)
	}
}
