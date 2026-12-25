package slack

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

type sectionExchange struct {
	method string
	form   url.Values
	body   string
}

func sectionWriter(t *testing.T, exchanges ...sectionExchange) *Client {
	t.Helper()
	c := NewClient("T1", "test", "test")
	c.SetHTTPClient(&http.Client{Transport: handlerRoundTripper{h: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(exchanges) == 0 {
			t.Fatalf("unexpected request %s", r.URL.Path)
		}
		x := exchanges[0]
		exchanges = exchanges[1:]
		if err := r.ParseForm(); err != nil || r.Method != "POST" || r.URL.Path != "/api/"+x.method || !reflect.DeepEqual(r.PostForm, x.form) {
			t.Fatalf("got %s %s %v, %v", r.Method, r.URL.Path, r.PostForm, err)
		}
		if x.body == "" {
			w.WriteHeader(500)
		}
		io.WriteString(w, x.body)
	})}})
	t.Cleanup(func() {
		if len(exchanges) > 0 {
			t.Errorf("missing %d requests", len(exchanges))
		}
	})
	return c
}

func TestCreateSection(t *testing.T) {
	for _, body := range []string{`{"ok":true,"channel_section_id":"S1"}`, `{"ok":true,"channel_section":{"channel_section_id":"S1"}}`} {
		c := sectionWriter(t, sectionExchange{"users.channelSections.create", url.Values{"name": {"A & B"}, "emoji": {"gear"}}, body})
		id, err := c.CreateSection(context.Background(), "A & B", "gear")
		if err != nil || id != "S1" {
			t.Fatalf("got %q, %v", id, err)
		}
	}
}

func TestCreateSectionUncertain(t *testing.T) {
	for _, body := range []string{"", `{"ok":true}`, `{"ok":false,"error":"internal_error"}`, `{"ok":true,"channel_section_id":"S1","channel_section":{"channel_section_id":"S2"}}`} {
		c := sectionWriter(t, sectionExchange{"users.channelSections.create", url.Values{"name": {"Work"}, "emoji": {""}}, body})
		id, err := c.CreateSection(context.Background(), "Work", "")
		if id != "" || !errors.Is(err, ErrSectionWriteUncertain) {
			t.Errorf("got %q, %v", id, err)
		}
	}
}

func TestEditCustomSection(t *testing.T) {
	ctx := context.Background()
	c := sectionWriter(t,
		sectionExchange{"users.channelSections.set", url.Values{"channel_section_id": {"S1"}, "name": {"Work"}, "emoji": {"rocket"}}, `{"ok":true}`},
		sectionExchange{"users.channelSections.set", url.Values{"channel_section_id": {"S1"}, "name": {"Work"}, "emoji": {"gear"}}, `{"ok":true}`},
		sectionExchange{"users.channelSections.set", url.Values{"channel_section_id": {"S1"}, "name": {"Work"}, "emoji": {""}}, `{"ok":true}`},
		sectionExchange{"users.channelSections.delete", url.Values{"channel_section_id": {"S1"}}, `{"ok":false,"error":"access_denied"}`})
	s := Section{ID: "S1", Type: "standard", Name: "Old", Emoji: "rocket"}
	if err := c.UpdateSection(ctx, s, "Work", nil); err != nil {
		t.Fatal(err)
	}
	s.Name = "Work"
	emoji := "gear"
	if err := c.UpdateSection(ctx, s, "", &emoji); err != nil {
		t.Fatal(err)
	}
	emoji = ""
	if err := c.UpdateSection(ctx, s, "", &emoji); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteSection(ctx, s); err == nil || errors.Is(err, ErrSectionWriteUncertain) {
		t.Fatalf("expected rejection, got %v", err)
	}
	stars := Section{ID: "S2", Type: "stars"}
	if c.UpdateSection(ctx, stars, "Test", nil) == nil || c.DeleteSection(ctx, stars) == nil {
		t.Fatal("Starred must be protected")
	}
}

func TestReorderSections(t *testing.T) {
	a := Section{ID: "S1", Name: "Work", Type: "standard", Emoji: "gear"}
	b := Section{ID: "S2", Name: "Home", Type: "standard"}
	c := Section{ID: "S3", Name: "Team", Type: "standard"}
	star := Section{ID: "S4", Type: "stars"}
	client := sectionWriter(t, sectionExchange{"users.channelSections.set", url.Values{"channel_section_id": {"S1"}, "name": {"Work"}, "emoji": {"gear"}, "next_channel_section_id": {"S4"}}, `{"ok":true}`})
	before := []Section{a, b, c, star}
	if err := client.ReorderSections(context.Background(), before, []Section{b, c, a, star}); err != nil {
		t.Fatal(err)
	}
	if err := client.ReorderSections(context.Background(), before, before); err != nil {
		t.Fatal(err)
	}
	if err := client.ReorderSections(context.Background(), before, []Section{b, c, star, a}); err == nil {
		t.Fatal("cannot move a built-in or send an empty next ID")
	}
}

