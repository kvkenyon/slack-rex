package slack

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type handlerRoundTripper struct {
	h http.Handler
}

func (rt handlerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	rt.h.ServeHTTP(rec, req)
	return rec.Result(), nil
}

func TestClientEndpointsAndAuthHeaders(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/upload-target" {
			w.WriteHeader(http.StatusOK)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer xoxc-test" {
			t.Errorf("unexpected Authorization: %q", got)
		}
		if got := r.Header.Get("Cookie"); !strings.Contains(got, "d=xoxd-cookie") {
			t.Errorf("unexpected Cookie: %q", got)
		}
		switch r.URL.Path {
		case "/auth.test":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true, "team_id": "T1", "team": "Acme", "user_id": "U1", "user": "kevin",
			})
		case "/client.counts":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":       true,
				"channels": []map[string]any{{"id": "C1", "has_unreads": true, "mention_count": 2, "latest": "1700.1"}},
				"ims":      []map[string]any{{"id": "D1", "dm_count": 1, "latest": "1700.2"}},
			})
		case "/chat.getPermalink":
			if r.FormValue("channel") != "C1" || r.FormValue("message_ts") != "1700.2" {
				t.Error("expected reply timestamp")
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "permalink": "https://acme.slack.com/archives/C1/p17002?thread_ts=1700.1&cid=C1"})
		case "/chat.postMessage":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true, "channel": "C1", "ts": "1700.5",
				"message": map[string]any{"ts": "1700.5", "text": "hello rex", "user": "U1"},
			})
		case "/files.getUploadURLExternal":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true, "upload_url": "https://mock.slack.test/upload-target", "file_id": "F999",
			})
		case "/files.completeUploadExternal":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		case "/client.getWebSocketURL":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "primary_websocket_url": "wss://wss-primary.slack.com/link/"})
		case "/expired":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "invalid_auth"})
		default:
			http.NotFound(w, r)
		}
	})

	cl := NewClient("T1", "xoxc-test", "xoxd-cookie")
	cl.SetBaseURL("https://mock.slack.test")
	cl.SetHTTPClient(&http.Client{Transport: handlerRoundTripper{h: h}})
	cl.minGap = 0

	ctx := context.Background()
	authInfo, err := cl.AuthTest(ctx)
	if err != nil || authInfo.TeamID != "T1" || authInfo.UserID != "U1" {
		t.Fatalf("AuthTest: %+v err=%v", authInfo, err)
	}

	counts, err := cl.ClientCounts(ctx)
	if err != nil || len(counts.Channels) != 1 || counts.Channels[0].MentionCount != 2 || len(counts.IMs) != 1 {
		t.Fatalf("ClientCounts: %+v err=%v", counts, err)
	}

	link, err := cl.MessagePermalink(ctx, "C1", "1700.2")
	if err != nil || link != "https://acme.slack.com/archives/C1/p17002?thread_ts=1700.1&cid=C1" {
		t.Fatalf("reply link %q: %v", link, err)
	}

	msg, err := cl.PostMessage(ctx, "C1", "hello rex", "", false)
	if err != nil || msg.TS != "1700.5" {
		t.Fatalf("PostMessage: %+v err=%v", msg, err)
	}

	tmp := filepath.Join(t.TempDir(), "note.txt")
	_ = os.WriteFile(tmp, []byte("attachment"), 0o600)
	fid, err := cl.UploadFile(ctx, "C1", "", tmp, "see attached")
	if err != nil || fid != "F999" {
		t.Fatalf("UploadFile: fid=%q err=%v", fid, err)
	}

	wsURL, err := cl.GetWebSocketURL(ctx)
	if err != nil || !strings.Contains(wsURL, "wss://wss-primary.slack.com/link/") || !strings.Contains(wsURL, "token=xoxc-test") {
		t.Fatalf("GetWebSocketURL: %q err=%v", wsURL, err)
	}

	err = cl.postForm(ctx, "expired", nil, nil)
	if !errors.Is(err, ErrAuthExpired) {
		t.Fatalf("expected ErrAuthExpired, got %v", err)
	}
}

