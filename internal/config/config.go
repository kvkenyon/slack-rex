package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"time"
)

// Config holds non-secret user configuration persisted on disk.
type Config struct {
	DefaultTeamID        string   `json:"default_team_id,omitempty"`
	DesktopNotifications bool     `json:"desktop_notifications"`
	NotifyDMs            bool     `json:"notify_dms"`
	NotifyMentions       bool     `json:"notify_mentions"`
	NotifyThreads        bool     `json:"notify_threads"`
	MutedChannels        []string `json:"muted_channels,omitempty"`
	MarkReadDebounceS    int      `json:"mark_read_debounce_s"`
	AutoUpdate           bool     `json:"auto_update,omitempty"`
	CopyOnSelect         bool     `json:"copy_on_select"`
	UnreadsOnly          bool     `json:"unreads_only"`
	CloudSyncDir         string   `json:"cloud_sync_dir,omitempty"`
	CloudSyncIntervalM   int      `json:"cloud_sync_interval_m,omitempty"`
	EmbedProvider        string   `json:"embed_provider,omitempty"` // "auto" | "ollama" | "openai" | "gemini" | "off"
	EmbedModel           string   `json:"embed_model,omitempty"`
	AgentCommand         string   `json:"agent_command,omitempty"`   // "auto" | "claude" | "codex" | "agy" | "opencode" | custom binary
	AgentWorkDir         string   `json:"agent_work_dir,omitempty"`  // working dir for Agent Handoff splits (default ~/dev or $HOME)
	ZenUntil             int64    `json:"zen_until,omitempty"`       // 0 = off, -1 = indefinite, >0 = Unix seconds when Zen ends
	PresenceMode         string   `json:"presence_mode,omitempty"`   // "in_use" | "always" | "off": when Slack shows the user as active
	PresenceIdleM        int      `json:"presence_idle_m,omitempty"` // "in_use" only: minutes without input before going idle
}

// Presence modes for Config.PresenceMode. Empty means PresenceInUse.
const (
	PresenceInUse  = "in_use"
	PresenceAlways = "always"
	PresenceOff    = "off"
)

const defaultPresenceIdleM = 10

// IsZenActive reports whether Zen / Focus Mode is currently active at time now.
func (c Config) IsZenActive(now time.Time) bool {
	return c.ZenUntil < 0 || (c.ZenUntil > 0 && now.Unix() < c.ZenUntil)
}

// ShowsActive reports whether Slack should be told the user is active at time now, given when
// they last used slack-rex (zero if they haven't yet). Zen Mode always wins.
func (c Config) ShowsActive(lastUse, now time.Time) bool {
	if c.IsZenActive(now) {
		return false
	}
	switch c.PresenceMode {
	case PresenceOff:
		return false
	case PresenceAlways:
		return true
	}
	idle := now.Sub(lastUse) // negative if the clock was set back; better idle than active for hours
	return !lastUse.IsZero() && idle >= 0 && idle < time.Duration(c.PresenceIdleMinutes())*time.Minute
}

// PresenceIdleMinutes returns PresenceIdleM, or the default when it is unset.
func (c Config) PresenceIdleMinutes() int {
	if c.PresenceIdleM == 0 {
		return defaultPresenceIdleM
	}
	return c.PresenceIdleM
}

// DetectICloudDir returns the default iCloud Drive sync folder for slack-rex on macOS, if iCloud Drive is present.
func DetectICloudDir() (string, bool) {
	if runtime.GOOS != "darwin" {
		return "", false
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", false
	}
	root := filepath.Join(home, "Library", "Mobile Documents", "com~apple~CloudDocs")
	if info, err := os.Stat(root); err == nil && info.IsDir() {
		return filepath.Join(root, "slack-rex"), true
	}
	return "", false
}

// DetectGoogleDriveDir returns the default Google Drive sync folder for slack-rex on macOS, if Google Drive is mounted.
func DetectGoogleDriveDir() (string, bool) {
	if runtime.GOOS != "darwin" {
		return "", false
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", false
	}
	matches, _ := filepath.Glob(filepath.Join(home, "Library", "CloudStorage", "GoogleDrive-*", "My Drive"))
	for _, m := range matches {
		if info, err := os.Stat(m); err == nil && info.IsDir() {
			return filepath.Join(m, "slack-rex"), true
		}
	}
	return "", false
}

// DefaultConfig returns sensible defaults tuned for low-noise Rex notifications.
func DefaultConfig() Config {
	return Config{
		DesktopNotifications: true,
		NotifyDMs:            true,
		NotifyMentions:       true,
		NotifyThreads:        true,
		MarkReadDebounceS:    3,
		CopyOnSelect:         true,
		UnreadsOnly:          true,
		CloudSyncIntervalM:   15,
		EmbedProvider:        "auto",
		AgentCommand:         "auto",
		PresenceMode:         PresenceInUse,
		PresenceIdleM:        defaultPresenceIdleM,
	}
}

// Paths describes all runtime filesystem paths for slack-rex.
type Paths struct {
	DataDir         string
	DBPath          string
	SocketPath      string
	AgentSocketPath string
	PIDPath         string
	ConfigPath      string
	LogPath         string
	FilesDir        string
	FallbackKey     string
}

