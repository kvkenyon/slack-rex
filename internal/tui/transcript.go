package tui

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/kvkenyon/slack-rex/internal/store"
	"github.com/rivo/uniseg"
)

// Freeze only the pane being copied. The normal message cache and scroll
// position continue to belong to Slack, even if history refreshes meanwhile.
type transcript struct {
	key                     string
	thread                  bool
	messages                []store.Message
	selected, top           int
	cache                   msgListCache
	cells                   []string // grapheme clusters, including logical newlines
	starts                  []int    // first cell of each message
	pos, anchor             int
	mode, pending, register string
	count                   int
	searching               bool
	query, search           string
	action                  *selectionPrompt
}

// Half-open indices into cells. Wrapping never changes these positions.
type cellSpan struct{ lo, hi int }

func (t *transcript) line(p int) cellSpan {
	a, b := p, p
	for a > 0 && t.cells[a-1] != "\n" {
		a--
	}
	for b < len(t.cells) && t.cells[b] != "\n" {
		b++
	}
	return cellSpan{a, b}
}

func (t *transcript) selection() cellSpan {
	a, b := t.anchor, t.pos
	if t.mode == "" {
		a = b
	}
	if a > b {
		a, b = b, a
	}
	if t.mode == "V" || t.mode == "ctrl+v" {
		return cellSpan{t.line(a).lo, t.line(b).hi}
	}
	return cellSpan{a, b + 1}
}

func (t *transcript) block(line cellSpan) cellSpan {
	col := func(p int) int { return uniseg.StringWidth(strings.Join(t.cells[t.line(p).lo:p], "")) }
	a, b := col(t.anchor), col(t.pos)
	if a > b {
		a, b = b, a
	}
	r := cellSpan{line.lo, line.lo}
	x := 0
	for i := line.lo; i < line.hi && x <= b; i++ {
		x += uniseg.StringWidth(t.cells[i])
		if x <= a {
			r.lo++
		}
		r.hi++
	}
	return r
}

func (t *transcript) selectedText() string {
	r := t.selection()
	if t.mode != "ctrl+v" {
		return strings.Join(t.cells[r.lo:r.hi], "")
	}
	var lines []string
	for i := r.lo; i <= r.hi; i++ {
		row := t.line(i)
		part := t.block(row)
		lines = append(lines, strings.Join(t.cells[part.lo:part.hi], ""))
		i = row.hi
	}
	return strings.Join(lines, "\n")
}

func wordKind(s string) int {
	r, _ := utf8.DecodeRuneInString(s)
	if unicode.IsSpace(r) {
		return 0
	}
	if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
		return 1
	}
	return 2
}

func (t *transcript) word(p int) cellSpan {
	w := wordKind(t.cells[p])
	a, b := p, p+1
	for a > 0 && wordKind(t.cells[a-1]) == w {
		a--
	}
	for b < len(t.cells) && wordKind(t.cells[b]) == w {
		b++
	}
	return cellSpan{a, b}
}