func TestReorderSectionsPartialFailure(t *testing.T) {
	a := Section{ID: "S1", Name: "Work", Type: "standard"}
	b := Section{ID: "S2", Name: "Home", Type: "standard"}
	c := Section{ID: "S3", Name: "Team", Type: "standard"}
	client := sectionWriter(t,
		sectionExchange{"users.channelSections.set", url.Values{"channel_section_id": {"S2"}, "name": {"Home"}, "emoji": {""}, "next_channel_section_id": {"S1"}}, `{"ok":true}`},
		sectionExchange{"users.channelSections.set", url.Values{"channel_section_id": {"S3"}, "name": {"Team"}, "emoji": {""}, "next_channel_section_id": {"S2"}}, `{"ok":false,"error":"access_denied"}`})
	if err := client.ReorderSections(context.Background(), []Section{a, b, c}, []Section{c, b, a}); !errors.Is(err, ErrSectionWriteUncertain) {
		t.Fatal(err)
	}
}

func TestMoveSectionChannels(t *testing.T) {
	c := sectionWriter(t,
		sectionExchange{"users.channelSections.channels.bulkUpdate", url.Values{
			"insert": {`[{"channel_section_id":"S2","channel_ids":["C1","D1"]}]`},
			"remove": {`[{"channel_section_id":"S1","channel_ids":["C1","D1"]}]`}}, `{"ok":true}`},
		sectionExchange{"users.channelSections.channels.bulkUpdate", url.Values{
			"remove": {`[{"channel_section_id":"S2","channel_ids":["D1"]}]`}}, `{"ok":true}`})
	ids := []string{"C1", "D1"}
	if err := c.MoveSectionChannels(context.Background(), []SectionMembership{{"S2", ids}}, []SectionMembership{{"S1", ids}}); err != nil {
		t.Fatal(err)
	}
	if err := c.MoveSectionChannels(context.Background(), nil, []SectionMembership{{"S2", []string{"D1"}}}); err != nil {
		t.Fatal(err)
	}
}

func TestSectionStarredConversation(t *testing.T) {
	c := sectionWriter(t,
		sectionExchange{"stars.add", url.Values{"channel": {"D1"}}, `{"ok":true}`},
		sectionExchange{"stars.remove", url.Values{"channel": {"D1"}}, `{"ok":true}`})
	for _, starred := range []bool{true, false} {
		if err := c.SetConversationStar(context.Background(), "D1", starred); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSectionWriteDoesNotFollowRedirect(t *testing.T) {
	c := NewClient("T1", "test", "test")
	c.SetHTTPClient(&http.Client{Transport: handlerRoundTripper{h: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/users.channelSections.create" {
			t.Fatal("redirect replayed a create")
		}
		http.Redirect(w, r, "/again", http.StatusTemporaryRedirect)
	})}})
	if _, err := c.CreateSection(context.Background(), "Work", ""); !errors.Is(err, ErrSectionWriteUncertain) {
		t.Fatalf("got %v", err)
	}
}

func TestSectionRateLimitNeverReplays(t *testing.T) {
	for _, pref := range []bool{false, true} {
		writes := 0
		c := NewClient("T1", "test", "test")
		c.SetHTTPClient(&http.Client{Transport: handlerRoundTripper{h: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/users.prefs.get" {
				io.WriteString(w, `{"ok":true,"prefs":{"channel_sections":{}}}`)
				return
			}
			writes++
			if writes == 1 {
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			io.WriteString(w, `{"ok":true}`)
		})}})
		s := Section{ID: "S1", Type: "standard", Name: "Work"}
		var err error
		if pref {
			err = c.SetSectionPreferences(context.Background(), s, "recent", "")
		} else {
			err = c.UpdateSection(context.Background(), s, "Focus", nil)
		}
		if writes != 1 || err == nil {
			t.Fatalf("pref=%v writes=%d err=%v", pref, writes, err)
		}
	}
}

func TestSectionErrorsDoNotExposeResponse(t *testing.T) {
	const secret = "SENTINEL_PRIVATE_RESPONSE"
	c := NewClient("T1", "test", "test")
	c.SetHTTPClient(&http.Client{Transport: handlerRoundTripper{h: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		io.WriteString(w, secret)
	})}})
	ctx := context.Background()
	s := Section{ID: "S1", Type: "standard", Name: "Work"}
	_, readErr := c.ListSections(ctx)
	for _, err := range []error{readErr, c.UpdateSection(ctx, s, "Plan", nil), c.SetSectionPreferences(ctx, s, "recent", "")} {
		if err == nil || strings.Contains(err.Error(), secret) {
			t.Errorf("unexpected error: %v", err)
		}
	}
}
