package tui

import (
	"encoding/json"
	"fmt"
	"image/color"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/kvkenyon/slack-rex/internal/rex"
	"github.com/kvkenyon/slack-rex/internal/store"
)

// RenderSlackMessage faithfully renders a Slack message's primary content
// (Block Kit `blocks`, `rich_text`, or `mrkdwn` `text`) plus structured `attachments`
// with colored left borders, fields, nested blocks, and footers.
func RenderSlackMessage(msg store.Message, users map[string]store.User, channels map[string]store.Channel, styles *themeStyles, width int) string {
	if styles == nil {
		def := defaultStyles()
		styles = &def
	}
	if width < 20 {
		width = 20
	}

	var sections []string

	// 1. Primary body: prefer structured Block Kit blocks when present; fall back to mrkdwn text.
	bodyRendered := ""
	if len(msg.Blocks) > 0 {
		bodyRendered = renderBlocks(msg.Blocks, users, channels, styles, width)
	}
	if strings.TrimSpace(bodyRendered) == "" && strings.TrimSpace(msg.Text) != "" {
		raw := RenderMrkdwnStyled(msg.Text, users, channels, true, styles)
		bodyRendered = lipgloss.NewStyle().Width(width).Render(raw)
	}
	if strings.TrimSpace(bodyRendered) != "" {
		sections = append(sections, bodyRendered)
	}

	// 2. Attachments (GitHub PRs, Linear, Sentry, forwarded messages, link unfurls).
	for _, att := range msg.Attachments {
		if rendered := renderAttachment(att, users, channels, styles, width); strings.TrimSpace(rendered) != "" {
			sections = append(sections, rendered)
		}
	}

	return strings.Join(sections, "\n")
}

// MessageHasVisibleContent reports whether a Slack message has anything to show.
func MessageHasVisibleContent(msg store.Message) bool {
	if strings.TrimSpace(msg.Text) != "" {
		return true
	}
	if len(msg.Blocks) > 0 || len(msg.Attachments) > 0 || len(msg.Files) > 0 || len(msg.Reactions) > 0 {
		return true
	}
	return false
}

func resolveAttachmentColor(c string) color.Color {
	c = strings.TrimSpace(c)
	switch strings.ToLower(c) {
	case "", "default":
		return lipgloss.Color("8")
	case "good":
		return lipgloss.Color("#2cbe4e")
	case "warning":
		return lipgloss.Color("#e0a800")
	case "danger":
		return lipgloss.Color("#cb2431")
	default:
		if len(c) == 6 && isHex(c) {
			return lipgloss.Color("#" + c)
		}
		if strings.HasPrefix(c, "#") && len(c) == 7 && isHex(c[1:]) {
			return lipgloss.Color(c)
		}
		return lipgloss.Color("4")
	}
}

func isHex(s string) bool {
	for _, r := range s {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
			return false
		}
	}
	return true
}

