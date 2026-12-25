# `slack-rex` Review Guidelines

This document is the single source of truth for human and automated PR reviews on `slack-rex`.
Automated reviews should be **advisory (`COMMENT` only)** — flag real bugs, security regressions, or broken invariants clearly without nitpicking style.

## 1. Branching, Scope & Hygiene
- **Target `develop`:** Feature and bug-fix PRs must target `develop`. Only maintainer release promotions target `main`.
- **Clean build & tests:** `gofmt -l .` empty, `go vet ./...` clean, `go test -race -count=1 ./...` passing, and `CGO_ENABLED=0` cross-compiles on `darwin` and `linux`.
- **Offline tests only:** Unit tests must not require live Slack credentials, real Keychain items, or external network access. Use in-memory `http.RoundTripper` and `net.Pipe()`.
- **No real secrets or private data:** Never commit real `xoxc-`/`xoxd-` tokens, workspace IDs, private channel names, or real Slack messages in fixtures or screenshots.
- **Visual captures for major UI changes:** Significant TUI features or interaction changes should include a short video, GIF, or WebP capture demonstrating the new UI flow (recorded with `slack-rex --demo` or synthetic/redacted data).

## 2. Security Invariants
- **Keychain & auth (`internal/auth`):**
  - Keep macOS Keychain enabled when `SLACK_REX_HOME` is set, scoped per `SLACK_REX_HOME` hash (`KeychainServiceForHome`), so isolated profiles/tests never touch production Keychain items.
  - Never pass secrets on process `argv`; use `/usr/bin/security -i` over stdin.
  - Never silently fall back to plaintext `credentials.json` on Keychain write errors; require explicit `SLACK_REX_NO_KEYCHAIN=1`.
- **Daemon RPC & filesystem boundary (`internal/rpc`, `internal/daemon`, `internal/config`):**
  - Keep `agent.sock` strictly read-only + local draft staging (`agentAllowedMethods`). Never expose `send`, `edit`, `delete`, `react`, `upload`, `download`, `config_set`, `cloud_sync`, or `shutdown` on `agent.sock`.
  - Keep `DataDir` and `FilesDir` tightened to `0700`, Unix sockets bound with `umask 0077` + checked `0600` + peer UID checks (`SO_PEERCRED` / `LOCAL_PEERCRED`), and atomic writes via `os.CreateTemp`.
  - Confine `cloud_sync` RPC paths to configured `cloud_sync_dir`.
  - Cap `DownloadFile` size (`maxDownloadFileSize`), reject `..` path traversal, and key cached downloads by URL hash.
- **Terminal & media safety (`internal/termtext`, `internal/rex`, `internal/tui`, `internal/notify`, `internal/mcp`, `cmd/slack-rex`):**
  - Sanitize all untrusted Slack strings through `internal/termtext.Sanitize` (or `rex.SanitizeTerminalText`) *before* styling or lookup, while preserving trusted Kitty Unicode Placeholder glyphs (`LookupEmoji(termtext.Sanitize(name))`).
  - Keep `rex.Hyperlink` restricted to control-free `http`, `https`, and `mailto` URLs.
  - Only auto-open attachments matching `safePreviewExts`, and pass `--` / reject targets starting with `-` in `rex.Open`.
  - Keep clipboard image capture in user-private temp dirs with `os.CreateTemp` (`O_EXCL`).
  - Shell-quote interpolated IDs and keep all Slack-controlled text (names and links included) inside the randomly delimited `<untrusted_slack_transcript id=…>` block in Agent Handoff briefs, never in the initial prompt.
- **Privacy & updater (`internal/embed`, `internal/updater`):**
  - `auto` semantic search must remain local Ollama only; external cloud providers (`openai`, `gemini`) require explicit opt-in, and API keys must go in headers (`x-goog-api-key`), never URL query strings.
  - Preserve SHA-256 + Ed25519 signature verification (`checksums.txt.sig`) in `internal/updater`.

## 3. Correctness & Concurrency Invariants
- **SQLite single-connection rule (`internal/store`):** SQLite runs with a single pooled connection (`SetMaxOpenConns(1)`). Never issue a second `s.db.Query` / `QueryRow` while a `*sql.Rows` cursor is still open — always close rows or pre-load before querying.
- **TUI goroutine safety (`internal/tui`):** Capture `Model` state (e.g., `m.activeTeam`, `m.activeChan`) on the Bubble Tea UI goroutine *before* returning a `tea.Cmd` closure.
- **Daemon locking (`internal/daemon`):** Read and mutate `d.cfg`, `d.workspaces`, and `d.markQueue` under `d.mu`.
- **Rendering invariants:** Preserve `TestScrollAndComposerIntegrity` and `TestRenderIntegrityAcrossSizes` (no broken ANSI escapes, exact frame height, intact borders, visible composer).
