package machineaddr

import (
	"bufio"
	"errors"
	"net"
	"net/netip"
)

// Errors of ReadProxy.
var (
	ErrUntrustedHeader = errors.New("proxy header from an untrusted peer")
	ErrMissingHeader   = errors.New("no proxy header from a trusted peer")
	ErrMalformed       = errors.New("malformed proxy header")
	ErrTooLong         = errors.New("proxy header too long")
	ErrNoAddress       = errors.New("proxy header carries no client address")
)

// Trust is the set of trusted peers.
type Trust struct{}

// NewTrust makes it.
func NewTrust(addrs []string, unix bool) (*Trust, error) { return &Trust{}, nil }

// ReadProxy reads the header.
func ReadProxy(br *bufio.Reader, peer net.Addr, t *Trust) (netip.AddrPort, error) {
	return netip.AddrPort{}, nil
}

// ReasonOf is the closed reason of an error of ReadProxy.
func ReasonOf(err error) string { return "" }

// Trusted says whether peer may send a header.
func (t *Trust) Trusted(peer net.Addr) bool { return false }