func renderAttachment(att store.Attachment, users map[string]store.User, channels map[string]store.Channel, styles *themeStyles, width int) string {
	var out []string
	if strings.TrimSpace(att.Pretext) != "" {
		pre := RenderMrkdwnStyled(att.Pretext, users, channels, true, styles)
		out = append(out, lipgloss.NewStyle().Width(width).Render(pre))
	}

	cardW := width - 3
	if cardW < 16 {
		cardW = 16
	}

	var cardLines []string
	if att.AuthorName != "" {
		authorText := RenderMrkdwnStyled(att.AuthorName, users, channels, true, styles)
		author := styles.bold.Render(authorText)
		if att.AuthorLink != "" {
			author = rex.Hyperlink(att.AuthorLink, author)
		}
		cardLines = append(cardLines, author)
	}
	if att.Title != "" {
		var title string
		if att.TitleLink != "" {
			title = rex.Hyperlink(att.TitleLink, styles.renderLink(ReplaceEmojis(sanitizeTerminalText(att.Title)), true))
		} else {
			// Slack bots like GitHub often embed <url|label> mrkdwn directly inside attachment.title!
			title = styles.bold.Render(RenderMrkdwnStyled(att.Title, users, channels, true, styles))
		}
		cardLines = append(cardLines, lipgloss.NewStyle().Width(cardW).Render(title))
	}
	if strings.TrimSpace(att.Text) != "" {
		txt := RenderMrkdwnStyled(att.Text, users, channels, true, styles)
		cardLines = append(cardLines, lipgloss.NewStyle().Width(cardW).Render(txt))
	}
	if len(att.Blocks) > 0 {
		if blk := renderBlocks(att.Blocks, users, channels, styles, cardW); strings.TrimSpace(blk) != "" {
			cardLines = append(cardLines, blk)
		}
	}
	if len(att.Fields) > 0 {
		if flds := renderAttachmentFields(att.Fields, users, channels, styles, cardW); flds != "" {
			cardLines = append(cardLines, flds)
		}
	}
	if len(cardLines) == 0 && strings.TrimSpace(att.Fallback) != "" {
		fb := RenderMrkdwnStyled(att.Fallback, users, channels, true, styles)
		cardLines = append(cardLines, lipgloss.NewStyle().Width(cardW).Render(fb))
	}
	if att.Footer != "" {
		footer := RenderMrkdwnStyled(att.Footer, users, channels, true, nil)
		cardLines = append(cardLines, styles.subtle.Width(cardW).Render(footer))
	}

	if len(cardLines) > 0 {
		stripeStyle := lipgloss.NewStyle().
			BorderLeft(true).
			BorderStyle(lipgloss.ThickBorder()).
			BorderForeground(resolveAttachmentColor(att.Color)).
			PaddingLeft(1)
		out = append(out, stripeStyle.Render(strings.Join(cardLines, "\n")))
	}
	return strings.Join(out, "\n")
}

func renderAttachmentFields(fields []store.AttachmentField, users map[string]store.User, channels map[string]store.Channel, styles *themeStyles, width int) string {
	var rows []string
	colW := (width - 2) / 2
	if colW < 18 {
		// Narrow pane: stack every field vertically.
		for _, f := range fields {
			rows = append(rows, renderOneField(f, users, channels, styles, width))
		}
		return strings.Join(rows, "\n")
	}

	for i := 0; i < len(fields); i++ {
		if fields[i].Short && i+1 < len(fields) && fields[i+1].Short {
			left := lipgloss.NewStyle().Width(colW).Render(renderOneField(fields[i], users, channels, styles, colW))
			right := lipgloss.NewStyle().Width(colW).Render(renderOneField(fields[i+1], users, channels, styles, colW))
			rows = append(rows, lipgloss.JoinHorizontal(lipgloss.Top, left, "  ", right))
			i++
		} else {
			rows = append(rows, renderOneField(fields[i], users, channels, styles, width))
		}
	}
	return strings.Join(rows, "\n")
}

func renderOneField(f store.AttachmentField, users map[string]store.User, channels map[string]store.Channel, styles *themeStyles, width int) string {
	var parts []string
	if f.Title != "" {
		parts = append(parts, styles.bold.Render(ReplaceEmojis(sanitizeTerminalText(f.Title))))
	}
	if f.Value != "" {
		parts = append(parts, lipgloss.NewStyle().Width(width).Render(RenderMrkdwnStyled(f.Value, users, channels, true, styles)))
	}
	return strings.Join(parts, "\n")
}

// --- Slack Block Kit Renderer ---

type blockEnvelope struct {
	Type      string            `json:"type"`
	Text      *textObj          `json:"text"`
	Fields    []textObj         `json:"fields"`
	Elements  []json.RawMessage `json:"elements"`
	Accessory json.RawMessage   `json:"accessory"`
	Title     *textObj          `json:"title"`
	ImageURL  string            `json:"image_url"`
	AltText   string            `json:"alt_text"`
}

