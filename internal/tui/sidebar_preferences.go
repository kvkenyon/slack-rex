package tui

import (
	"encoding/json"
	"os"
	"path/filepath"
)

func loadCollapsedSections(path string) map[string]bool {
	sections := make(map[string]bool)
	if path != "" {
		if data, err := os.ReadFile(path); err == nil {
			if json.Unmarshal(data, &sections) != nil || sections == nil {
				return make(map[string]bool)
			}
		}
	}
	return sections
}

func (m *Model) saveCollapsedSections() {
	if path := m.opts.CollapsePath; path != "" {
		if err := writeCollapsedSections(path, m.collapsedSections); err != nil {
			m.collapseErr = err
		}
	}
}

func writeCollapsedSections(path string, sections map[string]bool) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".sidebar-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = json.NewEncoder(f).Encode(sections); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
