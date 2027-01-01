package steps

import (
	"path/filepath"
	"strings"
)

// Key is the name of an agent on the Board: its workspace's ID and its name. The runner knows a run by the host directory bound at the container's Claude directory (`<state>/<workspace id>/claude`)
// and the run's directory in the container (`/work` for the one agent of a workspace made before agents, called main, else `/work/<agent>[/<subdirectory>]`); the console knows an agent by its workspace's
// ID and its name. "" when the run's paths are not of those shapes: such a run is not on the map.
func Key(claudeHost, dir string) string {
	if claudeHost == "" || filepath.Base(claudeHost) != "claude" {
		return ""
	}
	ws := filepath.Base(filepath.Dir(claudeHost))
	if ws == "" || ws == "." || ws == "/" {
		return ""
	}
	agent := "main"
	switch {
	case dir == "/work":
	case strings.HasPrefix(dir, "/work/"):
		agent, _, _ = strings.Cut(strings.TrimPrefix(dir, "/work/"), "/")
	default:
		return ""
	}
	return AgentKey(ws, agent)
}

// AgentKey is the key of the agent called agent in workspace ws.
func AgentKey(ws, agent string) string {
	if ws == "" || agent == "" {
		return ""
	}
	return ws + "/" + agent
}