type textObj struct {
	Type string `json:"type"` // mrkdwn | plain_text
	Text string `json:"text"`
}

func renderTextObj(t *textObj, users map[string]store.User, channels map[string]store.Channel, styles *themeStyles) string {
	if t == nil || strings.TrimSpace(t.Text) == "" {
		return ""
	}
	if t.Type == "plain_text" {
		return ReplaceEmojis(sanitizeTerminalText(t.Text))
	}
	return RenderMrkdwnStyled(t.Text, users, channels, true, styles)
}

func renderBlocks(rawBlocks []json.RawMessage, users map[string]store.User, channels map[string]store.Channel, styles *themeStyles, width int) string {
	var out []string
	for _, raw := range rawBlocks {
		var blk blockEnvelope
		if err := json.Unmarshal(raw, &blk); err != nil {
			continue
		}
		switch blk.Type {
		case "header":
			if txt := renderTextObj(blk.Text, users, channels, nil); txt != "" {
				out = append(out, styles.bold.Width(width).Render(txt))
			}

		case "section":
			var secParts []string
			if txt := renderTextObj(blk.Text, users, channels, styles); txt != "" {
				secParts = append(secParts, lipgloss.NewStyle().Width(width).Render(txt))
			}
			if len(blk.Fields) > 0 {
				var fieldRows []string
				colW := (width - 2) / 2
				for i := 0; i < len(blk.Fields); i++ {
					if colW >= 18 && i+1 < len(blk.Fields) {
						l := lipgloss.NewStyle().Width(colW).Render(renderTextObj(&blk.Fields[i], users, channels, styles))
						r := lipgloss.NewStyle().Width(colW).Render(renderTextObj(&blk.Fields[i+1], users, channels, styles))
						fieldRows = append(fieldRows, lipgloss.JoinHorizontal(lipgloss.Top, l, "  ", r))
						i++
					} else {
						fieldRows = append(fieldRows, lipgloss.NewStyle().Width(width).Render(renderTextObj(&blk.Fields[i], users, channels, styles)))
					}
				}
				secParts = append(secParts, strings.Join(fieldRows, "\n"))
			}
			if len(blk.Accessory) > 0 {
				if acc := renderActionElement(blk.Accessory, styles); acc != "" {
					secParts = append(secParts, acc)
				}
			}
			if len(secParts) > 0 {
				out = append(out, strings.Join(secParts, "\n"))
			}

		case "rich_text":
			if rt := renderRichTextBlock(blk.Elements, users, channels, styles, width); strings.TrimSpace(rt) != "" {
				out = append(out, rt)
			}

		case "context":
			var ctxParts []string
			for _, elRaw := range blk.Elements {
				var el struct {
					Type    string `json:"type"`
					Text    string `json:"text"`
					AltText string `json:"alt_text"`
				}
				if err := json.Unmarshal(elRaw, &el); err != nil {
					continue
				}
				switch el.Type {
				case "mrkdwn":
					if s := RenderMrkdwnStyled(el.Text, users, channels, true, styles); s != "" {
						ctxParts = append(ctxParts, s)
					}
				case "plain_text":
					if s := ReplaceEmojis(sanitizeTerminalText(el.Text)); s != "" {
						ctxParts = append(ctxParts, s)
					}
				}
			}
			if len(ctxParts) > 0 {
				out = append(out, styles.subtle.Width(width).Render(strings.Join(ctxParts, " · ")))
			}

		case "divider":
			ruleW := width
			if ruleW > 48 {
				ruleW = 48
			}
			out = append(out, styles.divider.Render(strings.Repeat("─", ruleW)))

		case "actions":
			var chips []string
			for _, elRaw := range blk.Elements {
				if chip := renderActionElement(elRaw, styles); chip != "" {
					chips = append(chips, chip)
				}
			}
			if len(chips) > 0 {
				out = append(out, lipgloss.NewStyle().Width(width).Render(strings.Join(chips, "  ")))
			}

		case "image":
			label := blk.AltText
			if blk.Title != nil && blk.Title.Text != "" {
				label = blk.Title.Text
			}
			if label == "" {
				label = "Image"
			}
			line := "🖼️ " + ReplaceEmojis(sanitizeTerminalText(label))
			if blk.ImageURL != "" {
				line = rex.Hyperlink(blk.ImageURL, styles.renderLink(line, false))
			}
			out = append(out, lipgloss.NewStyle().Width(width).Render(line))

		case "call":
			out = append(out, styles.channelText.Render("🎧 Slack Huddle"))
		}
	}
	return strings.Join(out, "\n")
}