func TestBotAvatarExtractionAndDownloadAuthScoping(t *testing.T) {
	// Bot profile icon extraction.
	var botRaw rawMessage
	if err := json.Unmarshal([]byte(`{
		"ts": "1700.1",
		"bot_id": "B1",
		"text": "PR opened",
		"bot_profile": {
			"name": "GitHub",
			"icons": {"image_72": "https://avatars.slack-edge.com/github_72.png"}
		}
	}`), &botRaw); err != nil {
		t.Fatalf("unmarshal botRaw: %v", err)
	}
	botMsg := convertRawMessage("T1", "C1", botRaw)
	if botMsg.Username != "GitHub" || botMsg.AvatarURL != "https://avatars.slack-edge.com/github_72.png" {
		t.Fatalf("unexpected botMsg: %+v", botMsg)
	}

	// Message-level icons override bot_profile.icons.
	var hookRaw rawMessage
	if err := json.Unmarshal([]byte(`{
		"ts": "1700.2",
		"username": "DeployBot",
		"icons": {"image_64": "https://avatars.slack-edge.com/deploy_64.png"},
		"bot_profile": {"icons": {"image_72": "https://avatars.slack-edge.com/fallback_72.png"}}
	}`), &hookRaw); err != nil {
		t.Fatalf("unmarshal hookRaw: %v", err)
	}
	hookMsg := convertRawMessage("T1", "C1", hookRaw)
	if hookMsg.AvatarURL != "https://avatars.slack-edge.com/deploy_64.png" {
		t.Fatalf("expected message-level icon override, got %q", hookMsg.AvatarURL)
	}

	// DownloadFile must only send Slack credentials to *.slack.com hosts.
	var seenAuth map[string]bool = make(map[string]bool)
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth[r.Host] = r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != ""
		_, _ = w.Write([]byte("ok"))
	})
	cl := NewClient("T1", "xoxc-secret", "xoxd-secret")
	cl.SetHTTPClient(&http.Client{Transport: handlerRoundTripper{h: h}})

	dir := t.TempDir()
	if err := cl.DownloadFile(context.Background(), "https://files.slack.com/files-pri/T1/img.png", filepath.Join(dir, "pri.png")); err != nil {
		t.Fatalf("DownloadFile slack.com: %v", err)
	}
	if err := cl.DownloadFile(context.Background(), "https://avatars.slack-edge.com/avatar.png", filepath.Join(dir, "av.png")); err != nil {
		t.Fatalf("DownloadFile cdn: %v", err)
	}
	if !seenAuth["files.slack.com"] {
		t.Fatalf("expected auth headers for files.slack.com")
	}
	if seenAuth["avatars.slack-edge.com"] {
		t.Fatalf("must NOT send Slack auth headers to external CDN avatars.slack-edge.com")
	}
}

func TestExternalUserProfileAndGetUserInfo(t *testing.T) {
	// External Slack Connect message with inline user_profile.
	var extRaw rawMessage
	if err := json.Unmarshal([]byte(`{
		"ts": "1700.3",
		"user": "U09EXTUSER",
		"text": "Hello from partner workspace",
		"user_profile": {
			"display_name": "Jordan Partner",
			"real_name": "Jordan Lee",
			"image_72": "https://avatars.slack-edge.com/jordan_72.png"
		}
	}`), &extRaw); err != nil {
		t.Fatalf("unmarshal extRaw: %v", err)
	}
	extMsg := convertRawMessage("T1", "C1", extRaw)
	if extMsg.Username != "Jordan Partner" || extMsg.AvatarURL != "https://avatars.slack-edge.com/jordan_72.png" {
		t.Fatalf("unexpected extMsg: %+v", extMsg)
	}

	// users.info lookup for external user.
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/users.info" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true,
				"user": map[string]any{
					"id":        "W09EXT999",
					"name":      "sam.ext",
					"real_name": "Sam External",
					"profile": map[string]any{
						"display_name": "Sam (Partner)",
						"image_72":     "https://avatars.slack-edge.com/sam_72.png",
					},
				},
			})
			return
		}
		http.NotFound(w, r)
	})
	cl := NewClient("T1", "xoxc-test", "xoxd-cookie")
	cl.SetBaseURL("https://mock.slack.test")
	cl.SetHTTPClient(&http.Client{Transport: handlerRoundTripper{h: h}})
	cl.minGap = 0

	u, err := cl.GetUserInfo(context.Background(), "W09EXT999")
	if err != nil {
		t.Fatalf("GetUserInfo: %v", err)
	}
	if u.TeamID != "T1" || u.ID != "W09EXT999" || u.DisplayName != "Sam (Partner)" || u.AvatarURL != "https://avatars.slack-edge.com/sam_72.png" {
		t.Fatalf("unexpected GetUserInfo user: %+v", u)
	}
}

