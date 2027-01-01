package tui

import (
	"strings"
	"unicode"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
)

// The textarea owns the draft and cursor. Discard editor history and the
// private register on blur so neither can carry text to a different recipient.
type vimComposer struct {
	enabled, normal, visual bool
	pending, register       string
	linewise                bool
	insertStart             vimSnapshot
	undo, redo              []vimSnapshot
}

type vimSnapshot struct {
	text     string
	row, col int
}

func (v vimComposer) hint() string {
	switch {
	case v.visual:
		return "VISUAL  hjkl select · y copy · d delete · c change · Esc normal"
	case v.normal:
		return "NORMAL " + v.pending + "  i insert · v select · u undo · Esc leave"
	default:
		return "INSERT  Esc normal · Alt+Enter newline · Enter send"
	}
}

func snapshotOf(t *textarea.Model) vimSnapshot {
	return vimSnapshot{t.Value(), t.Line(), t.Column()}
}

func vimRestore(t *textarea.Model, s vimSnapshot) {
	if t.Value() != s.text {
		t.SetValue(s.text)
	}
	t.MoveToBegin()
	for t.Line() < s.row && t.Line()+1 < t.LineCount() {
		t.CursorEnd()
		t.CursorDown()
	}
	t.SetCursorColumn(s.col)
}

// Motions cross hard line breaks. Treat a non-space run (such as a URL or
// Slack mention) as one word and let the textarea snap to grapheme boundaries.
func vimWord(t *textarea.Model, s vimSnapshot, key string) {
	text := []rune(s.text)
	i := 0
	for range s.row {
		for text[i] != '\n' {
			i++
		}
		i++
	}
	i += s.col
	if key == "b" {
		for i > 0 && unicode.IsSpace(text[i-1]) {
			i--
		}
		for i > 0 && !unicode.IsSpace(text[i-1]) {
			i--
		}
	} else {
		if key == "w" {
			for i < len(text) && !unicode.IsSpace(text[i]) {
				i++
			}
		} else if i < len(text) {
			i++
		}
		for i < len(text) && unicode.IsSpace(text[i]) {
			i++
		}
		if key == "e" {
			for i+1 < len(text) && !unicode.IsSpace(text[i+1]) {
				i++
			}
		}
	}
	prefix := string(text[:i])
	s.row = strings.Count(prefix, "\n")
	s.col = len([]rune(prefix[strings.LastIndexByte(prefix, '\n')+1:]))
	vimRestore(t, s)
}

func (v *vimComposer) remember(s vimSnapshot) {
	v.undo = append(v.undo, s)
	if len(v.undo) > 50 {
		v.undo = v.undo[1:]
	}
	v.redo = nil
}

func (v *vimComposer) leaveVisual(t *textarea.Model) {
	// Forward selections end one character past the last highlighted cell.
	if _, end, ok := t.Selection(); ok && t.Line() == end.Row && t.Column() == end.Col {
		t.SetCursorColumn(end.Col - 1)
	}
	t.ClearSelection()
	v.visual = false
}

// Only the Slack draft participates in autocomplete and transcript registers.
func (m *Model) vimKey(key string) bool {
	v := &m.vim
	if !v.normal && key == "esc" {
		m.clearComposerAutocomplete()
	}
	if v.normal && !v.visual && key != "esc" && m.copyKey != "" {
		switch {
		case v.pending == "" && key == `"`:
			v.pending = key
			return true
		case v.pending == `"` && isNamedRegister(key):
			v.pending += strings.ToLower(key)
			return true
		case strings.HasPrefix(v.pending, `"`) && len(v.pending) == 2:
			reg := m.copyMode.named[v.pending[1]]
			v.pending = ""
			if (key != "p" && key != "P") || reg.Text == "" || reg.key != m.activeKey() {
				return true
			}
			saved, linewise := v.register, v.linewise
			defer func() { v.register, v.linewise = saved, linewise }()
			v.register, v.linewise = reg.Text, reg.Linewise
		}
	}
	return v.edit(&m.composer, key)
}