func renderActionElement(raw json.RawMessage, styles *themeStyles) string {
	var el struct {
		Type        string   `json:"type"`
		Text        *textObj `json:"text"`
		Placeholder *textObj `json:"placeholder"`
		URL         string   `json:"url"`
		Style       string   `json:"style"`
	}
	if err := json.Unmarshal(raw, &el); err != nil {
		return ""
	}
	var label string
	if el.Text != nil && el.Text.Text != "" {
		label = ReplaceEmojis(sanitizeTerminalText(el.Text.Text))
	} else if el.Placeholder != nil && el.Placeholder.Text != "" {
		label = ReplaceEmojis(sanitizeTerminalText(el.Placeholder.Text))
	}
	if label == "" {
		return ""
	}
	chip := "[ " + label + " ]"
	switch el.Style {
	case "primary":
		chip = styles.reactionPill.Render(chip)
	case "danger":
		chip = styles.errorText.Render(chip)
	default:
		chip = styles.channelText.Render(chip)
	}
	if el.URL != "" {
		chip = rex.Hyperlink(el.URL, chip)
	}
	return chip
}

type richTextElem struct {
	Type     string            `json:"type"`
	Text     string            `json:"text"`
	URL      string            `json:"url"`
	Name     string            `json:"name"`
	SkinTone int               `json:"skin_tone"`
	UserID   string            `json:"user_id"`
	ChanID   string            `json:"channel_id"`
	Range    string            `json:"range"` // here | channel | everyone
	Style    *richTextStyle    `json:"style"`
	ListType string            `json:"style_list"` // handled via raw unmarshal below
	Indent   int               `json:"indent"`
	Elements []json.RawMessage `json:"elements"`
}

type richTextStyle struct {
	Bold   bool `json:"bold"`
	Italic bool `json:"italic"`
	Strike bool `json:"strike"`
	Code   bool `json:"code"`
}

func orderedListMarker(depth, n int) string {
	switch depth % 3 {
	case 1:
		var letters string
		for n > 0 {
			n--
			letters = string(rune('a'+n%26)) + letters
			n /= 26
		}
		return letters + ". "
	case 2:
		// Keep the output bounded for unusually large offsets.
		if n <= 3999 {
			var roman strings.Builder
			for _, digit := range []struct {
				value int
				text  string
			}{
				{1000, "m"}, {900, "cm"}, {500, "d"}, {400, "cd"},
				{100, "c"}, {90, "xc"}, {50, "l"}, {40, "xl"},
				{10, "x"}, {9, "ix"}, {5, "v"}, {4, "iv"}, {1, "i"},
			} {
				for n >= digit.value {
					roman.WriteString(digit.text)
					n -= digit.value
				}
			}
			return roman.String() + ". "
		}
	}
	return fmt.Sprintf("%d. ", n)
}

