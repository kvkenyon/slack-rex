package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/kvkenyon/slack-rex/internal/config"
	"github.com/kvkenyon/slack-rex/internal/mcp"
	"github.com/kvkenyon/slack-rex/internal/rpc"
)

func TestAgentPermissions(t *testing.T) {
	d, _, paths := newTestDaemon(t, nil)
	seen := make(map[string]bool)
	ctx := context.Background()
	for _, send := range []bool{false, true} {
		for _, edits := range []bool{false, true} {
			mode := config.AgentPermissions{AllowSend: send, AllowSectionEdits: edits}
			path := paths.AgentSocket(mode)
			if path == "" || seen[path] || path == paths.SocketPath {
				t.Fatalf("permission mode %+v does not have a dedicated socket", mode)
			}
			seen[path] = true
			handler := d.agentHandler(mode)
			for method, want := range map[string]bool{"sections": true, "section_edit": edits, "send": send, "react": send, "delete": false, "edit": false, "config_set": false, "shutdown": false} {
				// Invalid parameters reach normal validation only for allowed methods.
				_, err := handler(ctx, method, json.RawMessage(`{"team_id":"unknown","channel":"unknown"}`))
				blocked := err != nil && strings.Contains(err.Error(), "not permitted")
				if blocked == want {
					t.Fatalf("%+v method %s: %v", mode, method, err)
				}
			}
		}
	}
}

type localAgent rpc.Handler

func (h localAgent) Call(ctx context.Context, method string, params, result any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	res, err := h(ctx, method, raw)
	if err != nil {
		return err
	}
	data, err := json.Marshal(res)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, result)
}

func TestMCPSectionLifecycle(t *testing.T) {
	const star = `{"channel_section_id":"S2","type":"stars"}`
	custom := `{"channel_section_id":"S1","type":"standard","name":"Focus","channel_ids_page":{"channel_ids":[]}}`
	current := star
	prefs := `{}`
	updates := 0
	moves := 0
	d := editFixture(t, filepath.Join(t.TempDir(), "cache.db"), func(path string) string {
		switch path {
		case "/api/users.prefs.get":
			return `{"ok":true,"prefs":{"channel_sections":` + prefs + `,"sidebar_behavior":"hide_read_channels_unless_starred"}}`
		case "/api/users.prefs.set":
			prefs = `{"S1":{"sort":"recent","sidebar":"hid"}}`
		case "/api/stars.list":
			return `{"ok":true,"items":[]}`
		case "/api/users.channelSections.list":
			return `{"ok":true,"channel_sections":[` + current + `]}`
		case "/api/users.channelSections.create":
			current = star + "," + custom
		case "/api/users.channelSections.set":
			updates++
			if updates == 1 {
				custom = strings.Replace(custom, `"name":"Focus"`, `"name":"Deep","emoji":"brain"`, 1)
				current = star + "," + custom
			} else if updates == 2 {
				custom = strings.Replace(custom, `,"emoji":"brain"`, "", 1)
				current = star + "," + custom
			} else if updates == 3 {
				current = custom + "," + star
			}
		case "/api/users.channelSections.channels.bulkUpdate":
			moves++
			if moves == 1 {
				current = strings.Replace(current, "[]", `["C1","C2"]`, 1)
			} else {
				current = strings.Replace(current, `["C1","C2"]`, `["C2"]`, 1)
			}
		case "/api/users.channelSections.delete":
			current = star
		}
		return `{"ok":true}`
	})
	mode := mcp.Options{AllowSectionEdits: true}
	srv := mcp.NewServer(localAgent(d.agentHandler(mode)), mode)
	edit := func(args string, ok bool) {
		t.Helper()
		input := `{"id":1,"method":"tools/call","params":{"name":"slack_section_edit","arguments":{"team_id":"T1",` + args + `}}}`
		var out bytes.Buffer
		if err := srv.ServeStdio(context.Background(), strings.NewReader(input), &out); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), `"isError":`+strconv.FormatBool(!ok)) {
			t.Fatalf("%s: %s", args, out.String())
		}
	}
	edit(`"action":"create","name":"Focus"`, true)
	edit(`"action":"update","section_id":"S2","name":"Bad"`, false)
	edit(`"action":"delete","section_id":"S2","confirm_count":0`, false)
	edit(`"action":"update","section_id":"S1","name":"Deep","emoji":"brain"`, true)
	edit(`"action":"update","section_id":"S1","emoji":""`, true)
	edit(`"action":"preferences","section_id":"S2","sort":"recent"`, false)
	edit(`"action":"preferences","section_id":"S1","sort":"recent","filter":"unread"`, true)
	edit(`"action":"reorder","order":["S1","S2"]`, true)
	edit(`"action":"move","section_id":"S1","channel_ids":["foreign"]`, false)
	edit(`"action":"move","section_id":"S1","channel_ids":["C1","C2"]`, true)
	edit(`"action":"move","section_id":"","channel_ids":["C1"]`, true)
	edit(`"action":"delete","section_id":"S1","confirm_count":2`, false)
	edit(`"action":"delete","section_id":"S1","confirm_count":1`, true)
	d.workspaces["T1"].connected = false
	edit(`"action":"create","name":"Later"`, false)
}

func TestAgentSendPreservesHumanDraft(t *testing.T) {
	d, _, _ := newTestDaemon(t, nil)
	ctx := context.Background()
	if _, err := d.handleRPC(ctx, "draft_set", json.RawMessage(`{"team_id":"T1","channel":"C1","text":"human draft","source":"user"}`)); err != nil {
		t.Fatal(err)
	}
	h := d.agentHandler(config.AgentPermissions{AllowSend: true})
	if _, err := h(ctx, "send", json.RawMessage(`{"team_id":"T1","channel":"C1","text":"agent message"}`)); err != nil {
		t.Fatal(err)
	}
	drafts, err := h(ctx, "draft_list", json.RawMessage(`{"team_id":"T1"}`))
	data, _ := json.Marshal(drafts)
	if err != nil || !strings.Contains(string(data), "human draft") {
		t.Fatalf("drafts after agent send: %s %v", data, err)
	}
}
