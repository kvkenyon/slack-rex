package tui

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
)

type transcriptCopy struct {
	prefix bool
	last   copyResult
	named  map[byte]copyResult
}

// Don't consume ordinary draft text or intercept Ctrl+C.
var copyBinding = regexp.MustCompile(`^(f([1-9]|1[0-2])|(alt|ctrl)\+[a-z])( [a-z])?$`)

func validCopyKey(key string) bool {
	return key == "" || (!strings.HasPrefix(key, "ctrl+c") && copyBinding.MatchString(key))
}

type copyResult struct {
	key      string
	err      error
	Name     string
	Text     string
	Linewise bool
}

// Build from message bodies, not terminal cells: soft wraps, pane borders and
// timestamps must not become part of a text object or a multi-line yank.
func (m *Model) copyTranscript() (string, int) {
	msgs, selected := m.messages, m.msgIdx
	thread := m.threadOpen && (m.focus == focusThread || m.focus == focusComposer || m.popoutMode)
	if thread {
		msgs, selected = m.threadMsgs, m.threadIdx
	}
	if m.activeChan == nil || selected < 0 || selected >= len(msgs) {
		return "", 0
	}
	var text strings.Builder
	row := 1
	for i, msg := range msgs {
		if msg.TeamID != m.activeChan.TeamID || msg.ChannelID != m.activeChan.ID ||
			(thread && msg.TS != m.threadTS && msg.ThreadTS != m.threadTS) {
			return "", 0
		}
		part := extractMessageCopyText(msg, m.userByID, m.channelByID, &m.styles)
		if i > 0 {
			text.WriteString("\n\n")
		}
		if i < selected {
			row += 2 + strings.Count(part, "\n")
		}
		text.WriteString(part)
	}
	return text.String(), row
}

// The transcript goes to stdin as data, never into a command or a file.
// Only the explicit yank comes back, through a private, short-lived directory.
const copySetup = `lua
vim.bo.buftype = 'nofile'
vim.bo.bufhidden = 'wipe'
vim.bo.modifiable = false
vim.bo.readonly = true
vim.opt.wrap = true
vim.opt.linebreak = true
vim.opt.cursorline = true
vim.opt.ruler = true
vim.opt.laststatus = 2
vim.opt.statusline = ' Slack COPY   v/V select   y yank   / search   q cancel %= %l:%c '
vim.api.nvim_win_set_cursor(0, {tonumber(vim.env.SLACK_COPY_ROW), 0})
vim.cmd('normal! zz')
vim.keymap.set('n', 'q', '<Cmd>qa!<CR>')
vim.keymap.set('n', '<Esc>', '<Cmd>qa!<CR>')
vim.keymap.set('n', '<CR>', 'yy')
vim.keymap.set('x', '<CR>', 'y')
local function finish(name, text, linewise)
  local result = {Name=name, Text=text, Linewise=linewise}
  if vim.fn.writefile({vim.json.encode(result)}, vim.env.SLACK_COPY_RESULT) == 0 then
    vim.schedule(function() vim.cmd('qa!') end)
  end
end
vim.api.nvim_create_autocmd('TextYankPost', {callback = function()
  local e = vim.v.event
  if e.operator == 'y' then
    finish(e.regname, table.concat(e.regcontents, '\n'), e.regtype == 'V')
  end
end})

-- Pipe tables are plain text in Slack. Byte columns match Lua string indices
-- even when a cell contains a wide character.
local function table_yank(keys)
  local line = vim.api.nvim_get_current_line()
  if not line:match('^%s*|.*|%s*$') then
    vim.cmd('normal! ' .. keys)
    return
  end
  local cells, col = {}, vim.fn.col('.')
  local left = line:find('|')
  local current = 1
  for right in line:gmatch('()|') do
    if right > left and line:sub(right-1, right-1) ~= '\\' then
      table.insert(cells, vim.trim(line:sub(left+1, right-1)))
      if col >= left then current = #cells end
      left = right
    end
  end
  local name = vim.v.register
  local text = keys == 'yat' and table.concat(cells, '\t') or cells[current]
  if text then finish(name == '"' and '' or name, text, false) end
end
vim.keymap.set('n', 'yit', function() table_yank('yit') end)
vim.keymap.set('n', 'yat', function() table_yank('yat') end)
`

func copyEditor(text string, row int, path string) *exec.Cmd {
	cmd := exec.Command("nvim", "-u", "NONE", "-i", "NONE", "-n", "--noplugin",
		"--cmd", "set nomodeline noswapfile noundofile nobackup nowritebackup",
		"-c", copySetup, "-")
	cmd.Stdin = strings.NewReader(text + "\n")
	cmd.Env = append(os.Environ(), "SLACK_COPY_ROW="+strconv.Itoa(row), "SLACK_COPY_RESULT="+path)
	return cmd
}

func (m *Model) openTranscript() tea.Cmd {
	text, row := m.copyTranscript()
	if text == "" {
		return m.setStatus("No messages to copy")
	}
	if _, err := exec.LookPath("nvim"); err != nil {
		return m.setError("Copy mode needs nvim on PATH")
	}
	dir, err := os.MkdirTemp("", "slack-copy-*")
	if err != nil {
		return m.setError(err.Error())
	}
	path, key := filepath.Join(dir, "yank"), m.activeKey()
	m.vim.pending = ""
	return tea.ExecProcess(copyEditor(text, row, path), func(err error) tea.Msg {
		defer os.RemoveAll(dir)
		return readCopyResult(path, key, err)
	})
}

func readCopyResult(path, key string, err error) copyResult {
	result := copyResult{key: key, err: err}
	if err != nil {
		return result
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return result // q or Escape
	}
	if err == nil {
		err = json.Unmarshal(b, &result)
	}
	result.err = err
	return result
}

func isNamedRegister(name string) bool {
	return len(name) == 1 && (name[0] >= 'A' && name[0] <= 'Z' || name[0] >= 'a' && name[0] <= 'z')
}

func (m *Model) finishCopy(result copyResult) tea.Cmd {
	if result.err != nil {
		return m.setError("Copy mode: " + result.err.Error())
	}
	if result.key != m.activeKey() || result.Text == "" {
		return nil
	}
	if isNamedRegister(result.Name) {
		if !m.vim.enabled {
			return m.setStatus("Named registers need SLACK_REX_VIM=1. Use y to copy to the clipboard.")
		}
		if m.copyMode.named == nil {
			m.copyMode.named = make(map[byte]copyResult)
		}
		name := strings.ToLower(result.Name)
		if prev, ok := m.copyMode.named[name[0]]; ok && prev.key == result.key && result.Name != name {
			if prev.Linewise {
				prev.Text += "\n"
			}
			result.Text = prev.Text + result.Text
			result.Linewise = prev.Linewise || result.Linewise
		}
		m.copyMode.named[name[0]] = result
		return m.setStatus("Copied to register " + name)
	}
	if m.vim.enabled {
		m.copyMode.last = result
		m.vim.register, m.vim.linewise = result.Text, result.Linewise
	}
	return m.yankTextCmd(result.Text, "selection")
}