// Each input owns its modes, undo history, and unnamed register. Only Insert
// mode and an unhandled Normal Escape fall through to the input's own handler.
func (v *vimComposer) edit(t *textarea.Model, key string) bool {
	if !v.normal {
		if key != "esc" {
			return false
		}
		if v.insertStart.text != t.Value() {
			v.remember(v.insertStart)
		}
		t.ClearSelection()
		t.SetCursorColumn(t.Column() - 1)
		v.normal = true
		return true
	}
	if key == "esc" {
		if v.pending == "" && !v.visual {
			return false // existing composer exit, including edit/attachment cancellation
		}
		v.pending = ""
		v.leaveVisual(t)
		return true
	}

	before := snapshotOf(t)
	lines := strings.Split(before.text, "\n")
	row, col := before.row, before.col
	line := []rune(lines[row])
	move := func(code rune, selectText bool) {
		var mod tea.KeyMod
		if selectText {
			mod = tea.ModShift
		}
		*t, _ = t.Update(tea.KeyPressMsg{Code: code, Mod: mod})
	}
	insert := func() {
		v.normal, v.visual = false, false
		v.insertStart = before
	}
	if v.visual {
		switch key {
		case "h", "j", "k", "l":
			// The textarea has an exclusive selection end. When reversing the
			// first selected cell, keep that cell in the selection.
			if key == "h" && col > 0 {
				start, end, ok := t.Selection()
				if ok && row == end.Row && col == end.Col && row == start.Row {
					t.SetCursorColumn(col - 1)
					single := t.Column() == start.Col
					t.SetCursorColumn(col)
					if single {
						if start.Col == 0 {
							return true
						}
						t.ClearSelection()
						move(tea.KeyLeft, true)
					}
				}
			}
			move(vimArrows[key], true)
		case "v":
			v.leaveVisual(t)
		case "d", "x", "c", "y":
			if t.HasSelection() {
				v.register, v.linewise = t.SelectedText(), false
				if key == "y" {
					start, _, _ := t.Selection()
					vimRestore(t, vimSnapshot{before.text, start.Row, start.Col})
				} else {
					t.DeleteSelection()
					if key == "c" {
						insert()
					} else {
						v.remember(before)
					}
				}
			}
			t.ClearSelection()
			v.visual = false
		}
		return true
	}

	key, v.pending = v.pending+key, ""
	cut := func(start, end int) {
		if start < end {
			v.register, v.linewise = string(line[start:end]), false
			lines[row] = string(line[:start]) + string(line[end:])
			vimRestore(t, vimSnapshot{strings.Join(lines, "\n"), row, start})
		}
	}
	switch key {
	case "g", "d", "c", "y", "di", "ci":
		v.pending = key
	case "h", "j", "k", "l":
		if (key != "h" || col > 0) && (key != "l" || col < len(line)) {
			move(vimArrows[key], false)
		}
	case "gg":
		t.MoveToBegin()
	case "G":
		t.MoveToEnd()
	case "0", "I", "^":
		t.CursorStart()
		if key != "0" {
			t.SetCursorColumn(len(line) - len([]rune(strings.TrimLeftFunc(lines[row], unicode.IsSpace))))
		}
		if key == "I" {
			insert()
		}
	case "$", "A":
		t.CursorEnd()
		if key == "A" {
			insert()
		}
	case "i", "a":
		if key == "a" && col < len(line) {
			move(tea.KeyRight, false)
		}
		insert()
	case "o", "O":
		if key == "o" {
			t.CursorEnd()
		} else {
			t.CursorStart()
		}
		t.InsertString("\n")
		if key == "O" && t.Line() > row {
			t.CursorUp()
		}
		insert()
	case "v":
		v.visual = true
		move(tea.KeyRight, true)
	case "x":
		if col < len(line) {
			move(tea.KeyRight, false)
			cut(col, t.Column())
		}
	case "D", "C":
		cut(col, len(line))
		if key == "C" {
			insert()
		}
	case "dd", "yy", "cc":
		v.register, v.linewise = lines[row], true
		if key == "yy" {
			return true
		}
		if key == "cc" || len(lines) == 1 {
			lines[row] = ""
		} else {
			lines = append(lines[:row], lines[row+1:]...)
		}
		vimRestore(t, vimSnapshot{strings.Join(lines, "\n"), min(row, len(lines)-1), 0})
		if key == "cc" {
			insert()
		}
	case "p", "P":
		if v.linewise {
			if key == "p" {
				t.CursorEnd()
				t.InsertString("\n" + v.register)
			} else {
				t.CursorStart()
				t.InsertString(v.register + "\n")
				t.CursorUp()
			}
			t.CursorStart()
		} else if v.register != "" {
			if key == "p" && col < len(line) {
				move(tea.KeyRight, false)
			}
			t.InsertString(v.register)
			t.SetCursorColumn(t.Column() - 1)
		}
	case "u", "ctrl+r":
		from, to := &v.undo, &v.redo
		if key == "ctrl+r" {
			from, to = to, from
		}
		if n := len(*from); n > 0 {
			*to = append(*to, before)
			vimRestore(t, (*from)[n-1])
			*from = (*from)[:n-1]
		}
		return true
	case "w", "b", "e":
		vimWord(t, before, key)
	case "cw", "dw", "ciw", "diw":
		start, end := col, col
		space := col < len(line) && unicode.IsSpace(line[col])
		if key == "ciw" || key == "diw" {
			for start > 0 && unicode.IsSpace(line[start-1]) == space {
				start--
			}
		}
		for end < len(line) && unicode.IsSpace(line[end]) == space {
			end++
		}
		if key == "dw" {
			for end < len(line) && unicode.IsSpace(line[end]) {
				end++
			}
		}
		cut(start, end)
		if key[0] == 'c' {
			insert()
		}
	}
	if v.normal && !v.visual {
		if before.text != t.Value() {
			v.remember(before)
		}
		if t.Column() > 0 && t.Column() == len([]rune(strings.Split(t.Value(), "\n")[t.Line()])) {
			t.SetCursorColumn(t.Column() - 1)
		}
	}
	return true
}

var vimArrows = map[string]rune{"h": tea.KeyLeft, "j": tea.KeyDown, "k": tea.KeyUp, "l": tea.KeyRight}