func renderRichTextBlock(elements []json.RawMessage, users map[string]store.User, channels map[string]store.Channel, styles *themeStyles, width int) string {
	var parts []string
	// Slack can split one list across adjacent elements, including around sublists.
	var counts [32]int
	for _, raw := range elements {
		var hdr struct {
			Type     string            `json:"type"`
			Style    json.RawMessage   `json:"style"`
			Indent   int               `json:"indent"`
			Offset   *int              `json:"offset"`
			Elements []json.RawMessage `json:"elements"`
		}
		if err := json.Unmarshal(raw, &hdr); err != nil {
			continue
		}
		if hdr.Type != "rich_text_list" {
			clear(counts[:])
		}
		switch hdr.Type {
		case "rich_text_section":
			s := renderRichTextSpans(hdr.Elements, users, channels, styles)
			if s != "" {
				parts = append(parts, lipgloss.NewStyle().Width(width).Render(s))
			}

		case "rich_text_quote":
			s := renderRichTextSpans(hdr.Elements, users, channels, styles)
			if s != "" {
				qW := width - 3
				if qW < 12 {
					qW = 12
				}
				parts = append(parts, styles.blockquote.Render(lipgloss.NewStyle().Width(qW).Render(s)))
			}

		case "rich_text_preformatted":
			var codeBuf strings.Builder
			for _, spRaw := range hdr.Elements {
				var sp struct {
					Text string `json:"text"`
				}
				if json.Unmarshal(spRaw, &sp) == nil {
					codeBuf.WriteString(sanitizeTerminalText(sp.Text))
				}
			}
			code := sanitizeTerminalText(strings.Trim(codeBuf.String(), "\n"))
			if code != "" {
				codeW := width - 3
				if codeW < 12 {
					codeW = 12
				}
				parts = append(parts, styles.codeBlock.Width(codeW).Render(code))
			}

		case "rich_text_list":
			var listStyle string
			_ = json.Unmarshal(hdr.Style, &listStyle)
			depth := min(max(hdr.Indent, 0), len(counts)-1)
			clear(counts[depth+1:])
			if listStyle != "ordered" {
				counts[depth] = 0
			} else if hdr.Offset != nil && *hdr.Offset >= 0 && *hdr.Offset <= 1<<31-1 {
				counts[depth] = *hdr.Offset
			}
			indent := strings.Repeat("  ", depth)
			var listLines []string
			for _, itemRaw := range hdr.Elements {
				var item struct {
					Elements []json.RawMessage `json:"elements"`
				}
				if json.Unmarshal(itemRaw, &item) != nil {
					continue
				}
				bullet := "• "
				if listStyle == "ordered" {
					counts[depth]++
					bullet = orderedListMarker(depth, counts[depth])
				}
				span := renderRichTextSpans(item.Elements, users, channels, styles)
				prefix := indent + bullet
				prefixWidth := lipgloss.Width(prefix)
				itemW := width - prefixWidth
				if itemW < 12 {
					itemW = 12
				}
				wrapped := lipgloss.NewStyle().Width(itemW).Render(span)
				wrapped = strings.ReplaceAll(wrapped, "\n", "\n"+strings.Repeat(" ", prefixWidth))
				listLines = append(listLines, prefix+wrapped)
			}
			if len(listLines) > 0 {
				parts = append(parts, strings.Join(listLines, "\n"))
			}
		}
	}
	return strings.Join(parts, "\n")
}

