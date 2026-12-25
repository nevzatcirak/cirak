package wsrun

import (
	"bufio"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/nevzatcirak/cirak/internal/workspace/portrule"
)

// ADR-038 A5 PT5 (task #1812): `cirak-ws-run listening` prints the application ports something listens on in the container, for the console card's suggestions (section 4, "Ports
// seen listening"). It takes no argument; it reads the container's own socket tables (the network namespace it runs in) and prints decimal ports in LISTEN state that the port rule
// accepts (so 1024 and over, never 4096 or 8080), sorted, each once, one per line, at most MaxListening. It prints nothing else: no address, no process, no inode.

// ProcNetTables are the socket tables of the container's network namespace.
var ProcNetTables = []string{"/proc/net/tcp", "/proc/net/tcp6"}

const (
	// MaxListening bounds the ports printed.
	MaxListening = 32
	// maxProcNet bounds the bytes read of one table.
	maxProcNet = 4 << 20
	// tcpListen is the kernel's state word of a listening socket (TCP_LISTEN, 10).
	tcpListen = "0A"
)

// listening is the subcommand: argv is exactly `listening`. It returns 125 for any other command line, 1 when no table could be read, and 0 otherwise (also with no port).
func listening(argv []string, o Options) int {
	if len(argv) != 1 || o.Stdout == nil {
		return refuse(o)
	}
	tables := o.ProcNet
	if tables == nil {
		tables = ProcNetTables
	}
	seen := map[int]bool{}
	read := 0
	for _, p := range tables {
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		ok := listenPorts(io.LimitReader(f, maxProcNet), seen)
		_ = f.Close()
		if ok {
			read++
		}
	}
	if read == 0 {
		if o.Stderr != nil {
			_, _ = io.WriteString(o.Stderr, "cirak-ws-run: listening: cannot read the socket table\n")
		}
		return 1
	}
	ports := make([]int, 0, len(seen))
	for p := range seen {
		ports = append(ports, p)
	}
	sort.Ints(ports)
	if len(ports) > MaxListening {
		ports = ports[:MaxListening]
	}
	var b strings.Builder
	for _, p := range ports {
		b.WriteString(strconv.Itoa(p))
		b.WriteByte('\n')
	}
	_, _ = io.WriteString(o.Stdout, b.String())
	return 0
}

// listenPorts adds to seen the local port of every LISTEN row of one table (`sl local_address rem_address st ...`, the address `HEX:PORTHEX`) that the rule accepts. A row that is not
// exactly that shape is skipped; the table counts as read when its header was.
func listenPorts(r io.Reader, seen map[int]bool) bool {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 4096), 64<<10)
	if !sc.Scan() || !strings.HasPrefix(strings.TrimSpace(sc.Text()), "sl") {
		return false
	}
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 4 || f[3] != tcpListen {
			continue
		}
		i := strings.LastIndexByte(f[1], ':')
		if i < 0 || len(f[1])-i-1 != 4 {
			continue
		}
		n, err := strconv.ParseUint(f[1][i+1:], 16, 16)
		if err != nil || !portrule.App(int(n)) {
			continue
		}
		seen[int(n)] = true
	}
	return true
}
