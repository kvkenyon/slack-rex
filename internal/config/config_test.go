package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadPreservesZeroMarkReadDebounce(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"mark_read_debounce_s": 0}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, warnings, err := LoadWithWarnings(cfgPath)
	if err != nil {
		t.Fatalf("LoadWithWarnings: %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", warnings)
	}
	if cfg.MarkReadDebounceS != 0 {
		t.Fatalf("MarkReadDebounceS = %d, want 0", cfg.MarkReadDebounceS)
	}

	// Omitted field retains DefaultConfig() value (3).
	if err := os.WriteFile(cfgPath, []byte(`{"unreads_only": false}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg2, _, err := LoadWithWarnings(cfgPath)
	if err != nil {
		t.Fatalf("LoadWithWarnings omitted: %v", err)
	}
	if cfg2.MarkReadDebounceS != 3 {
		t.Fatalf("omitted MarkReadDebounceS = %d, want 3", cfg2.MarkReadDebounceS)
	}
}

func TestLoadWarnsOnUnknownFieldsAndValidates(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"cloud_sync_directory": "/tmp/x", "auto_update": true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, warnings, err := LoadWithWarnings(cfgPath)
	if err != nil {
		t.Fatalf("LoadWithWarnings: %v", err)
	}
	if len(warnings) != 1 {
		t.Fatalf("expected 1 unknown-field warning, got %v", warnings)
	}
	if !cfg.AutoUpdate {
		t.Fatalf("expected known field auto_update=true to load")
	}

	bad := DefaultConfig()
	bad.EmbedProvider = "bogus"
	if err := Validate(bad); err == nil {
		t.Fatalf("expected Validate to reject invalid embed_provider")
	}
	bad2 := DefaultConfig()
	bad2.AgentCommand = "claude\nrm -rf /"
	if err := Validate(bad2); err == nil {
		t.Fatalf("expected Validate to reject control chars in agent_command")
	}
}

func TestEnsureDirsTightensExistingPermissions(t *testing.T) {
	base := filepath.Join(t.TempDir(), "slack-rex")
	files := filepath.Join(base, "files")
	if err := os.MkdirAll(files, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(base, 0o755)
	_ = os.Chmod(files, 0o755)

	p := Paths{DataDir: base, FilesDir: files}
	if err := p.EnsureDirs(); err != nil {
		t.Fatalf("EnsureDirs: %v", err)
	}
	for _, d := range []string{base, files} {
		info, err := os.Stat(d)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o700 {
			t.Fatalf("dir %s perm = %#o, want 0700", d, perm)
		}
	}
}

func TestPresenceSettingsLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	load := func(body string) (Config, error) {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return Load(path)
	}
	cfg, err := load(`{"notify_dms":true}`)
	if err != nil || cfg.PresenceMode != PresenceInUse || cfg.PresenceIdleMinutes() != 10 {
		t.Fatalf("config without presence settings: mode %q, idle %d, err %v", cfg.PresenceMode, cfg.PresenceIdleMinutes(), err)
	}
	for _, bad := range []string{`{"presence_mode":"allways"}`, `{"presence_idle_m":-1}`} {
		if _, err := load(bad); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}
