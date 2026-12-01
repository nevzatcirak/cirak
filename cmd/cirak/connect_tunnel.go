package main

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"time"
)

// ADR-029 S4 (section 2.C): the tunnel helper. The cloudflared process is behind an interface so that no test runs
// a program or opens a socket; the production starter is in connect_exec.go. Its output is untrusted data.

// tunnelProc is one running tunnel process.
type tunnelProc interface {
	Output() io.Reader // combined standard output and standard error
	Wait() error       // blocks until the process ends
	Stop()             // asks it to end and, if it does not, kills it; safe to call again
}

// tunnelStarter starts the tunnel binary with exactly this argument list and environment. It never goes through a
// shell.
type tunnelStarter func(ctx context.Context, bin string, args, env []string) (tunnelProc, error)

// tunnelArgs is the whole argument list of the quick tunnel: an HTTPS hop to the Bridge, verified against the
// origin certificate that connect generated. There is no option that turns verification off and none that
// rewrites the Host header (the Bridge must see the public host, ADR-029 section 2.C).
func tunnelArgs(host, port, originCert string) []string {
	return []string{"tunnel", "--no-autoupdate", "--url", "https://" + net.JoinHostPort(host, port), "--origin-ca-pool", originCert}
}

// tunnelEnv is the environment of the tunnel process: the caller's environment without any Cirak, OpenCode or
// legacy Bridge name, so no token or password can reach a third-party program.
func tunnelEnv(environ []string) []string {
	var out []string
	for _, e := range environ {
		name := e
		if i := strings.IndexByte(e, '='); i >= 0 {
			name = e[:i]
		}
		upper := strings.ToUpper(name)
		if strings.HasPrefix(upper, envPrefix) || strings.HasPrefix(upper, "OPENCODE_") || strings.HasPrefix(upper, legacyPrefix) || strings.HasPrefix(upper, "HARNESS_BRIDGE") {
			continue
		}
		out = append(out, e)
	}
	return out
}

// maxTunnelLine bounds one line of the untrusted output: the rest of a longer line is dropped.
const maxTunnelLine = 8192

// maxTunnelPreamble bounds the output read before the first hostname.
const maxTunnelPreamble = 1 << 20

type tunnelWatcher struct {
	lines chan string
	eof   chan struct{}
}

// watchTunnel reads r line by line in the background. Lines are capped at maxTunnelLine bytes. The consumer must
// keep reading (or the reader blocks, which is the natural back pressure).
func watchTunnel(r io.Reader) *tunnelWatcher {
	w := &tunnelWatcher{lines: make(chan string, 16), eof: make(chan struct{})}
	go func() {
		defer close(w.eof)
		br := bufio.NewReaderSize(r, 4096)
		for {
			var line []byte
			for {
				chunk, prefix, err := br.ReadLine()
				if len(line) < maxTunnelLine {
					room := maxTunnelLine - len(line)
					if len(chunk) > room {
						chunk = chunk[:room]
					}
					line = append(line, chunk...)
				}
				if err != nil {
					if len(line) > 0 {
						w.lines <- string(line)
					}
					return
				}
				if !prefix {
					break
				}
			}
			w.lines <- string(line)
		}
	}()
	return w
}

var (
	errNoTunnelAddress = errors.New("no tunnel address appeared in the output of cloudflared")
	errAmbiguousHost   = errors.New("the output of cloudflared named more than one tunnel address in one line; none was used")
)

// waitForHost returns the first valid quick-tunnel hostname of the output. Lines without one (including every
// look-alike) are ignored; the wait ends with an error when the output ends, the timeout passes or ctx ends.
func waitForHost(ctx context.Context, w *tunnelWatcher, timeout time.Duration) (string, error) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	seen := 0
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-timer.C:
			return "", errors.New(errNoTunnelAddress.Error() + " within " + timeout.String())
		case line := <-w.lines:
			seen += len(line)
			hosts := tunnelHostsIn(line)
			switch {
			case len(hosts) > 1:
				return "", errAmbiguousHost
			case len(hosts) == 1:
				return hosts[0], nil
			case seen > maxTunnelPreamble:
				return "", errNoTunnelAddress
			}
		case <-w.eof:
			// the stream ended: drain what was queued first
			select {
			case line := <-w.lines:
				hosts := tunnelHostsIn(line)
				if len(hosts) > 1 {
					return "", errAmbiguousHost
				}
				if len(hosts) == 1 {
					return hosts[0], nil
				}
				continue
			default:
			}
			return "", errors.New(errNoTunnelAddress.Error() + " (the process ended)")
		}
	}
}