func (t *transcript) move(key string, n int) (int, bool) {
	p, c := t.pos, t.cells
	l := t.line(p)
	switch key {
	case "h", "left":
		return max(l.lo, p-n), true
	case "l", "right":
		return max(l.lo, min(l.hi-1, p+n)), true
	case "0", "home":
		return l.lo, true
	case "$", "end":
		return max(l.lo, l.hi-1), true
	case "^":
		for l.lo+1 < l.hi && wordKind(c[l.lo]) == 0 {
			l.lo++
		}
		return l.lo, true
	case "gg":
		return 0, true
	case "G":
		return t.line(len(c) - 1).lo, true
	case "j", "k", "down", "up", "ctrl+d", "ctrl+u":
		if key == "ctrl+d" || key == "ctrl+u" {
			n *= 10
		}
		col := p - l.lo
		for range n {
			if key == "j" || key == "down" || key == "ctrl+d" {
				if l.hi+1 >= len(c) {
					break
				}
				l = t.line(l.hi + 1)
			} else {
				if l.lo == 0 {
					break
				}
				l = t.line(l.lo - 1)
			}
		}
		return max(l.lo, min(l.lo+col, l.hi-1)), true
	case "w", "b", "e":
		for range n {
			switch key {
			case "w":
				p = t.word(p).hi
				for p < len(c) && wordKind(c[p]) == 0 {
					p++
				}
				if p == len(c) {
					return p - 1, true
				}
			case "b":
				p = max(0, p-1)
				for p > 0 && wordKind(c[p]) == 0 {
					p--
				}
				p = t.word(p).lo
			case "e":
				if p+1 >= len(c) {
					return p, true
				}
				p++
				for p+1 < len(c) && wordKind(c[p]) == 0 {
					p++
				}
				p = t.word(p).hi - 1
			}
		}
		return p, true
	}
	if len(key) > 1 && strings.ContainsAny(key[:1], "fFtT") {
		step := 1
		if key[0] == 'F' || key[0] == 'T' {
			step = -1
		}
		for range n {
			p += step
			for p >= l.lo && p < l.hi && c[p] != key[1:] {
				p += step
			}
			if p < l.lo || p >= l.hi {
				return 0, false
			}
		}
		if key[0] == 't' || key[0] == 'T' {
			p -= step
		}
		return p, true
	}
	return 0, false
}

