package tui

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kvkenyon/slack-rex/internal/rex"
	"github.com/kvkenyon/slack-rex/internal/rpc"
	"github.com/kvkenyon/slack-rex/internal/store"
)

func TestTrustedCustomEmojiGlyphPreservedInReactionsAndRichText(t *testing.T) {
	t.Cleanup(func() { SetActiveEmojiTeam("") })
	glyph := rex.RenderKittyPlaceholderGrid(7, 2, 1)
	SetActiveEmojiTeam("TTestEmojiGlyph")
	SetCustomEmojiGlyphForTeam("TTestEmojiGlyph", "evidence_parrot", glyph)

	if got := FormatReactions([]store.Reaction{{Name: "evidence_parrot", Count: 1}}); !strings.Contains(got, glyph) {
		t.Errorf("FormatReactions stripped trusted custom emoji glyph: got %q, want it to contain %q", got, glyph)
	}

	block := json.RawMessage(`{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"emoji","name":"evidence_parrot"}]}]}`)
	out := RenderSlackMessage(store.Message{Blocks: []json.RawMessage{block}}, nil, nil, nil, 80)
	if !strings.Contains(out, glyph) {
		t.Errorf("RenderSlackMessage rich_text stripped trusted custom emoji glyph: got %q, want it to contain %q", out, glyph)
	}
}

func TestSectionPreservesTrustedGlyph(t *testing.T) {
	msg := navigationFixture()
	msg.sections["TA"].Sections[0].Emoji = "section_parrot"
	msg.sections["TA"].Sections[0].Name = "Launch\x1b[2J"
	glyph := rex.RenderKittyPlaceholderGrid(7, 2, 1)
	SetCustomEmojiGlyphForTeam("", "section_parrot", glyph)
	t.Cleanup(func() { SetCustomEmojiGlyphForTeam("", "section_parrot", "") })
	view := navigationModel("", msg).View().Content
	if !strings.Contains(view, glyph) || strings.Contains(view, "\x1b[2J") {
		t.Errorf("unsafe label or missing trusted glyph %q", glyph)
	}
}

func TestSectionEmojiUsesOwningTeam(t *testing.T) {
	msg := navigationFixture()
	msg.sections["TA"].Sections[0].Emoji = "review_icon"
	msg.sections["TB"] = rpc.SectionLayout{Sections: []store.Section{{Type: "standard", ID: "S2", Name: "Beta", Emoji: "review_icon"}}}
	msg.emojis = []store.CustomEmoji{{TeamID: "TA", Name: "review_icon", AliasFor: "rocket"}, {TeamID: "TB", Name: "review_icon", AliasFor: "wave"}}
	m := navigationModel("", msg)
	for team, want := range map[string]string{"TA": "🚀", "TB": "👋"} {
		key := customSectionKey(team, msg.sections[team].Sections[0].ID)
		found := false
		for _, row := range m.sidebarRows {
			if row.channel == nil && row.sectionKey == key {
				found = strings.Contains(row.section, want)
			}
		}
		if !found {
			t.Errorf("%s missing %s", team, want)
		}
	}
}
