package wsrun

import (
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace/portrule"
)

// ADR-038 A3 UP1: `cirak-ws-run relay <port>` is the in-container half of the exec-attach relay. The Bridge starts it as an exec of its own (UP2); its stdin and stdout are the
// stream, and it copies them both ways to one port of the container's own loopback until either side ends. It has one input, the port; it takes no host, no flag and no name; it
// reads no file and never reads or prints the environment; and what it prints is the relayed bytes, or one fixed line when it refuses or cannot reach the port.
//
// ADR-038 A5 PT5 (task #1812): the port is one of the Bridge's own two (RelayPorts) or an application port of the one rule (internal/workspace/portrule, the rule the record of
// opened ports holds too). The wrapper has no view of the record: which application port is reached is the Bridge's choice, which starts a relay only for a port it recorded.

// RelayPorts is the closed list of the Bridge's own relays, as the exact decimal text: OpenCode's and code-server's (ADR-038 A3 section 2). They are refused as application ports by
// the rule (so the record can never name them) and kept here, because the Bridge reaches OpenCode and the editor through this same relay.
var RelayPorts = [...]string{"4096", "8080"}

const (
	// RelayHost is the first address the relay dials: the container's own loopback (OpenCode listens on 0.0.0.0 and code-server on 127.0.0.1, both answer on it).
	RelayHost = "127.0.0.1"
	// RelayHost6 is the one other address, dialled only when RelayHost cannot be reached: a development server that listens on `localhost` may bind only the IPv6 loopback
	// (ADR-038 A5 3.2; UNVERIFIED, probe P2).
	RelayHost6 = "::1"
	// RelayChunk bounds one read, so one frame of the multiplexed stream: far under the 1 MiB the Bridge's engine accepts.
	RelayChunk = 32 << 10
	// DefaultRelayIdle ends a relay that carried nothing either way for this long.
	DefaultRelayIdle = 5 * time.Minute
	relayDialBound   = 10 * time.Second
)

func relayPort(p string) bool {
	for _, ok := range RelayPorts {
		if p == ok {
			return true
		}
	}
	_, ok := portrule.AppText(p)
	return ok
}

// relay is the subcommand: argv is exactly `relay <port>`. It returns 125 for any other command line (nothing dialled), 1 when the port cannot be reached, and 0 when the relay
// ended because either side did, or because nothing crossed for the idle time.
func relay(argv []string, o Options) int {
	if len(argv) != 2 || !relayPort(argv[1]) || o.Stdin == nil || o.Stdout == nil {
		return refuse(o)
	}
	dial := o.Dial
	if dial == nil {
		dial = func(network, addr string) (net.Conn, error) { return net.DialTimeout(network, addr, relayDialBound) }
	}
	conn, err := dial("tcp", net.JoinHostPort(RelayHost, argv[1]))
	if err != nil {
		conn, err = dial("tcp", net.JoinHostPort(RelayHost6, argv[1]))
	}
	if err != nil {
		if o.Stderr != nil {
			_, _ = io.WriteString(o.Stderr, "cirak-ws-run: relay: cannot reach the port\n")
		}
		return 1
	}
	idle := o.RelayIdle
	if idle <= 0 {
		idle = DefaultRelayIdle
	}
	var last atomic.Int64 // the time of the last byte either way (unix nano)
	last.Store(time.Now().UnixNano())
	done := make(chan struct{})
	var once sync.Once
	end := func() { once.Do(func() { close(done); _ = conn.Close() }) }
	defer end()
	pump := func(dst io.Writer, src io.Reader) {
		defer end()
		buf := make([]byte, RelayChunk)
		for {
			n, err := src.Read(buf)
			if n > 0 {
				last.Store(time.Now().UnixNano())
				if _, werr := dst.Write(buf[:n]); werr != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}
	go pump(conn, o.Stdin)
	go pump(o.Stdout, conn)
	tick := idle / 4
	if tick < 10*time.Millisecond {
		tick = 10 * time.Millisecond
	}
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		select {
		case <-done:
			return 0
		case <-t.C:
			if time.Since(time.Unix(0, last.Load())) >= idle {
				return 0
			}
		}
	}
}
