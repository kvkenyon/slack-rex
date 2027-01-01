# slack-rex

> **Never open Electron Slack again.**  
> A fast, single-binary, multi-workspace Slack terminal client & AI-agent bridge — works standalone in **Ghostty, Kitty, WezTerm, Alacritty, iTerm2, tmux, Zellij**, and any modern terminal, with optional deep integration for **[Rex](https://www.superlogical.com/rex)**.

[![CI](https://github.com/kvkenyon/slack-rex/actions/workflows/ci.yml/badge.svg)](https://github.com/kvkenyon/slack-rex/actions/workflows/ci.yml)
[![Go](https://img.shields.io/badge/Go-1.27+-00ADD8?logo=go&logoColor=white)](https://go.dev)
[![Bubble Tea v2](https://img.shields.io/badge/Bubble%20Tea-v2%20%2B%20Ultraviolet-FF69B4)](https://charm.land)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Zero Admin Approval](https://img.shields.io/badge/Slack%20Admin%20Approval-Not%20Required-2cbe4e)](#2-authenticate-zero-admin-approval)

<p align="center">
  <img src="docs/demo.webp" alt="slack-rex demo: GitHub PR card & inline Kitty latency chart, Priority Triage (T), instant SQLite FTS5 Search (/), Agent Draft live send, and Zen Mode (Z)" width="100%" />
</p>
<p align="center"><sub>Recorded live with <code>slack-rex --demo</code> — zero login, zero Electron, 38 MB RAM.</sub></p>

## Why `slack-rex`?

Most terminal Slack clients require workspace admin approval for a custom OAuth app, render raw JSON or mangled `<url|text>`, break on emoji widths, can't display screenshots, and know nothing about your terminal workflow.

| | Electron Slack | `slack-rex` |
|---|---|---|
| **Memory footprint** | ~1.2–1.8 GB RAM | **~35–50 MB RAM** (single static Go binary) |
| **Workspace admin approval** | Required for custom bots/MCP | **None** (`auth --desktop` or browser `Copy as cURL`) |
| **Search latency** | Network round-trip | **`<10ms`** local SQLite FTS5 + Hybrid/Semantic vectors |
| **AI agent safety** | Custom OAuth app / full send perms | **Daemon-enforced `agent.sock`** (read + stage drafts only by default) |
| **Focus & triage** | Noisy badges | **Priority Triage (`T`)** + **Zen / Focus Mode (`Z`)** |
| **Try without logging in** | — | **`slack-rex --demo`** (100% offline mock workspace) |

`slack-rex` is built to be an **actual daily-driver replacement** for the Electron app:

- **Zero Admin Approval & Multi-Workspace** — Imports your already signed-in macOS Slack Desktop session in one command (`slack-rex auth --desktop`, decrypted locally via macOS Keychain) or from a browser `Copy as cURL` snippet (`slack-rex auth --curl`). Credentials live exclusively in macOS Keychain (`security -i` via stdin, isolated per `SLACK_REX_HOME`).
- **Game-Loop Framebuffer (Bubble Tea v2 + Ultraviolet)** — Double-buffered 2D cell grid with cell-level diffing, **DEC Mode 2026 Synchronized Output**, and cached message-list rendering. Zero tearing, zero flicker, silky 1-line macOS trackpad momentum scrolling.
- **Works in Any Terminal (No Rex Required)** — Runs standalone on macOS & Linux in **Ghostty, Kitty, WezTerm, iTerm2, Alacritty, Terminal.app, tmux, and Zellij**. Inline images & sender avatars render via Kitty Graphics Protocol where supported and automatically fall back to crisp colored half-blocks (`▀`) everywhere else. Pop-out tabs (`p`) and floating panes (`f`) adapt natively to **tmux**, **Zellij**, **Kitty**, **WezTerm**, and **Rex**.
- **Priority Triage (`T`) & Zen / Focus Mode (`Z`)** — Superhuman-style P0–P3 missed-message triage queue with instant Ack/Reply/Sweep, plus timed Zen Mode (`slack-rex zen 1h`) that silences alerts until you're ready to catch up.
- **Sender Avatars, Inline Images & Custom Workspace Emojis** — Renders user & bot/app profile icons, photos, screenshots, and custom emojis inline with automatic viewport clipping, fullscreen zoom (`v`), drag-and-drop file upload, and `Ctrl+V` clipboard screenshot paste (macOS & Linux Wayland/X11).
- **Vim Ergonomics + Full Mouse Support** — Unified **Unreads feed** (channels, DMs & unread threads together), live online presence (`●`/`○`), `/` fuzzy sidebar filter, inline `@user` / `#channel` / `:emoji:` autocomplete, native macOS/Linux desktop notifications, **drag-to-select copy** + Vim yank (`y`/`Y`), Back/Forward history (`b`/`B`), interactive **Settings screen** (`,` / `S`), and **iCloud Drive / Google Drive** SQLite snapshot sync (`slack-rex cloud`).
- **Built for AI Coding Agents & MCP** — Persistent local daemon with a pure-Go **SQLite WAL + FTS5** cache and a daemon-enforced read/draft-only **`agent.sock`** for `slack-rex mcp`. Press **`A`** for native **Agent Handoff** (opens Claude Code, Codex, Antigravity, or OpenCode in a split pane with context) — agents stage drafts straight into your composer for one-keypress human approval and never send behind your back.
- **Optional Rex Superpowers** — When running inside Rex, automatically enables live unread/mention session pills (**OSC 7501**), session auto-resume (**OSC 7577**), and global Command Palette triage/reply (`Alt+Cmd+L` / `Alt+Cmd+S`).

---

## 30-Second Quickstart

### 1. Install

**One-line installer (macOS & Linux, SHA-256 verified):**
```sh
curl -fsSL https://raw.githubusercontent.com/kvkenyon/slack-rex/main/install.sh | sh
```

**Homebrew (macOS & Linux):**
```sh
brew tap kvkenyon/slack-rex https://github.com/kvkenyon/slack-rex
brew install slack-rex
```

**Or with Go:**
```sh
go install github.com/kvkenyon/slack-rex/cmd/slack-rex@latest
```

**Want to test-drive first without logging in?**
```sh
slack-rex --demo
```
Launches a 100% offline mock workspace with GitHub PR & Sentry cards, an inline latency chart image, threads, Priority Triage (`T`), Zen Mode (`Z`), and a pre-staged Agent draft — never touches your real Slack or Keychain.

### 2. Authenticate (Zero Admin Approval)

**Option A — One-command import from Slack Desktop (macOS):**
```sh
slack-rex auth --desktop
```
Imports the Slack Desktop sessions it can find and verify, then saves them in macOS Keychain. Run `slack-rex auth --list` to check which workspaces were saved. Multiple cached sessions can belong to one workspace, and some workspaces may be missing from the scan. If any are missing, use Option B once per missing workspace.

**Option B — From your browser (any workspace / OS):**  
Open `https://app.slack.com` → DevTools → Network → right-click any `/api/` request → **Copy as cURL**, then run:
```sh
slack-rex auth --curl
```
*(Run again for additional workspaces.)*

### 3. Install Background Daemon & Launch (Any Terminal)

```sh
# Install OS-managed daemon (launchd on macOS / systemd --user on Linux)
# Pass --auto-update to automatically install new GitHub Releases & restart
slack-rex service install --auto-update

# Launch directly in Ghostty, Kitty, WezTerm, Alacritty, iTerm2, tmux, or Zellij!
slack-rex
```

*(Launching `slack-rex` also auto-starts the background daemon if you skip `service install`.)*

### 4. Optional: Rex Integration

If you use [Rex](https://www.superlogical.com/rex), install the Lua plugin for global shortcuts (`Alt+Cmd+L` Open Slack Session, `Alt+Cmd+S` Quick Inbox Reply) and OSC 7501/7577 integration:

```sh
slack-rex rex-install
```

Add the printed snippet to `~/.config/rex/init.lua` and run `rex config reload`:

```lua
local slack = require("slack")
slack.setup({ bin = "/usr/local/bin/slack-rex" })
rex.set("resume.trust.slack_rex", {
  command = { "/usr/local/bin/slack-rex", "tui" },
  flags = {
    ["--team"]    = { "keep", values = 1 },
    ["--channel"] = { "keep", values = 1 },
    ["--thread"]  = { "keep", values = 1 },
  },
})
```

### Live Updates & Cloud Sync

```sh
slack-rex update --check        # Check for a newer GitHub Release
slack-rex update                # Verify SHA-256, atomically swap binary, and restart daemon
slack-rex cloud setup --icloud  # Safe WAL-free VACUUM INTO snapshots (also --gdrive or --dir)
slack-rex service status        # Check launchd / systemd daemon status
```

Open TUI sessions automatically reconnect when the daemon restarts (press `U` inside the TUI to update on demand, or `,` / `S` to open Settings).

---

## Keyboard & Mouse Controls

| Input | Action |
|---|---|
| **Mouse** | Click sidebar/messages (`2×` click = thread), drag text to **copy on select**, wheel scrolls pane under pointer |
| `s` | In **All**, focus the sidebar and press `s` or right-click a header. Check the workspace, then choose `n` to create a section. On a custom section, use `r` to rename or `e` to set a Slack emoji name. Enter saves and Esc cancels. Editing requires a connection. Leave the emoji field blank to clear it. In the section menu, press `s` to sort or `f` to filter, then select an option. |
| `k` / `j` in the section menu | Preview moving a custom section up or down. Repeat to adjust its position, then press Enter to save the final order or Esc to cancel. |
| `d` in the section menu | Review the conversation count, including hidden members. Press `y` to delete the custom section or Esc to cancel. Conversations return to their default sections. |
| `u` | Toggle sidebar: **Unreads Only** ↔ **All Channels & DMs** |
| `Ctrl+K` | Quick Switcher across all workspaces, channels & DMs |
| `X` on a conversation | Move several conversations in its workspace. Use ↑/↓ and Space or click to toggle selections. Press Enter to review the count and workspace, then Enter or click a destination to move. Esc cancels. After a partial move, check the reported IDs and retry only those conversations. |
| `x` or right-click a conversation | Move within its workspace. Select a custom section, Starred or the default home with ↑/↓ and Enter, or click a destination. Esc cancels. A confirmed move clears the sidebar filter and reveals the conversation in All. |
| `j` / `k` / `h` / `l` | Navigate messages & panes (`g` top, `G` bottom, `h`/`l` between sidebar, timeline & thread). Near the top of a channel, going up with `k`, `g` or the wheel loads older messages. |
| `b` / `B` (`Alt+←`/`→`) | Navigate **Back** / **Forward** across channel & search history |
| `Ctrl+Y` | Copy the Slack permalink for the selected message or thread reply (requires a connection to Slack). |
| `y` / `Y` | **Yank (copy)** message text (`y`) or link/quote (`Y`) via OSC 52 + clipboard |
| `i` / `a` | Focus message composer (`Enter` send, `Alt+Enter` newline, `Esc` cancel, inline `@`/`#`/`:` autocomplete) |
| `Tab` / `↑` / `↓` | Navigate & insert inline `@user`, `#channel`, `:emoji:` autocomplete suggestions |
| `Ctrl+E` | Compose long message in `$EDITOR` |
| `t` / `Enter` | Open thread drawer for selected message (`Esc` closes) |
| `+` / `Alt+E` | Visual emoji picker (standard Unicode + custom workspace emojis!) |
| `=` | Show names below reactions on a message or reply. Use `PgUp`/`PgDn` for longer lists. Press `=` or `Esc` to close, or move to another message. |
| `v` / `o` | Fullscreen image zoom (`v`) · Open link, Huddle, or file (`o`) |
| `Ctrl+V` / `V` | Paste screenshot directly from clipboard (macOS & Linux Wayland/X11) |
| Drag & Drop / `Ctrl+U` | Drop any screenshot or file onto the pane to attach & upload |
| `m` / `M` | Mark channel read (`m`) · Mute / unmute channel synced to Slack (`M`) |
| `e` / `d` | Edit or delete selected message |
| `/` | Telescope **Search** (Hybrid FTS5 + Semantic vectors + Slack Remote; `in:#chan`, `from:@user`, `is:thread`, `has:file`) |
| `A` / `Ctrl+A` | **Agent Handoff** — open interactive Claude / Codex / Agy / OpenCode in a split pane with full thread context + live draft-back |
| `T` | **Priority Triage Queue** — Superhuman/Linear ranked review (`P0`–`P3`): `e`/`Space` done, `r` reply, `1`/`2`/`3` ack, `E` sweep bots |
| `Z` | **Zen / Focus Mode** — pause desktop notifications & Rex pills with a timer (`30m`/`1h`/`2h`/`tomorrow`/`indefinite`) + end-of-session Triage |
| `p` / `f` | Pop out active channel/thread to a **Tab** (`p`) or **Floating Pane** (`f`) in Rex, tmux, Zellij, Kitty, or WezTerm |
| `,` / `S` | Open interactive **Settings** screen (notifications, copy-on-select, auto-update, cloud sync, daemon) |
| `[` / `w` / `r` / `U` | Toggle sidebar (`[`) · Cycle workspace (`w`) · Refresh (`r`) · Live update (`U`) |
| `?` / `q` | Help modal (`?`) · Quit with confirmation dialog (`q`) |

### Optional Vim editing in the composer

Try `SLACK_REX_VIM=1 slack-rex --demo` or set `SLACK_REX_VIM=1` when launching
the TUI. This works in channel and thread drafts without an external editor.

Press `i` to write. The toolbar shows **INSERT**, **NORMAL** or **VISUAL**.
`Esc` dismisses autocomplete first, then moves from Insert to Normal.
In Normal, `Esc` cancels a pending command or leaves the composer.
Only Insert mode submits with `Enter`. `Alt+Enter` inserts a newline.

| Keys | Action |
| --- | --- |
| `h j k l`, `w b e`, `0 ^ $`, `gg G` | Move by character, word, line or buffer. Words are separated by whitespace. |
| `i a I A`, `o O` | Insert, append, or open a line below or above |
| `x dw diw dd D`, `cw ciw cc C` | Delete or change text |
| `v` then `h j k l` | Select text. `y` copies, `d` deletes, `c` changes, `Esc` returns to Normal. |
| `yy`, `p P`, `u`, `Ctrl+R` | Copy a line, paste after or before, undo, redo |

The draft's undo history and private yank register clear when you leave the
composer. `Ctrl+E` still opens `$EDITOR`.

### Optional transcript copy mode

Set `SLACK_REX_COPY_KEY` to choose a shortcut. It has **no default**. Use
`f1`–`f12`, `ctrl+` or `alt+` followed by a letter (except `ctrl+c`), with
an optional second letter separated by a space. Pick an unused shortcut:
it takes precedence over other bindings in the timeline and composer.
For example, try either of these:

```sh
SLACK_REX_COPY_KEY=f6 slack-rex --demo
SLACK_REX_COPY_KEY='ctrl+g y' SLACK_REX_VIM=1 slack-rex --demo
```

The shortcut puts a cursor on the selected message in the timeline or
thread. The pane holds a snapshot while you select text. Your draft stays
in place. Copy mode runs entirely inside the TUI.

- Move with `h j k l`, `w b e`, `0 ^ $`, `gg` or `G`. Use `/` and Enter to
  find literal text, then `n` or `N` for the next or previous match.
- Select characters, lines or a block with `v`, `V` or `Ctrl+V`. Press `o`
  to swap ends, `Esc` to clear the selection or `q` to leave copy mode.
  `y` or `Enter` copies the selection and returns to your draft.
- Use `yi(`, `yip`, `yt:` or `3yy` directly. In pipe-delimited tables with
  outer pipes, `yit` copies the cell and `yat` copies the row as TSV.
- Ordinary yanks go to the clipboard. With `SLACK_REX_VIM=1`, you can also
  paste with `p` in the composer's Normal mode. `"ayi(` saves to register
  `a` without changing the clipboard, `"Ayi(` appends, and `"ap` pastes.
  Transcript registers clear when you change conversations or threads.

To ask an external program about a selection, set `SLACK_REX_COPY_ACTION`
to an executable path and `SLACK_REX_COPY_ACTION_KEYS` to one or more
space-separated Visual mode bindings, for example `zA space+zA`. Both
settings are optional. The binding opens a floating question editor over
the conversation. Enter adds a line. With `SLACK_REX_VIM=1`, the editor
starts in Insert mode and has its own undo history and register. Press
`Esc` to switch to Normal mode, then `q` or `Esc` to return to the selection.
Without Vim editing, a single `Esc` cancels.

`Ctrl+P` previews the question and excerpt. Press `q` to go back or
`Ctrl+Y` or `Ctrl+S` to submit. The program receives `{"selection":"…","question":"…"}` on
standard input. It runs directly, without a shell. Exit zero to return
to Slack or exit nonzero and write an error to stderr to keep the question.

### Global Rex Shortcuts (from *any* Rex pane)

| Shortcut | Action |
|---|---|
| `Alt+Cmd+L` | **Open Slack Session** — jump to your dedicated `Slack` session in Rex (or create it if closed) |
| `Alt+Cmd+S` | **Triage & Quick Reply** — pick an unread DM/mention in `rex.ui.pick`, reply immediately in `rex.ui.input` |
| `Alt+Cmd+K` | **Floating Slack** — summon/toggle a floating Slack overlay pane |
| `Alt+Cmd+O` | **Quick Jump** — pick any channel/DM and pop it out as a focused pane |
| `Alt+Cmd+M` | **Send Message** — pick any channel/DM and send from the Command Palette |

---

## Manage sidebar sections

Use `slack-rex status` to find a workspace ID and `slack-rex channels --team T1` to find conversation IDs. Replace the example IDs below with IDs from the same workspace. The list shows section IDs in order, member counts and conversation IDs. Slack may omit sort and filter preferences.

```sh
slack-rex sections --team T1 list
slack-rex sections --team T1 create "On call" rocket
slack-rex sections --team T1 rename S1 "This week"
slack-rex sections --team T1 emoji S1 calendar
slack-rex sections --team T1 emoji S1 ""
slack-rex sections --team T1 sort S1 recent
slack-rex sections --team T1 filter S1 unread
slack-rex sections --team T1 reorder S2 S1 S3
slack-rex sections --team T1 move S1 C1 C2
slack-rex sections --team T1 move default C1
slack-rex sections --team T1 delete S1 --confirm-count 1
```

Pass an empty string to clear an emoji. For `reorder`, include every listed section ID once. The daemon moves custom sections before other sections. It rejects orders that require editing a built-in section or moving directly to the end. Move conversations to Starred with its ID or back to their built-in homes with `default`. Only custom sections can be renamed, given an emoji or deleted. Check the current member count before deleting, including zero for an empty section. Members return to their built-in homes.

For custom sections, choose a sort order (`alphabetical`, `recent` or `priority`) or a filter (`all`, `active`, `unread` or `mentions`). Each command changes only that preference for the selected section. If Slack uses a single filter for all sections, enable per-section filters in Slack first. Slack Rex leaves global preferences unchanged. Slack replaces the whole section preference map, so simultaneous edits from another client can be lost.

The daemon can show cached layouts offline. Edits require a connection and print the refreshed layout on success. After an interrupted edit, check Slack before retrying. Manual reordering within a section remains unavailable.

## AI Integration (MCP Server, Agent Skill & In-TUI Copilot)

### 1. Built-in MCP Server (`slack-rex mcp`)

Connect **Claude Code, Antigravity, Codex, Cursor, or Claude Desktop** directly to your local `slack-rex` daemon — zero Slack OAuth app needed, `<10ms` local hybrid/semantic search, and **safe draft-by-default** (`slack_send` is disabled unless you explicitly pass `--allow-send`):

```json
{
  "mcpServers": {
    "slack-rex": {
      "command": "slack-rex",
      "args": ["mcp"]
    }
  }
}
```

Exposed MCP tools: `slack_status`, `slack_inbox`, `slack_digest`, `slack_channels`, `slack_read`, `slack_search` (`hybrid`/`local`/`semantic`/`remote`), `slack_stage_draft`, `slack_list_drafts`, `slack_mark_read`, `slack_sections`, and resources `slack://inbox` and `slack://drafts`.

Use `slack_sections` to inspect section IDs and conversation IDs, optionally scoped to a `team_id`. Cached layouts remain available offline. To grant additional permissions, start MCP with one or both flags.

| Command | Additional tools |
| --- | --- |
| `slack-rex mcp --allow-section-edits` | `slack_section_edit` |
| `slack-rex mcp --allow-send` | `slack_send`, `slack_react` |
| `slack-rex mcp --allow-section-edits --allow-send` | All three |

Restart an older daemon after upgrading so it can serve the new restricted sockets. Agent Handoff (`SLACK_REX_AGENT=1`) disables both flags.

For example, pass `{"team_id":"T1","action":"move","section_id":"S1","channel_ids":["C1","C2"]}` to `slack_section_edit` to move two conversations in one online workspace. Use an empty `section_id` to return them to their default home. You can also create sections, rename them, replace emoji and reorder sections. Before deleting a custom section, confirm the number of affected conversations with the user and provide that exact `confirm_count`, including zero. Starred cannot be renamed or deleted. To clear an emoji, use `"action":"update"` with `"emoji":""`.

To change a custom section’s preferences, pass `{"team_id":"T1","action":"preferences","section_id":"S1","sort":"recent","filter":"unread"}` to `slack_section_edit`. Choose a sort order (`alphabetical`, `recent`, `priority`), a filter (`all`, `active`, `unread`, `mentions`) or both. Omitted settings stay unchanged. Enable per-section filters in Slack before changing a filter. Rex leaves global sidebar settings alone.

### 2. Agent Skill (`SKILL.md`)

Drop [skills/slack-rex/SKILL.md](skills/slack-rex/SKILL.md) into `~/.agents/skills/slack-rex/` (or run `slack-rex` CLI directly with `--json`):

```sh
slack-rex status                         # Daemon health, workspaces, unread & mention counts
slack-rex inbox --json                   # Ranked unread mentions, DMs, threads, drafts, and channels
slack-rex digest --json                  # Structured unread summary with recent message context
slack-rex search --mode hybrid "deploy"  # Hybrid FTS5 + Semantic vector search (or local/semantic/remote)
slack-rex draft set "#general" --source agent "Draft reply for human review"
slack-rex watch                          # Headless OSC 7501 watcher (zero UI, pure Rex badges)
```

### 3. Native Agent Handoff (`A` / `Ctrl+A` — Split Pane + Live Draft-Back)

Instead of a blind, slow chatbot wrapper inside Slack, press **`A`** (or **`Ctrl+A`**) on any message or thread to hand it off directly to a **real interactive coding agent** (`claude`, `codex`, `agy`, or `opencode`) in a side-by-side split pane (**Rex**, **tmux**, **Zellij**, **Kitty**, **WezTerm**, or inline subshell on bare terminals):

- **Grounded context brief:** Automatically hydrates the full thread, marks the selected message, extracts referenced URLs (GitHub PRs, Linear issues, Sentry links), includes a small sample of your own Slack voice, and gives the agent exact `slack-rex draft` / `slack-rex search` commands.
- **Full codebase & tool access:** Because it launches your real agent in your workspace directory (e.g. `~/dev`), it can inspect repos, check git/PRs/logs, search other Slack channels, and stream live while you steer it.
- **Untrusted by default:** Slack names, links and messages are handed over inside a randomly delimited block marked as untrusted data, and the agent's `slack-rex` CLI is limited to reading and drafting.
- **Live draft-back:** When the agent stages a reply with `slack-rex draft`, it **pops directly into your Slack composer** (`🤖 Agent draft`) for 1-click review and Enter — never sent without your approval.

Pick your preferred CLI (`auto` / `claude` / `codex` / `agy` / `opencode`) anytime in **Settings (`,`) → Agent Handoff CLI (A)** (or set `agent_command` / `agent_work_dir` in `config.json`).

---

## Architecture

```text
┌────────────────────────────────────────────────────────────────────┐
│  Rex / Ghostty / Kitty (DEC 2026 · Kitty Graphics · OSC 7501/7577) │
│                                                                    │
│  ┌──────────────────────────┐  ┌────────────────────────────────┐  │
│  │  slack-rex tui           │  │  ~/.config/rex/slack.lua       │  │
│  │  Bubble Tea v2 + UV      │  │  Global Command Palette triage │  │
│  │  Clipped Kitty Images    │  │  Floating / Tab pop-outs       │  │
│  └────────────┬─────────────┘  └───────────────┬────────────────┘  │
└───────────────┼────────────────────────────────┼───────────────────┘
                │ Unix Socket JSON-RPC + live push│
                ▼                                ▼
┌────────────────────────────────────────────────────────────────────┐
│  slack-rex daemon (persistent background process)                  │
│  • Multi-workspace WebSocket streams + REST client (xoxc + xoxd)   │
│  • Pure-Go SQLite WAL + FTS5 cache (modernc.org/sqlite, no CGo)    │
│  • Debounced conversations.mark, prefs sync, file/emoji cache      │
│  • Credentials read strictly from macOS Keychain                   │
└────────────────────────────────────────────────────────────────────┘
```

---

## Security & Privacy FAQ

- **Why doesn't this require Slack admin approval?** `slack-rex` uses your own browser/desktop session (`xoxc-` token + `d=xoxd-` cookie) directly against `slack.com`, exactly like your browser or Electron Slack — no third-party OAuth app, no proxy server, no telemetry.
- **Where do my credentials live?** Exclusively in **macOS Keychain** (written via `security -i` stdin, never argv) with zero silent plaintext fallback. Custom `SLACK_REX_HOME` profiles use isolated Keychain service names unless `SLACK_REX_NO_KEYCHAIN=1` is explicitly set.
- **How are AI agents kept from sending messages?** MCP uses `agent.sock` by default. The daemon checks the allowed methods on each socket independently. Only `--allow-send` adds sending and reactions. Section edits require `--allow-section-edits`. All four modes protect your drafts and label staged drafts as agent drafts. Agent Handoff starts agents with `SLACK_REX_AGENT=1`, which holds the `slack-rex` CLI to the same limits. That guards against mistakes and malicious messages, but it isn't a sandbox: an agent with unrestricted shell access runs as you and could unset it, so keep your agent's own command approvals on.
- **Does semantic search send messages to the cloud?** No — `auto` mode only uses local **Ollama**. Cloud embedding providers (`openai`, `gemini`) require explicit opt-in in Settings/config.
- **How are terminal escape attacks & updates handled?** All untrusted Slack content is sanitized via `internal/termtext.Sanitize` before rendering, OSC 8 links are restricted to control-free `http`/`https`/`mailto`, attachment auto-open uses a safe preview allowlist, and both `install.sh` and `slack-rex update` verify SHA-256 checksums and a pinned Ed25519 release signature.
- **Cloud snapshot sync:** Credentials stay in Keychain and are never synced, **but `cache-snapshot.db` stores cached Slack messages, DMs, and drafts in plaintext** in your chosen iCloud/Google Drive/custom folder.
- **No CGo required:** Compiles to a single static Go binary (`modernc.org/sqlite`).

## Contributing

Issues, PRs, and terminal compatibility reports are very welcome! Please target the **`develop`** branch for all pull requests — see [CONTRIBUTING.md](CONTRIBUTING.md) for the full guide.

```sh
gofmt -w . && go vet ./... && go test -race -count=1 ./...
```

## License

[MIT](LICENSE)