// ResolvePaths computes the runtime paths, honoring SLACK_REX_HOME when set.
func ResolvePaths() (Paths, error) {
	base := os.Getenv("SLACK_REX_HOME")
	if base == "" {
		cfgDir, err := os.UserConfigDir()
		if err != nil {
			home, herr := os.UserHomeDir()
			if herr != nil {
				return Paths{}, err
			}
			cfgDir = filepath.Join(home, ".config")
		}
		base = filepath.Join(cfgDir, "slack-rex")
	}
	return Paths{
		DataDir:         base,
		DBPath:          filepath.Join(base, "cache.db"),
		SocketPath:      filepath.Join(base, "daemon.sock"),
		AgentSocketPath: filepath.Join(base, "agent.sock"),
		PIDPath:         filepath.Join(base, "daemon.pid"),
		ConfigPath:      filepath.Join(base, "config.json"),
		LogPath:         filepath.Join(base, "daemon.log"),
		FilesDir:        filepath.Join(base, "files"),
		FallbackKey:     filepath.Join(base, "credentials.json"),
	}, nil
}

// EnsureDirs creates the data and attachment cache directories and enforces 0700 perms
// even when the directories already exist.
func (p Paths) EnsureDirs() error {
	if err := os.MkdirAll(p.DataDir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(p.DataDir, 0o700); err != nil {
		return fmt.Errorf("tighten data dir permissions: %w", err)
	}
	if err := os.MkdirAll(p.FilesDir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(p.FilesDir, 0o700); err != nil {
		return fmt.Errorf("tighten files dir permissions: %w", err)
	}
	return nil
}

// Validate checks configuration values for invalid enum options or unsafe control characters.
func Validate(cfg Config) error {
	switch strings.ToLower(strings.TrimSpace(cfg.EmbedProvider)) {
	case "", "auto", "ollama", "openai", "gemini", "off":
	default:
		return fmt.Errorf("invalid embed_provider %q (expected auto, ollama, openai, gemini, or off)", cfg.EmbedProvider)
	}
	switch cfg.PresenceMode {
	case "", PresenceInUse, PresenceAlways, PresenceOff:
	default:
		return fmt.Errorf("invalid presence_mode %q (expected in_use, always, or off)", cfg.PresenceMode)
	}
	if cfg.PresenceIdleM < 0 {
		return fmt.Errorf("presence_idle_m must be >= 0 (got %d)", cfg.PresenceIdleM)
	}
	if cfg.MarkReadDebounceS < 0 {
		return fmt.Errorf("mark_read_debounce_s must be >= 0 (got %d)", cfg.MarkReadDebounceS)
	}
	if cfg.CloudSyncIntervalM < 0 {
		return fmt.Errorf("cloud_sync_interval_m must be >= 0 (got %d)", cfg.CloudSyncIntervalM)
	}
	for name, val := range map[string]string{
		"agent_command":  cfg.AgentCommand,
		"agent_work_dir": cfg.AgentWorkDir,
		"cloud_sync_dir": cfg.CloudSyncDir,
		"embed_model":    cfg.EmbedModel,
	} {
		for _, r := range val {
			if r < 0x20 || r == 0x7f {
				return fmt.Errorf("invalid control character in %s", name)
			}
		}
	}
	return nil
}

func knownConfigFields() map[string]bool {
	t := reflect.TypeOf(Config{})
	known := make(map[string]bool, t.NumField())
	for i := 0; i < t.NumField(); i++ {
		tag := t.Field(i).Tag.Get("json")
		if tag == "" || tag == "-" {
			continue
		}
		name := strings.Split(tag, ",")[0]
		if name != "" {
			known[name] = true
		}
	}
	return known
}

// LoadWithWarnings reads config.json, returning any unknown or misspelled top-level field warnings.
func LoadWithWarnings(path string) (Config, []string, error) {
	cfg := DefaultConfig()
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, nil, nil
		}
		return cfg, nil, err
	}

	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(data, &rawMap); err != nil {
		return cfg, nil, err
	}
	known := knownConfigFields()
	var warnings []string
	for k := range rawMap {
		if !known[k] {
			warnings = append(warnings, fmt.Sprintf("unknown config.json field %q (ignored)", k))
		}
	}
	sort.Strings(warnings)

	// Decode strictly when all keys are known; otherwise unmarshal known fields while preserving warnings.
	if len(warnings) == 0 {
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&cfg); err != nil {
			return cfg, nil, err
		}
	} else {
		if err := json.Unmarshal(data, &cfg); err != nil {
			return cfg, warnings, err
		}
	}

	// Preserve 0 as immediate mark-read; only treat negative values as unset/default.
	if cfg.MarkReadDebounceS < 0 {
		cfg.MarkReadDebounceS = DefaultConfig().MarkReadDebounceS
	}
	if err := Validate(cfg); err != nil {
		return cfg, warnings, err
	}
	return cfg, warnings, nil
}

// Load reads config.json, returning defaults if the file does not exist yet.
// Unknown or misspelled fields are logged as warnings.
func Load(path string) (Config, error) {
	cfg, warnings, err := LoadWithWarnings(path)
	for _, w := range warnings {
		log.Printf("config: warning: %s (%s)", w, path)
	}
	return cfg, err
}

// Save atomically persists config.json with 0600 permissions using an exclusive temp file.
func Save(path string, cfg Config) error {
	if err := Validate(cfg); err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
