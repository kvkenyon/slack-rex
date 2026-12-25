package main

import (
	"context"
	"errors"
	"io"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/kvkenyon/slack-rex/internal/rpc"
	"github.com/kvkenyon/slack-rex/internal/store"
)

func TestSectionsOfflineList(t *testing.T) {
	var out strings.Builder
	call := func(_ context.Context, method string, params, dst any) error {
		if method != "sections" || params != (rpc.SectionsParams{TeamID: "T1"}) {
			t.Fatalf("unexpected request %s %+v", method, params)
		}
		*dst.(*map[string]rpc.SectionLayout) = map[string]rpc.SectionLayout{"T1": {Sections: []store.Section{
			{ID: "S1", Type: "standard", Name: "Plan\x1b[31m", ChannelIDs: []string{"C1", "C2"}},
		}}}
		return nil
	}
	if err := runSections(call, &out, []string{"--team", "T1", "list"}); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"cached", "S1", "Plan", "C1", "C2"} {
		if !strings.Contains(out.String(), s) || strings.Contains(out.String(), "\x1b") {
			t.Fatalf("unsafe or incomplete output %q", out.String())
		}
	}
}

func TestSectionsEdits(t *testing.T) {
	emoji := "rocket"
	clear := ""
	for _, tc := range []struct {
		args string
		want rpc.SectionEditParams
	}{
		{"create Plan rocket", rpc.SectionEditParams{Action: "create", Name: "Plan", Emoji: &emoji}},
		{"rename S1 Plan", rpc.SectionEditParams{Action: "update", SectionID: "S1", Name: "Plan"}},
		{"emoji S1 ", rpc.SectionEditParams{Action: "update", SectionID: "S1", Emoji: &clear}},
		{"emoji S1 rocket", rpc.SectionEditParams{Action: "update", SectionID: "S1", Emoji: &emoji}},
		{"sort S1 alphabetical", rpc.SectionEditParams{Action: "preferences", SectionID: "S1", Sort: "alphabetical"}},
		{"sort S1 recent", rpc.SectionEditParams{Action: "preferences", SectionID: "S1", Sort: "recent"}},
		{"sort S1 priority", rpc.SectionEditParams{Action: "preferences", SectionID: "S1", Sort: "priority"}},
		{"filter S1 all", rpc.SectionEditParams{Action: "preferences", SectionID: "S1", Filter: "all"}},
		{"filter S1 active", rpc.SectionEditParams{Action: "preferences", SectionID: "S1", Filter: "active"}},
		{"filter S1 unread", rpc.SectionEditParams{Action: "preferences", SectionID: "S1", Filter: "unread"}},
		{"filter S1 mentions", rpc.SectionEditParams{Action: "preferences", SectionID: "S1", Filter: "mentions"}},
		{"reorder S2 S1", rpc.SectionEditParams{Action: "reorder", Order: []string{"S2", "S1"}}},
		{"move S1 C1", rpc.SectionEditParams{Action: "move", SectionID: "S1", ChannelIDs: []string{"C1"}}},
		{"move default C1 C2", rpc.SectionEditParams{Action: "move", ChannelIDs: []string{"C1", "C2"}}},
	} {
		t.Run(tc.args, func(t *testing.T) {
			tc.want.TeamID = "T1"
			var out strings.Builder
			call := func(_ context.Context, method string, params, dst any) error {
				if method != "section_edit" || !reflect.DeepEqual(params, tc.want) {
					t.Fatalf("unexpected request %s %+v", method, params)
				}
				*dst.(*rpc.SectionLayout) = rpc.SectionLayout{Editable: true, Sections: []store.Section{{ID: "S1", Name: "Plan"}}}
				return nil
			}
			if err := runSections(call, &out, strings.Split("--team T1 "+tc.args, " ")); err != nil || !strings.Contains(out.String(), "Plan") {
				t.Fatalf("layout %q, error %v", out.String(), err)
			}
		})
	}
}

func TestSectionsDeletion(t *testing.T) {
	for _, suffix := range []string{"", " --confirm-count -1", " --confirm-count 0", " --confirm-count 2"} {
		called := false
		call := func(_ context.Context, method string, params, dst any) error {
			called = true
			p := params.(rpc.SectionEditParams)
			if method != "section_edit" || p.Action != "delete" || p.TeamID != "T1" || p.SectionID != "S1" || p.ConfirmCount == nil || suffix != " --confirm-count "+strconv.Itoa(*p.ConfirmCount) {
				t.Fatalf("unexpected deletion %+v", p)
			}
			return nil
		}
		err := runSections(call, io.Discard, strings.Fields("--team T1 delete S1"+suffix))
		valid := suffix == " --confirm-count 0" || suffix == " --confirm-count 2"
		if (err == nil) != valid || called != valid {
			t.Errorf("%q: called=%v error=%v", suffix, called, err)
		}
	}
}

func TestSectionsFailures(t *testing.T) {
	for _, tc := range []struct{ args, reason string }{
		{"create Plan", "daemon closed connection without response"},
		{"move S1 FOREIGN", "unknown or repeated conversation in this workspace"},
		{"delete STAR --confirm-count 1", "only custom sections can be deleted"},
		{"rename STAR Plan", "only custom sections can be edited"},
		{"move S1 C1 C2", "move unconfirmed for C2"},
		{"sort S1 manual", ""},
		{"filter S1 global", ""},
		{"sort STAR recent", "only custom sections can be edited"},
		{"filter S1 unread", "enable per-section filters in Slack"},
	} {
		t.Run(tc.args, func(t *testing.T) {
			var out strings.Builder
			calls := 0
			call := func(_ context.Context, method string, params, dst any) error {
				calls++
				return errors.New(tc.reason)
			}
			err := runSections(call, &out, strings.Split("--team T1 "+tc.args, " "))
			if err == nil || out.Len() != 0 {
				t.Fatalf("expected failure, got %v %q", err, out.String())
			}
			if tc.reason == "" {
				if calls != 0 || !strings.Contains(err.Error(), "unsupported") {
					t.Fatalf("expected unsupported, got %v (%d calls)", err, calls)
				}
			} else if calls != 1 || !strings.Contains(err.Error(), tc.reason) || !strings.Contains(err.Error(), "before retrying") {
				t.Fatalf("expected actionable failure, got %v (%d calls)", err, calls)
			}
		})
	}
}

func TestSectionFlagsAfterAction(t *testing.T) {
	for _, args := range []string{"list --team T1", "delete S1 --confirm-count 0 --team=T1", "--team T1 --confirm-count=0 delete S1"} {
		calls := 0
		err := runSections(func(_ context.Context, method string, params, dst any) error {
			calls++
			if method == "sections" {
				if params.(rpc.SectionsParams).TeamID != "T1" {
					t.Fatal(params)
				}
				*dst.(*map[string]rpc.SectionLayout) = map[string]rpc.SectionLayout{"T1": {}}
			} else {
				p := params.(rpc.SectionEditParams)
				if p.TeamID != "T1" || p.Action != "delete" || p.SectionID != "S1" || p.ConfirmCount == nil || *p.ConfirmCount != 0 {
					t.Fatal(p)
				}
			}
			return nil
		}, io.Discard, strings.Fields(args))
		if err != nil || calls != 1 {
			t.Fatalf("%q: calls=%d err=%v", args, calls, err)
		}
	}
	if err := runSections(nil, io.Discard, strings.Fields("create Docs --team T1 --confirm-count 1")); err == nil {
		t.Fatal("unexpected confirmation accepted")
	}
}
