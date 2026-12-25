package config

import "path/filepath"

// AgentPermissions selects a restricted socket. Requests cannot change the
// permissions the daemon bound to their listener.
type AgentPermissions struct {
	AllowSend         bool
	AllowSectionEdits bool
}

func (paths Paths) AgentSocket(p AgentPermissions) string {
	base := paths.AgentSocketPath
	if base == "" && paths.SocketPath != "" {
		base = filepath.Join(filepath.Dir(paths.SocketPath), "agent.sock")
	}
	if base == "" {
		return ""
	}
	switch {
	case p.AllowSend && p.AllowSectionEdits:
		return filepath.Join(filepath.Dir(base), "both.sock")
	case p.AllowSend:
		return filepath.Join(filepath.Dir(base), "send.sock")
	case p.AllowSectionEdits:
		return filepath.Join(filepath.Dir(base), "sects.sock")
	default:
		return base
	}
}
