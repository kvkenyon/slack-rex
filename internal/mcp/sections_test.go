package mcp

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/kvkenyon/slack-rex/internal/rpc"
	"github.com/kvkenyon/slack-rex/internal/store"
)

type layoutCaller struct{ mockCaller }

func (c *layoutCaller) Call(ctx context.Context, method string, params, result any) error {
	if method == "sections" {
		*result.(*map[string]rpc.SectionLayout) = map[string]rpc.SectionLayout{params.(rpc.SectionsParams).TeamID: {Sections: []store.Section{{ID: "S1", ChannelIDs: []string{"C1"}}}}}
		return nil
	}
	return c.mockCaller.Call(ctx, method, params, result)
}

func TestSectionMembershipRead(t *testing.T) {
	var out bytes.Buffer
	if err := NewServer(&layoutCaller{}, Options{}).ServeStdio(context.Background(), strings.NewReader(`{"id":1,"method":"tools/call","params":{"name":"slack_sections","arguments":{"team_id":"T1"}}}`), &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"T1", "S1", "C1"} {
		if !strings.Contains(out.String(), want) {
			t.Fatal(out.String())
		}
	}
}

func TestSectionPreferenceDiscovery(t *testing.T) {
	var out bytes.Buffer
	srv := NewServer(&mockCaller{}, Options{AllowSectionEdits: true})
	if err := srv.ServeStdio(context.Background(), strings.NewReader(`{"id":1,"method":"tools/list"}`), &out); err != nil {
		t.Fatal(err)
	}
	for _, choice := range []string{"preferences", "sort", "alphabetical", "recent", "priority", "filter", "all", "active", "unread", "mentions"} {
		if !strings.Contains(out.String(), `"`+choice+`"`) {
			t.Errorf("missing section preference %q", choice)
		}
	}
}

func TestIndependentMCPPermissions(t *testing.T) {
	for _, send := range []bool{false, true} {
		for _, edit := range []bool{false, true} {
			opts := Options{AllowSend: send, AllowSectionEdits: edit}
			for _, tc := range []struct {
				tool, method, args string
				allowed            bool
			}{
				{"slack_section_edit", "section_edit", `{"action":"create","team_id":"T1","name":"Focus"}`, edit},
				{"slack_section_edit", "section_edit", `{"action":"preferences","team_id":"T1","section_id":"S1","sort":"recent","filter":"unread"}`, edit},
				{"slack_send", "send", `{"channel":"C1","text":"hello"}`, send},
				{"slack_react", "react", `{"channel":"C1","ts":"1","emoji":"wave"}`, send},
			} {
				c := &mockCaller{}
				input := `{"id":1,"method":"tools/list"}` + "\n" + `{"id":2,"method":"tools/call","params":{"name":"` + tc.tool + `","arguments":` + tc.args + `}}`
				var out bytes.Buffer
				if err := NewServer(c, opts).ServeStdio(context.Background(), strings.NewReader(input), &out); err != nil {
					t.Fatal(err)
				}
				list, result, _ := strings.Cut(out.String(), "\n")
				if !strings.Contains(list, `"slack_sections"`) || strings.Contains(list, `"`+tc.tool+`"`) != tc.allowed || strings.Contains(result, `"isError":true`) == tc.allowed || (len(c.calls) == 1 && c.calls[0] == tc.method) != tc.allowed {
					t.Fatalf("%+v %s: %s calls %v", opts, tc.tool, result, c.calls)
				}
			}
		}
	}
}

func TestRejectAmbiguousSectionEdits(t *testing.T) {
	for _, args := range []string{
		`"action":"move","channel_ids":["C1"],"destination":"S1"`,
		`"action":"move","channel_ids":["C1"]`,
		`"action":"delete","section_id":"S1"`,
		`"action":"preferences","section_id":"S1"`,
		`"action":"preferences","sort":"recent"`,
		`"action":"preferences","section_id":"S1","filter":"all","sidebar_behavior":"all"`,
		`"action":"update","section_id":"S1","name":"Focus","sort":"recent"`,
		`"action":"sort","section_id":"S1"`,
		`"action":"filter","section_id":"S1"`,
	} {
		c := &mockCaller{}
		input := `{"id":1,"method":"tools/call","params":{"name":"slack_section_edit","arguments":{"team_id":"T1",` + args + `}}}`
		var out bytes.Buffer
		if err := NewServer(c, Options{AllowSectionEdits: true}).ServeStdio(context.Background(), strings.NewReader(input), &out); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), `"isError":true`) || len(c.calls) != 0 {
			t.Errorf("%s: %s calls %v", args, out.String(), c.calls)
		}
	}
}
