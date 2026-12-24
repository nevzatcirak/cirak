//go:build linux

package wsrun

import (
	"bufio"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	codeTick       = 5 * time.Second
	codeStartBound = 60 * time.Second
)

// Established counts the established TCP connections whose local port is port, read from the kernel's own table (the relay's connections to code-server's loopback port are the ones
// that count; so is a WebSocket an open editor keeps). It is the default of Options.CodeEstablished.
func established(port int) (int, error) {
	n, any := 0, false
	for _, f := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		fh, err := os.Open(f)
		if err != nil {
			continue
		}
		any = true
		sc := bufio.NewScanner(io.LimitReader(fh, 8<<20))
		sc.Scan() // the header
		for sc.Scan() {
			fs := strings.Fields(sc.Text())
			if len(fs) < 4 || fs[3] != "01" { // 01 is ESTABLISHED
				continue
			}
			i := strings.LastIndexByte(fs[1], ':')
			if i < 0 {
				continue
			}
			if p, err := strconv.ParseUint(fs[1][i+1:], 16, 32); err == nil && int(p) == port {
				n++
			}
		}
		fh.Close()
	}
	if !any {
		return 0, os.ErrNotExist
	}
	return n, nil
}

// serveCode is the subcommand. It returns 125 for any other command line (nothing started), 1 when code-server could not be started or did not answer in time (it prints nothing
// but one fixed line on stderr), and 0 when it stopped code-server because nothing was connected for the idle time, or because code-server ended on its own.
func serveCode(argv []string, o Options) int {
	idle, ok := codeIdleSeconds(argv)
	if !ok || o.Stdout == nil {
		return refuse(o)
	}
	if o.CodeIdleScale > 0 { // tests: seconds are shortened, never in production
		idle = int(float64(idle) * o.CodeIdleScale)
		if idle < 1 {
			idle = 1
		}
	}
	tick, bound := o.CodeTick, o.CodeStartBound
	if tick <= 0 {
		tick = codeTick
	}
	if bound <= 0 {
		bound = codeStartBound
	}
	count := o.CodeEstablished
	if count == nil {
		count = established
	}
	listening := func() bool {
		dial := o.Dial
		if dial == nil {
			dial = func(n, a string) (net.Conn, error) { return net.DialTimeout(n, a, 2*time.Second) }
		}
		c, err := dial("tcp", net.JoinHostPort(RelayHost, strconv.Itoa(CodeServerListenPort)))
		if err != nil {
			return false
		}
		_ = c.Close()
		return true
	}
	// a code-server of this workspace already answers (the Bridge restarted and forgot it, or two connections raced): say so and stay as long as it answers, so that the Bridge's
	// view of "running" is the same exec; the supervisor that started it keeps the idle rule
	if listening() {
		_, _ = io.WriteString(o.Stdout, CodeReady)
		for listening() {
			time.Sleep(tick)
		}
		return 0
	}
	bin := o.CodeBin
	if bin == "" {
		bin = CodeServerBin
	}
	null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return startFailedCode(o)
	}
	defer null.Close()
	proc, err := os.StartProcess(bin, append([]string{bin}, CodeServerArgs()...), &os.ProcAttr{
		Dir: o.Dir, Env: codeEnv(o.Env), Files: []*os.File{null, null, null}, Sys: &syscall.SysProcAttr{Setpgid: true},
	})
	if err != nil {
		return startFailedCode(o)
	}
	g := &group{pgid: proc.Pid}
	exited := make(chan struct{})
	go func() { _, _ = proc.Wait(); close(exited) }()
	stop := func() {
		g.signal(syscall.SIGTERM)
		select {
		case <-exited:
		case <-time.After(10 * time.Second):
			_ = syscall.Kill(-g.pgid, syscall.SIGKILL)
			<-exited
		}
		_ = syscall.Kill(-g.pgid, syscall.SIGKILL) // anything its own children left in the group
	}
	deadline := time.Now().Add(bound)
	for !listening() {
		select {
		case <-exited:
			return startFailedCode(o)
		case <-time.After(tick / 10):
		}
		if time.Now().After(deadline) {
			stop()
			return startFailedCode(o)
		}
	}
	_, _ = io.WriteString(o.Stdout, CodeReady)
	last := time.Now()
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		select {
		case <-exited:
			_ = syscall.Kill(-g.pgid, syscall.SIGKILL)
			return 0
		case <-t.C:
			if n, err := count(CodeServerListenPort); err != nil || n > 0 { // a table that cannot be read is use, never idleness
				last = time.Now()
				continue
			}
			if time.Since(last) >= time.Duration(idle)*time.Second {
				stop()
				return 0
			}
		}
	}
}

func startFailedCode(o Options) int {
	if o.Stderr != nil {
		_, _ = io.WriteString(o.Stderr, "cirak-ws-run: serve-code: code-server did not start\n")
	}
	return 1
}