func renderRichTextSpans(elements []json.RawMessage, users map[string]store.User, channels map[string]store.Channel, styles *themeStyles) string {
	var b strings.Builder
	for _, raw := range elements {
		var el struct {
			Type        string         `json:"type"`
			Text        string         `json:"text"`
			URL         string         `json:"url"`
			Name        string         `json:"name"`
			ProductName string         `json:"product_name"`
			Fallback    string         `json:"fallback"`
			Value       string         `json:"value"`
			SkinTone    int            `json:"skin_tone"`
			UserID      string         `json:"user_id"`
			UsergroupID string         `json:"usergroup_id"`
			ChanID      string         `json:"channel_id"`
			Range       string         `json:"range"`
			Style       *richTextStyle `json:"style"`
		}
		if err := json.Unmarshal(raw, &el); err != nil {
			continue
		}
		switch el.Type {
		case "text":
			txt := sanitizeTerminalText(el.Text)
			if el.Style != nil && el.Style.Code {
				b.WriteString(styles.inlineCode.Render("`" + txt + "`"))
			} else {
				txt = ReplaceEmojis(txt)
				b.WriteString(applyRichStyle(txt, el.Style, styles))
			}

		case "link", "attachment_mention":
			label := sanitizeTerminalText(el.Text)
			if label == "" {
				label = sanitizeTerminalText(shortenURL(el.URL))
			}
			if strings.Contains(el.URL, "/huddle/") {
				label = "🎧 Huddle: " + label
			}
			if el.Type == "attachment_mention" && el.ProductName != "" {
				label = "[" + sanitizeTerminalText(el.ProductName) + "] " + label
			}
			styled := styles.renderLink(ReplaceEmojis(label), el.Style != nil && el.Style.Bold)
			b.WriteString(rex.Hyperlink(el.URL, styled))

		case "emoji":
			name := sanitizeTerminalText(el.Name)
			if el.SkinTone >= 2 && el.SkinTone <= 6 {
				name += fmt.Sprintf("::skin-tone-%d", el.SkinTone)
			}
			// LookupEmoji returns trusted Kitty placeholder glyphs that contain
			// terminal escape sequences; do not sanitize its result.
			b.WriteString(LookupEmoji(name))

		case "user":
			name := sanitizeTerminalText(el.UserID)
			if u, ok := users[el.UserID]; ok {
				name = sanitizeTerminalText(u.BestName())
			}
			b.WriteString(styles.mentionText.Render("@" + name))

		case "usergroup":
			label := sanitizeTerminalText(el.UsergroupID)
			if label == "" {
				label = "group"
			}
			b.WriteString(styles.mentionText.Render("@" + label))

		case "channel":
			name := sanitizeTerminalText(el.ChanID)
			if c, ok := channels[el.ChanID]; ok {
				if c.Name != "" {
					name = sanitizeTerminalText(c.Name)
				} else {
					name = sanitizeTerminalText(strings.TrimPrefix(c.DisplayName, "#"))
				}
			}
			b.WriteString(styles.channelText.Render("#" + name))
			if el.Fallback != "" {
				b.WriteString(sanitizeTerminalText(el.Fallback))
			}

		case "color":
			if el.Value != "" {
				b.WriteString(styles.inlineCode.Render(sanitizeTerminalText(el.Value)))
			}

		default:
			// Future-proof fallback: never drop unknown Slack rich_text spans into blank lines.
			if el.Text != "" {
				txt := ReplaceEmojis(sanitizeTerminalText(el.Text))
				if el.URL != "" {
					b.WriteString(rex.Hyperlink(el.URL, styles.renderLink(txt, false)))
				} else {
					b.WriteString(txt)
				}
			} else if el.Fallback != "" {
				b.WriteString(ReplaceEmojis(sanitizeTerminalText(el.Fallback)))
			} else if el.URL != "" {
				b.WriteString(rex.Hyperlink(el.URL, styles.renderLink(sanitizeTerminalText(shortenURL(el.URL)), false)))
			}
		}
	}
	return b.String()
}

func applyRichStyle(txt string, rs *richTextStyle, styles *themeStyles) string {
	if rs == nil || (!rs.Bold && !rs.Italic && !rs.Strike) {
		return txt
	}
	st := lipgloss.NewStyle()
	if rs.Bold {
		st = st.Bold(true)
	}
	if rs.Italic {
		st = st.Italic(true)
	}
	if rs.Strike {
		st = st.Foreground(lipgloss.Color("8"))
	}
	out := st.Render(txt)
	if rs.Strike {
		out = wrapAtomicSGR(out, "\x1b[9m", "\x1b[29m")
	}
	return out
}
