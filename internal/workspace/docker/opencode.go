package docker

import (
	"context"
	"errors"
	"io"
	"net"
	"os"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ADR-038 slice W3 (sections 4.3, 7.4 and 12): OpenCode per workspace. STUBS: no behaviour yet.

// OpenCodePort is the port `opencode serve` listens on inside the workspace network: never published, never bound on the host.
const OpenCodePort = 4096

// ProxyPort is the port of the egress proxy inside the workspace network.
const ProxyPort = 3128

// Forwarder is the only path from the Bridge into a workspace's OpenCode (7.4): a Unix socket in the workspace's private directory.
type Forwarder interface {
	Path() string
	Close() error
}

// OpenCodeConfig turns W3 on for the templates that name the `opencode` harness. nil leaves the provider as W2 built it.
type OpenCodeConfig struct {
	Rand       io.Reader
	ProxyImage string
	WriteNew   func(path string, data []byte, perm os.FileMode) error
	Upstream   func(ctx context.Context, id workspace.ID) (net.Conn, error)
	Listen     func(dir string, dial func(context.Context) (net.Conn, error)) (Forwarder, error)
}

func ProxyName(id workspace.ID) string { return "" }

// ProxyConfig is the proxy's allow list: one exact host name per line.
func ProxyConfig(domains []string) []byte      { return nil }
func EgressNetworkName(id workspace.ID) string { return "" }

// NewPassword is a fresh password: 32 random bytes as 64 hex characters.
func NewPassword(r io.Reader) (string, error) { return "", nil }

// CheckNoPorts refuses a create body that carries any port binding, exposed port or publish flag.
func CheckNoPorts(raw []byte) error { return nil }

// ListenForwarder listens on `<dir>/opencode.sock`.
func ListenForwarder(dir string, bridgeUID uint32, peer func(net.Conn) (uint32, error), dial func(context.Context) (net.Conn, error)) (Forwarder, error) {
	return nil, errors.New("stub")
}
