package wsrun

import (
	"fmt"
	"io"
	"net"
	"path/filepath"
	"strconv"
	"sync"
	"time"
)

// Options is the wrapper's world: in the container it is the process's own (cmd/cirak-ws-run); tests and the fake daemon give their own.
type Options struct {
	Env    []string // the child's environment, exactly
	Dir    string   // the child's working directory
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	// Grace is the pause between SIGINT and SIGTERM when the wrapper stops the child itself (deadline, lost Bridge). Zero means 10 s.
	Grace time.Duration
	// GroupWait bounds how long the wrapper waits for the child's process group to empty after the child exited. Zero means 5 s.
	GroupWait time.Duration
	// Subreaper makes the wrapper the reaper of the child's orphaned descendants (PR_SET_CHILD_SUBREAPER), so a descendant that outlives its parent is reaped by the
	// wrapper, not left a zombie that keeps the group busy. Only the real wrapper process sets it: it changes the whole process.
	Subreaper bool
	// Bwrap, Socat and ProbeCmd are the sandbox probe's tools (ADR-038 U6): bubblewrap, socat and the command run inside the probe sandbox.
	Bwrap, Socat string
	ProbeCmd     []string
	// Dial is how `relay` reaches its port (ADR-038 A3 UP1); nil means the real dial. The relay asks it for exactly "tcp" and 127.0.0.1:<port> of the closed list, nothing else:
	// it is the seam for tests, which answer that one address with a listener of their own.
	Dial func(network, addr string) (net.Conn, error)
	// RelayIdle ends a relay in which nothing crossed either way for this long. Zero means DefaultRelayIdle.
	RelayIdle time.Duration
}

// MaxDeadline bounds the run cap the wrapper accepts (seconds).
const MaxDeadline = 7 * 24 * 3600

// Run is the wrapper. argv is `run --deadline-seconds N -- /abs/claude args...` or `probe-sandbox`. It returns the process's exit code: 0 when it reaped the child and
// wrote its marker (the child's own code, 128+n for a signal, is in the marker), 125 for a command line it refuses (nothing started) or a child whose status it could not
// read, 127 for a child that did not start.
// VersionLine is what `cirak-ws-run version` prints: the provider runs it in a started workspace to prove the wrapper runs from the volume in that image (ADR-038 A1 VP1).
const VersionLine = "cirak-ws-run 1"

func Run(argv []string, o Options) int {
	if len(argv) == 1 && argv[0] == "version" { // VP1: the start-time check that the wrapper itself runs from the volume in this image
		if o.Stdout != nil {
			_, _ = io.WriteString(o.Stdout, VersionLine+"\n")
		}
		return 0
	}
	if len(argv) == 1 && argv[0] == "probe-sandbox" {
		return probe(o)
	}
	if len(argv) > 0 && argv[0] == "relay" { // ADR-038 A3 UP1: relay <port>, the port from the closed list, nothing else
		return relay(argv, o)
	}
	if len(argv) < 5 || argv[0] != "run" || argv[1] != "--deadline-seconds" || argv[3] != "--" || !filepath.IsAbs(argv[4]) {
		return refuse(o)
	}
	n, err := strconv.Atoi(argv[2])
	if err != nil || n < 1 || n > MaxDeadline {
		return refuse(o)
	}
	if o.Grace <= 0 {
		o.Grace = 10 * time.Second
	}
	if o.GroupWait <= 0 {
		o.GroupWait = 5 * time.Second
	}
	return run(time.Duration(n)*time.Second, argv[4], argv[5:], o)
}

func refuse(o Options) int {
	if o.Stderr != nil {
		_, _ = io.WriteString(o.Stderr, "cirak-ws-run: refused command line\n")
	}
	return 125
}

// sepFilter passes the child's stderr on without any record separator, and nothing at all once the marker was written (so the marker stays the last line).
type sepFilter struct {
	mu     sync.Mutex
	w      io.Writer
	sealed bool
}

func (f *sepFilter) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sealed {
		return len(p), nil
	}
	b := make([]byte, 0, len(p))
	for _, c := range p {
		if c != Sep {
			b = append(b, c)
		}
	}
	if _, err := f.w.Write(b); err != nil {
		return 0, err
	}
	return len(p), nil
}

// seal writes the marker as the last thing on the stream.
func (f *sepFilter) seal(r Result) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.sealed {
		f.sealed = true
		_, _ = io.WriteString(f.w, Marker(r))
	}
}

// formatExit is what the wrapper reports on its own failure to start the child.
func formatExit(err error) string {
	return fmt.Sprintf("cirak-ws-run: the child did not start: %v\n", err)
}
