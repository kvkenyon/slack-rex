package rpc

import (
	"strings"

	"github.com/kvkenyon/slack-rex/internal/store"
)

// SidebarAliases resolves duplicate desktop logins to the login owning the
// visible sections. Both the picker and daemon must agree before a move.
func SidebarAliases(workspaces []WorkspaceStatus, channels []store.Channel, layouts map[string]SectionLayout) map[string]string {
	var aliases map[string]string
	for _, org := range workspaces {
		if !strings.HasPrefix(org.TeamID, "E") || org.UserID == "" || org.TeamName == "" {
			continue
		}
		var team string
		for _, ws := range workspaces {
			if ws.UserID != org.UserID || ws.TeamName != org.TeamName || ws.TeamID == org.TeamID {
				continue
			}
			if strings.HasPrefix(ws.TeamID, "E") {
				team = ""
				break
			}
			if !strings.HasPrefix(ws.TeamID, "T") {
				continue
			}
			if team != "" {
				team = ""
				break
			}
			team = ws.TeamID
		}
		if team == "" {
			continue
		}
		orgIDs := make(map[string]bool)
		teamIDs := make(map[string]bool)
		for _, c := range channels {
			switch c.TeamID {
			case org.TeamID:
				orgIDs[c.ID] = true
			case team:
				teamIDs[c.ID] = true
			}
		}
		if len(orgIDs) == 0 || !containsAll(teamIDs, orgIDs) {
			continue
		}
		primary, alias := team, org.TeamID
		// The enterprise login can own the personal layout while the team
		// supplies additional conversations. Never hide distinct custom homes.
		orgHomes := customHomes(layouts[org.TeamID])
		teamHomes := customHomes(layouts[team])
		if !containsAll(teamHomes, orgHomes) {
			if !containsAll(orgHomes, teamHomes) {
				continue
			}
			primary, alias = alias, primary
		}
		if aliases == nil {
			aliases = make(map[string]string)
		}
		aliases[alias] = primary
	}
	return aliases
}

func customHomes(layout SectionLayout) map[string]bool {
	homes := make(map[string]bool)
	for _, s := range layout.Sections {
		if s.Type == "standard" {
			homes[s.ID] = true
		}
	}
	return homes
}

func containsAll(set, subset map[string]bool) bool {
	for id := range subset {
		if !set[id] {
			return false
		}
	}
	return true
}
