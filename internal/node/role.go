package node

import (
	"fmt"
	"net"
	"strings"
)

// Role is the one setting that makes the process a node (A2 section 1): `server.role`, `main` by default.
type Role string

const (
	RoleMain Role = "main"
	RoleNode Role = "node"
)

// ParseRole reads the value of server.role: "" and "main" are today's Cirak, "node" is the node form, anything else is a refusal that names the key.
func ParseRole(v string) (Role, error) {
	switch v {
	case "", "main":
		return RoleMain, nil
	case "node":
		return RoleNode, nil
	}
	return "", fmt.Errorf("server.role must be \"main\" or \"node\", not %q", clip(v, 40))
}

// allowedInNode is the closed list of the keys a node may set: its own, and the Docker provider's own (A2 section 1: "the provider is the Docker provider, and its own checks are
// unchanged"). Every other key of the schema belongs to the main form and is refused in the node role.
var allowedInNode = map[string]bool{
	"server.role":           true,
	"node.listen":           true,
	"node.state_dir":        true,
	"workspace.provider":    true,
	"workspace.docker.host": true,
	"workspace.state_dir":   true,
	"doctor.acknowledge":    true,
}

// AllowedInNode says whether a key of the schema may be set in the node role.
func AllowedInNode(path string) bool { return allowedInNode[path] }

// RefusedKeys returns, in the order of paths, the keys that are set (set says so) and are not allowed in the node role.
func RefusedKeys(paths []string, set func(path string) bool) []string {
	var out []string
	for _, p := range paths {
		if !AllowedInNode(p) && set(p) {
			out = append(out, p)
		}
	}
	return out
}

// DefaultListen is the page's address when node.listen is not set.
const DefaultListen = "127.0.0.1:8080"

// CheckListen validates node.listen: an IP address and a port. Outside a container the address must be loopback; in a container the process listens on the container's own address
// for a published port to reach it, so the rule moves to the run line (A2 section 1).
func CheckListen(addr string, inContainer bool) error {
	if addr == "" {
		addr = DefaultListen
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("node.listen must be an IP address and a port: %v", err)
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return fmt.Errorf("node.listen must name an IP address, not %q", clip(host, 40))
	}
	if port == "" || strings.Trim(port, "0123456789") != "" || len(port) > 5 {
		return fmt.Errorf("node.listen must have a port number")
	}
	if !ip.IsLoopback() && !inContainer {
		return fmt.Errorf("node.listen %q is not a loopback address: the node's page opens on this computer only (outside a container a wider address is refused)", addr)
	}
	return nil
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}
