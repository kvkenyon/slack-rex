package slack

import (
	"context"
	"errors"
	"io"
	"net/http"
	"reflect"
	"testing"
)

func sectionClient(t *testing.T, response string) *Client {
	t.Helper()
	c := NewClient("T1", "test", "test")
	c.SetHTTPClient(&http.Client{Transport: handlerRoundTripper{h: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/users.prefs.get" {
			io.WriteString(w, `{"ok":false,"error":"missing_scope"}`)
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/api/users.channelSections.list" {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		io.WriteString(w, response)
	})}})
	return c
}

func TestListSectionsEmpty(t *testing.T) {
	sections, err := sectionClient(t, `{"ok":true,"channel_sections":[],"count":0}`).ListSections(context.Background())
	if err != nil || len(sections) != 0 {
		t.Fatalf("got %+v, %v", sections, err)
	}
}

func TestListSectionsInSidebarOrder(t *testing.T) {
	const response = `{"ok":true,"count":3,"cursor":"","new_field":true,"channel_sections":[
 {"channel_section_id":"S2","type":"standard","name":"Empty","next_channel_section_id":"S3","channel_ids_page":{"count":0,"channel_ids":[]}},
 {"channel_section_id":"S3","type":"channels"},
 {"channel_section_id":"S1","type":"standard","name":"Work","emoji":"gear","next_channel_section_id":"S2","unknown":42,
 "channel_ids_page":{"count":2,"cursor":"","channel_ids":["C1","D1"]}}
 ]}`
	got, err := sectionClient(t, response).ListSections(context.Background())
	want := []Section{{ID: "S1", Type: "standard", Name: "Work", Emoji: "gear", ChannelIDs: []string{"C1", "D1"}}, {ID: "S2", Type: "standard", Name: "Empty", ChannelIDs: []string{}}, {ID: "S3", Type: "channels"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestListSectionsRejectsIncompleteLayout(t *testing.T) {
	for _, body := range []string{
		`{"ok":true}`,
		`{"ok":true,"channel_sections":null}`,
		`{"ok":true,"channel_sections":[],"count":1}`,
		`{"ok":true,"channel_sections":[{}]}`,
		`{"ok":true,"channel_sections":[{"channel_section_id":"S1","type":"standard","name":"Work"}]}`,
		`{"ok":true,"channel_sections":[{"channel_section_id":"S1","type":"standard","name":"Work","channel_ids_page":{"channel_ids":["C1"],"count":2}}]}`,
		`{"ok":true,"channel_sections":[{"channel_section_id":"S1","type":"standard","name":"Work","channel_ids_page":{"channel_ids":["C1","C1"],"count":2}}]}`,
		`{"ok":true,"channel_sections":[{"channel_section_id":"S1","type":"channels","is_redacted":true}]}`,
		`{"ok":true,"channel_sections":[{"channel_section_id":"S1","type":"channels","next_channel_section_id":"S1"}]}`,
	} {
		sections, err := sectionClient(t, body).ListSections(context.Background())
		if sections != nil || !errors.Is(err, ErrSectionsUnexpected) {
			t.Errorf("response %s returned %+v, %v", body, sections, err)
		}
	}
}

func TestListSectionsErrors(t *testing.T) {
	for _, tc := range []struct {
		body string
		want error
	}{
		{`{"ok":false,"error":"unknown_method"}`, ErrSectionsUnsupported},
		{`{"ok":false,"error":"missing_scope"}`, ErrSectionsUnsupported},
		{`{"ok":false,"error":"internal_error"}`, ErrSectionsTemporary},
		{`{"ok":false,"error":"invalid_auth"}`, ErrAuthExpired},
		{`{}`, ErrSectionsUnexpected},
		{`{"ok":true,"channel_sections":false}`, ErrSectionsUnexpected},
		{`bad JSON`, ErrSectionsUnexpected},
	} {
		got, err := sectionClient(t, tc.body).ListSections(context.Background())
		if got != nil || !errors.Is(err, tc.want) {
			t.Errorf("response %s returned %+v, %v", tc.body, got, err)
		}
	}
}

func TestListSectionsPaginates(t *testing.T) {
	c := NewClient("T1", "test", "test")
	c.SetHTTPClient(&http.Client{Transport: handlerRoundTripper{h: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.FormValue("cursor") {
		case "":
			io.WriteString(w, `{"ok":true,"count":2,"cursor":"next","channel_sections":[{"channel_section_id":"S1","type":"channels","next_channel_section_id":"S2"}]}`)
		case "next":
			io.WriteString(w, `{"ok":true,"count":2,"channel_sections":[{"channel_section_id":"S2","type":"direct_messages"}]}`)
		default:
			t.Fatal("invalid cursor")
		}
	})}})
	got, err := c.ListSections(context.Background())
	if err != nil || len(got) != 2 || got[1].ID != "S2" {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestListSectionsReadsConversationStars(t *testing.T) {
	c := NewClient("T1", "test", "test")
	c.SetHTTPClient(&http.Client{Transport: handlerRoundTripper{h: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/users.channelSections.list":
			io.WriteString(w, `{"ok":true,"channel_sections":[{"channel_section_id":"S1","type":"stars","channel_ids_page":{"count":0,"channel_ids":[]}}]}`)
		case "/api/users.prefs.get":
			io.WriteString(w, `{"ok":true,"prefs":{"channel_sections":"broken"}}`)
		case "/api/stars.list":
			if r.FormValue("cursor") == "more" {
				io.WriteString(w, `{"ok":true,"items":[{"type":"im","channel":"D1"},{"type":"file"}]}`)
			} else {
				io.WriteString(w, `{"ok":true,"items":[{"type":"channel","channel":"C1"},{"type":"message","channel":"C2"}],"response_metadata":{"next_cursor":"more"}}`)
			}
		default:
			t.Fatal("unexpected endpoint")
		}
	})}})
	got, err := c.ListSections(context.Background())
	if err != nil || len(got) != 1 || !reflect.DeepEqual(got[0].ChannelIDs, []string{"C1", "D1"}) {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestListSectionsPreferences(t *testing.T) {
	c := NewClient("T1", "test", "test")
	c.SetHTTPClient(&http.Client{Transport: handlerRoundTripper{h: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/users.channelSections.list":
			io.WriteString(w, `{"ok":true,"channel_sections":[{"channel_section_id":"S1","type":"standard","name":"A","channel_ids_page":{"channel_ids":["C1"]}},{"channel_section_id":"S2","type":"standard","name":"B","channel_ids_page":{"channel_ids":[]}}]}`)
		case "/api/users.prefs.get":
			io.WriteString(w, `{"ok":true,"prefs":{"private":"secret","channel_sort":"recent","sidebar_behavior":"hide_read_channels_unless_starred","channel_sections":"{\"S1\":{\"sort\":\"default\",\"sidebar\":\"mentions\",\"c\":\"1\"},\"S2\":{\"sidebar\":\"hid\"}}"}}`)
		default:
			t.Fatalf("unexpected %s", r.URL.Path)
		}
	})}})
	got, err := c.ListSections(context.Background())
	want := []Section{{ID: "S1", Type: "standard", Name: "A", ChannelIDs: []string{"C1"}, Sort: "alphabetical", Filter: "mentions"}, {ID: "S2", Type: "standard", Name: "B", ChannelIDs: []string{}, Sort: "recent", Filter: "unread"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, %v", got, err)
	}
}
