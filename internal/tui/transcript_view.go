package tui

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/rivo/uniseg"
)

// Keep the ordinary styled Slack rows wherever possible. Structured blocks
// sometimes change with pane width (columns, borders, truncated links); in
// that case reflow the actual copy text so the highlight and yank agree.
func (t *transcript) wrap(i int, styled string, width int) (string, []cellSpan) {
	start, end := t.starts[i], len(t.cells)
	if i+1 < len(t.starts) {
		end = t.starts[i+1] - 2
	}
	plain := strings.Join(t.cells[start:end], "")
	mapRows := func(body string) []cellSpan {
		rest, pos := plain, start
		var rows []cellSpan
		for _, line := range strings.Split(ansi.Strip(body), "\n") {
			line = strings.TrimRight(line, " ")
			for len(rest) > 0 && !strings.HasPrefix(rest, line) && (rest[0] == ' ' || rest[0] == '\n') {
				rest = rest[1:]
				pos++
			}
			if !strings.HasPrefix(rest, line) || ansi.StringWidth(line) > width {
				return nil
			}
			next := pos + uniseg.GraphemeClusterCount(line)
			rows = append(rows, cellSpan{pos, next})
			pos, rest = next, rest[len(line):]
			if strings.HasPrefix(rest, "\n") {
				rest = rest[1:]
				pos++
			}
		}
		if strings.TrimSpace(rest) != "" {
			return nil
		}
		return rows
	}
	if rows := mapRows(styled); rows != nil {
		return styled, rows
	}
	body := ansi.Hardwrap(plain, width, true)
	return body, mapRows(body)
}

func (t *transcript) cursorRow(flat []msgLineMeta) int {
	row := 0
	for i, fm := range flat {
		if fm.copyRow == nil {
			continue
		}
		if fm.copyRow.lo > t.pos {
			break
		}
		row = i
	}
	return row
}

func (t *transcript) highlight(line string, row cellSpan) string {
	s := t.selection()
	if t.mode == "ctrl+v" && row.lo >= s.lo && row.lo < s.hi {
		s = t.block(t.line(row.lo))
	}
	a, b := max(row.lo, s.lo), min(row.hi, s.hi)
	if a >= b {
		if t.pos == row.lo && row.lo == row.hi {
			return "  \x1b[7m \x1b[27m"
		}
		return line
	}
	x := 2 + uniseg.StringWidth(strings.Join(t.cells[row.lo:a], ""))
	y := x + uniseg.StringWidth(strings.Join(t.cells[a:b], ""))
	return ansi.Cut(line, 0, x) + "\x1b[7m" + ansi.Strip(ansi.Cut(line, x, y)) + "\x1b[27m" + ansi.Cut(line, y, ansi.StringWidth(line))
}

func (m *Model) transcriptHint(t *transcript) string {
	if p := t.action; p != nil {
		switch {
		case p.busy:
			return "Submitting selection…"
		case p.err != "":
			return m.styles.errorText.Render(p.err)
		case p.preview:
			return "PREVIEW · j/k scroll · q back · Ctrl+Y submit"
		}
		mode, cancel := "QUESTION", "Esc cancel"
		if p.vim.enabled {
			switch {
			case p.vim.visual:
				mode, cancel = "VISUAL", "Esc normal"
			case p.vim.normal:
				mode, cancel = "NORMAL "+p.vim.pending, "i insert · q/Esc cancel"
			default:
				mode, cancel = "INSERT", "Esc normal"
			}
		}
		return mode + " · Ctrl+Y submit · Ctrl+P preview · " + cancel
	}
	if t.searching {
		return "/" + sanitizeTerminalText(t.query) + "▎"
	}
	mode := map[string]string{"": "COPY", "v": "VISUAL", "V": "VISUAL LINE", "ctrl+v": "VISUAL BLOCK"}[t.mode]
	if t.pending != "" {
		mode += " " + t.pending
	}
	if t.mode != "" {
		if m.copyAction != "" && len(m.copyActionKeys) > 0 {
			mode += " · " + sanitizeTerminalText(m.copyActionKeys[0]) + " ask"
		}
		return mode + " · y copy · o swap ends · Esc clear"
	}
	return mode + " · v/V select · Ctrl+V block · y yank · / search · q exit"
}