func TestParseThreadsViewPayload(t *testing.T) {
	// Shape 1: top-level threads array with root_msg + unread_replies.
	arrPayload := json.RawMessage(`[
		{
			"channel": "C1",
			"root_msg": {
				"ts": "1700001000.000100",
				"user": "U1",
				"text": "Deploy checklist for v2",
				"last_read": "1700001000.000100",
				"latest_reply": "1700002000.000100",
				"mention_count": 1
			},
			"unread_replies": [
				{"ts": "1700001500.000100", "user": "U2", "text": "Looking good"},
				{"ts": "1700002000.000100", "user": "U3", "text": "<@U1> ready to merge"}
			]
		},
		{
			"channel": "C2",
			"root_msg": {
				"ts": "1700000500.000100",
				"user": "U2",
				"text": "Already caught up",
				"last_read": "1700000900.000100",
				"latest_reply": "1700000900.000100"
			}
		}
	]`)
	got := parseThreadsViewPayload("T1", arrPayload)
	if len(got) != 1 {
		t.Fatalf("expected 1 unread thread (skipping read thread), got %+v", got)
	}
	if got[0].ChannelID != "C1" || got[0].ThreadTS != "1700001000.000100" || got[0].UnreadCount != 2 || got[0].MentionCount != 1 {
		t.Fatalf("unexpected parsed thread: %+v", got[0])
	}
	if got[0].RootText != "Deploy checklist for v2" || got[0].LatestText != "<@U1> ready to merge" {
		t.Fatalf("unexpected snippets: %+v", got[0])
	}

	// Shape 2: wrapper object { "items": [...] } with root + channel_id.
	objPayload := json.RawMessage(`{
		"has_unreads": true,
		"items": [
			{
				"channel_id": "C9",
				"thread_ts": "1700003000.000100",
				"last_read": "1700003000.000100",
				"latest_reply": "1700003500.000100",
				"root": {"ts": "1700003000.000100", "user": "U4", "text": "API rate limit question"}
			}
		]
	}`)
	got2 := parseThreadsViewPayload("T1", objPayload)
	if len(got2) != 1 || got2[0].ChannelID != "C9" || got2[0].UnreadCount != 1 || got2[0].RootText != "API rate limit question" {
		t.Fatalf("unexpected wrapper parsed thread: %+v", got2)
	}
}

func TestSearchMessagesThreadTSAndHistoryAt(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		switch r.URL.Path {
		case "/search.messages":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true,
				"messages": map[string]any{"matches": []map[string]any{
					{"ts": "1700000005.000900", "text": "reply", "channel": map[string]any{"id": "C1"},
						"permalink": "https://acme.slack.com/archives/C1/p1700000005000900?thread_ts=1700000005.000100&cid=C1"},
					{"ts": "1700000006.000100", "text": "top", "channel": map[string]any{"id": "C1"},
						"permalink": "https://acme.slack.com/archives/C1/p1700000006000100"},
				}},
			})
		case "/conversations.history":
			if r.Form.Get("latest") != "1700000005.000100" || r.Form.Get("inclusive") != "true" {
				t.Errorf("unexpected history params: %v", r.Form)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":       true,
				"messages": []map[string]any{{"ts": "1700000005.000100", "text": "parent"}},
			})
		default:
			http.NotFound(w, r)
		}
	})
	cl := NewClient("T1", "xoxc-test", "xoxd-cookie")
	cl.SetBaseURL("https://mock.slack.test")
	cl.SetHTTPClient(&http.Client{Transport: handlerRoundTripper{h: h}})
	cl.minGap = 0
	ctx := context.Background()

	res, err := cl.SearchMessages(ctx, "needle", 10)
	if err != nil || len(res) != 2 {
		t.Fatalf("SearchMessages: %+v err=%v", res, err)
	}
	if res[0].ThreadTS != "1700000005.000100" {
		t.Fatalf("expected reply thread_ts from permalink, got %q", res[0].ThreadTS)
	}
	if res[1].ThreadTS != "" {
		t.Fatalf("top-level hit should have no thread_ts, got %q", res[1].ThreadTS)
	}

	msgs, err := cl.ConversationsHistoryAt(ctx, "C1", "1700000005.000100", 20)
	if err != nil || len(msgs) != 1 || msgs[0].TS != "1700000005.000100" || msgs[0].ChannelID != "C1" {
		t.Fatalf("ConversationsHistoryAt: %+v err=%v", msgs, err)
	}
}

func TestStreamMessageRepliedPreservesParentText(t *testing.T) {
	cl := NewClient("T1", "xoxc-test", "xoxd-cookie")
	var got []StreamEvent
	st := NewStream(cl, func(ev StreamEvent) {
		got = append(got, ev)
	}, nil)

	payload := []byte(`{
		"type": "message",
		"subtype": "message_replied",
		"channel": "C1",
		"ts": "1700000100.000100",
		"message": {
			"ts": "1700000100.000100",
			"thread_ts": "1700000100.000100",
			"user": "U1",
			"text": "Original parent question",
			"reply_count": 3,
			"latest_reply": "1700000200.000200"
		}
	}`)
	st.handleRawFrame(context.Background(), payload)

	if len(got) != 1 || got[0].Type != "message_changed" || got[0].Message == nil {
		t.Fatalf("expected message_changed event for message_replied, got %+v", got)
	}
	if got[0].Message.Text != "Original parent question" || got[0].Message.ReplyCount != 3 || got[0].Message.LatestReply != "1700000200.000200" {
		t.Fatalf("unexpected converted parent message: %+v", got[0].Message)
	}
}