func (t *transcript) object(key string, around bool) cellSpan {
	c, p := t.cells, t.pos
	l := t.line(p)
	switch key {
	case "w":
		w := t.word(p)
		if around {
			for w.hi < l.hi && wordKind(c[w.hi]) == 0 {
				w.hi++
			}
		}
		return w
	case "p":
		for l.lo > 1 && c[l.lo-2] != "\n" {
			l.lo = t.line(l.lo - 2).lo
		}
		for l.hi+1 < len(c) && c[l.hi+1] != "\n" {
			l.hi = t.line(l.hi + 1).hi
		}
		return l
	case "t":
		bars := t.pipes()
		if len(bars) < 2 {
			return cellSpan{}
		}
		if around {
			return l
		}
		for i := 1; i < len(bars); i++ {
			if p < bars[i] || i == len(bars)-1 {
				a, b := bars[i-1]+1, bars[i]
				for a < b && wordKind(c[a]) == 0 {
					a++
				}
				for b > a && wordKind(c[b-1]) == 0 {
					b--
				}
				return cellSpan{a, b}
			}
		}
	}
	for _, pair := range []string{"()", "[]", "{}", "<>", "\"\"", "''", "``"} {
		open, close := pair[:1], pair[1:]
		if key != open && key != close {
			continue
		}
		var stack []int
		for i := l.lo; i < l.hi; i++ {
			if i > l.lo && c[i-1] == `\` {
				continue
			}
			if c[i] == close && len(stack) > 0 {
				left := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				if i >= p {
					if around {
						return cellSpan{left, i + 1}
					}
					return cellSpan{left + 1, i}
				}
			} else if c[i] == open {
				stack = append(stack, i)
			}
		}
	}
	return cellSpan{}
}

func (t *transcript) pipes() []int {
	l := t.line(t.pos)
	var bars []int
	for i := l.lo; i < l.hi; i++ {
		if t.cells[i] == "|" && (i == l.lo || t.cells[i-1] != `\`) {
			bars = append(bars, i)
		}
	}
	return bars
}

func (t *transcript) find(back bool) {
	if t.search == "" {
		return
	}
	var needle []string
	g := uniseg.NewGraphemes(t.search)
	for g.Next() {
		needle = append(needle, g.Str())
	}
	size := len(t.cells)
	p := t.pos
	for range size {
		if back {
			p = (p + size - 1) % size
		} else {
			p = (p + 1) % size
		}
		if p+len(needle) <= size && slices.Equal(t.cells[p:p+len(needle)], needle) {
			t.pos = p
			return
		}
	}
}

func (m *Model) transcriptKey(msg tea.KeyPressMsg) tea.Cmd {
	t := m.copyMode.active
	key := msg.String()
	if t.action != nil {
		return m.promptKey(msg)
	}
	if t.searching {
		switch key {
		case "esc":
			t.searching = false
		case "enter":
			t.searching = false
			t.search = t.query
			t.find(false)
		case "backspace":
			_, size := utf8.DecodeLastRuneInString(t.query)
			t.query = t.query[:len(t.query)-size]
		default:
			t.query += msg.Text
		}
		return nil
	}
	if key == "esc" || key == "ctrl+c" {
		switch {
		case t.pending != "" || t.register != "" || t.count != 0:
			t.pending, t.register, t.count = "", "", 0
		case t.mode != "":
			t.mode = ""
		default:
			m.copyMode.active = nil
		}
		return nil
	}
	if msg.Text != "" {
		key = msg.Text
	}
	if t.pending == `"` {
		t.pending = ""
		if isNamedRegister(key) {
			t.register = key
		}
		return nil
	}
	if t.mode != "" && m.actionKey(t, key) {
		return nil
	}
	prefix := t.pending
	if (prefix == "" || prefix == "y") && len(key) == 1 && key[0] >= '0' && key[0] <= '9' && (key != "0" || t.count > 0) {
		t.count = min(9999, t.count*10+int(key[0]-'0'))
		return nil
	}
	switch prefix {
	case "", "y":
		switch key {
		case `"`:
			t.pending = key
			return nil
		case "y":
			if prefix == "" && t.mode == "" {
				t.pending = "y"
				return nil
			}
		case "i", "a":
			if prefix == "y" || t.mode != "" {
				t.pending += key
				return nil
			}
		case "g", "f", "F", "t", "T":
			t.pending += key
			return nil
		}
	}
	n := max(1, t.count)
	t.pending, t.count = "", 0
	yank := func(text string, linewise bool) tea.Cmd {
		m.copyMode.active = nil
		return m.finishCopy(copyResult{key: t.key, Name: t.register, Text: text, Linewise: linewise})
	}
	if prefix == "" {
		switch key {
		case "q":
			m.copyMode.active = nil
			return nil
		case "v", "V", "ctrl+v":
			if t.mode == "" {
				t.anchor = t.pos
			}
			if t.mode == key {
				t.mode = ""
			} else {
				t.mode = key
			}
			return nil
		case "o":
			if t.mode != "" {
				t.anchor, t.pos = t.pos, t.anchor
			}
			return nil
		case "/":
			t.searching = true
			t.query = ""
			return nil
		case "n", "N":
			t.find(key == "N")
			return nil
		case "enter", "y":
			if t.mode != "" {
				return yank(t.selectedText(), t.mode == "V")
			}
			prefix, key = "y", "y"
		}
	}
	operator := strings.HasPrefix(prefix, "y")
	prefix = strings.TrimPrefix(prefix, "y")
	if prefix == "i" || prefix == "a" {
		r := t.object(key, prefix == "a")
		if r.hi <= r.lo {
			return nil
		}
		if !operator {
			t.anchor, t.pos, t.mode = r.lo, r.hi-1, "v"
			return nil
		}
		if prefix == "a" && key == "t" {
			bars := t.pipes()
			var fields []string
			for i := 1; i < len(bars); i++ {
				fields = append(fields, strings.TrimSpace(strings.Join(t.cells[bars[i-1]+1:bars[i]], "")))
			}
			return yank(strings.Join(fields, "\t"), false)
		}
		return yank(strings.Join(t.cells[r.lo:r.hi], ""), key == "p")
	}
	motion := prefix + key
	if operator && motion == "y" {
		end := t.pos
		if n > 1 {
			end, _ = t.move("j", n-1)
		}
		return yank(strings.Join(t.cells[t.line(t.pos).lo:t.line(end).hi], ""), true)
	}
	if p, ok := t.move(motion, n); ok {
		if !operator {
			t.pos = p
			return nil
		}
		a, b := min(t.pos, p), max(t.pos, p)
		switch motion {
		case "j", "k", "gg", "G":
			return yank(strings.Join(t.cells[t.line(a).lo:t.line(b).hi], ""), true)
		case "h", "l", "w", "b", "0", "^":
		default:
			b++
		}
		if b > a {
			return yank(strings.Join(t.cells[a:b], ""), false)
		}
	}
	return nil
}
