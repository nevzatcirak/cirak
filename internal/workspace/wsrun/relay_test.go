package wsrun

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// ADR-038 A3 UP1: `cirak-ws-run relay <port>`, the in-container half of the exec-attach relay. The tests give the wrapper a Dial of their own (the one seam of the
// subcommand), so no real port 4096 or 8080 is needed and every address it asks for is recorded.

type dialRec struct {
	mu     sync.Mutex
	asked  []string               // network+" "+addr, as the relay asked
	target string                 // where a permitted address leads (a test listener); empty: every dial fails
	allow  func(addr string) bool // which addresses lead to target; nil: 127.0.0.1:4096 and 127.0.0.1:8080
}

func (d *dialRec) dial(network, addr string) (net.Conn, error) {
	d.mu.Lock()
	d.asked = append(d.asked, network+" "+addr)
	t, allow := d.target, d.allow
	d.mu.Unlock()
	if allow == nil {
		allow = func(a string) bool { return a == "127.0.0.1:4096" || a == "127.0.0.1:8080" }
	}
	if t == "" || !allow(addr) {
		return nil, errors.New("DIALSECRET no route")
	}
	return net.Dial("tcp", t)
}

func (d *dialRec) calls() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.asked...)
}

func relayListener(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip("no loopback here:", err)
	}
	t.Cleanup(func() { ln.Close() })
	return ln
}

// biggest records the largest single write: the bound of a frame.
type biggest struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int
}

func (b *biggest) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(p) > b.max {
		b.max = len(p)
	}
	return b.buf.Write(p)
}

func (b *biggest) snapshot() ([]byte, int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]byte(nil), b.buf.Bytes()...), b.max
}

type relayRun struct {
	in     *io.PipeWriter
	out    *biggest
	errb   *biggest
	code   chan int
	dialer *dialRec
}

func startRelay(t *testing.T, argv []string, d *dialRec, mod func(*Options)) *relayRun {
	t.Helper()
	pr, pw := io.Pipe()
	r := &relayRun{in: pw, out: &biggest{}, errb: &biggest{}, code: make(chan int, 1), dialer: d}
	o := Options{Env: []string{"CANARY=ENVSECRET-0123456789"}, Dir: "/", Stdin: pr, Stdout: r.out, Stderr: r.errb, Dial: d.dial}
	if mod != nil {
		mod(&o)
	}
	go func() { r.code <- Run(argv, o) }()
	t.Cleanup(func() { pw.Close(); pr.Close() })
	return r
}

func (r *relayRun) wait(t *testing.T, bound time.Duration) int {
	t.Helper()
	select {
	case c := <-r.code:
		return c
	case <-time.After(bound):
		t.Fatal("the relay did not end")
		return -1
	}
}

// Only one of the Bridge's two ports or an application port of the rule (A5 PT5: 4095 and 8081 are application ports now, TestTheRelayFollowsTheOneTableOfThePortRule), as the
// exact decimal text, with nothing after it: everything else is refused with 125 and nothing is dialled.
func TestTheRelayRefusesAnythingButTheTwoPortsAndDialsNothing(t *testing.T) {
	for name, argv := range map[string][]string{
		"no port":           {"relay"},
		"ssh":               {"relay", "22"},
		"a privileged port": {"relay", "1023"},
		"zero":              {"relay", "0"},
		"too big":           {"relay", "65536"},
		"extra argument":    {"relay", "4096", "x"},
		"two ports":         {"relay", "4096", "8080"},
		"leading zero":      {"relay", "04096"},
		"plus sign":         {"relay", "+4096"},
		"leading space":     {"relay", " 4096"},
		"trailing space":    {"relay", "4096 "},
		"hex":               {"relay", "0x1000"},
		"float":             {"relay", "4096.0"},
		"host and port":     {"relay", "127.0.0.1:4096"},
		"a name":            {"relay", "localhost"},
		"port as flag":      {"relay", "-p", "4096"},
		"after dashes":      {"relay", "--", "4096"},
		"empty":             {"relay", ""},
		"newline":           {"relay", "4096\n"},
		"unicode digits":    {"relay", "٤٠٩٦"},
		"wrong case":        {"Relay", "4096"},
		"glued":             {"relay4096"},
		"prefix glued":      {"relayx", "4096"},
		"dot after relay":   {"relay.", "4096"},
		"relay then run":    {"relay", "run"},
		"version as a port": {"relay", "version"},
	} {
		t.Run(strings.ReplaceAll(name, " ", "_"), func(t *testing.T) {
			ln := relayListener(t)
			d := &dialRec{target: ln.Addr().String()}
			r := startRelay(t, argv, d, nil)
			if c := r.wait(t, 5*time.Second); c != 125 {
				t.Errorf("exit %d, want 125", c)
			}
			if got := d.calls(); len(got) != 0 {
				t.Errorf("dialled %v", got)
			}
			out, _ := r.out.snapshot()
			if len(out) != 0 {
				t.Errorf("stdout %q", out)
			}
			if e, _ := r.errb.snapshot(); !strings.Contains(string(e), "refused command line") || strings.Contains(string(e), "ENVSECRET") {
				t.Errorf("stderr %q", e)
			}
		})
	}
}

// 1 MiB of binary crosses both ways, unchanged, to each of the two ports, at the one address the relay may ask for; no write is larger than the frame bound.
func TestTheRelayCarriesAMebibyteBothWaysUnchanged(t *testing.T) {
	for _, port := range []string{"4096", "8080"} {
		t.Run(port, func(t *testing.T) {
			ln := relayListener(t)
			d := &dialRec{target: ln.Addr().String()}
			up, down := make([]byte, 1<<20), make([]byte, 1<<20)
			_, _ = rand.Read(up)
			_, _ = rand.Read(down)
			got := make(chan []byte, 1)
			go func() {
				c, err := ln.Accept()
				if err != nil {
					got <- nil
					return
				}
				defer c.Close()
				wdone := make(chan struct{}) // the server closes only after its own 1 MiB is written: a close under load must not cut it (review #1551 P2-1)
				go func() { _, _ = c.Write(down); close(wdone) }()
				b := make([]byte, len(up))
				if _, err := io.ReadFull(c, b); err != nil {
					got <- nil
					return
				}
				got <- b
				select {
				case <-wdone:
				case <-time.After(30 * time.Second):
				}
			}()
			r := startRelay(t, []string{"relay", port}, d, nil)
			go func() { _, _ = r.in.Write(up) }()
			ended := -1 // the relay ended by itself before the transfer was over: a failure, at once
			select {
			case b := <-got:
				if !bytes.Equal(b, up) {
					t.Error("the bytes the server got are not the bytes sent in")
				}
			case ended = <-r.code:
				t.Fatalf("the relay ended with %d before 1 MiB crossed (dialled %v)", ended, d.calls())
			case <-time.After(20 * time.Second):
				t.Fatal("the server did not get 1 MiB")
			}
			for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(5 * time.Millisecond) {
				if b, _ := r.out.snapshot(); len(b) >= len(down) {
					break
				}
				select {
				case ended = <-r.code: // the server closes once it has read 1 MiB, which ends the relay: all the output must be out by then
					if b, _ := r.out.snapshot(); len(b) < len(down) {
						t.Fatalf("the relay ended with %d after %d of %d bytes came out", ended, len(b), len(down))
					}
					r.code <- ended
				default:
				}
				if time.Now().After(deadline) {
					t.Fatal("stdout did not get 1 MiB")
				}
			}
			b, max := r.out.snapshot()
			if !bytes.Equal(b, down) {
				t.Error("the bytes on stdout are not the bytes the server sent")
			}
			if max > 32768 || max > RelayChunk || max == 0 { // the literal 32768 too: a bound raised together with RelayChunk must fail (review #1551 P3-2)
				t.Errorf("largest write %d, bound %d", max, RelayChunk)
			}
			_ = r.in.Close() // the client ends: the relay ends
			if c := r.wait(t, 10*time.Second); c != 0 {
				t.Errorf("exit %d", c)
			}
			if got := d.calls(); len(got) != 1 || got[0] != "tcp 127.0.0.1:"+port {
				t.Errorf("dialled %v, want exactly tcp 127.0.0.1:%s", got, port)
			}
		})
	}
}

// Either side ending ends the relay and closes the other.
func TestTheRelayEndsWhenEitherSideEnds(t *testing.T) {
	t.Run("the server closes first", func(t *testing.T) {
		ln := relayListener(t)
		go func() {
			if c, err := ln.Accept(); err == nil {
				_, _ = c.Write([]byte("hi"))
				c.Close()
			}
		}()
		r := startRelay(t, []string{"relay", "4096"}, &dialRec{target: ln.Addr().String()}, nil)
		if c := r.wait(t, 10*time.Second); c != 0 {
			t.Errorf("exit %d", c)
		}
		if b, _ := r.out.snapshot(); string(b) != "hi" {
			t.Errorf("stdout %q", b)
		}
	})
	t.Run("the client closes first", func(t *testing.T) {
		ln := relayListener(t)
		seen := make(chan error, 1)
		go func() {
			c, err := ln.Accept()
			if err != nil {
				seen <- err
				return
			}
			defer c.Close()
			_, err = io.Copy(io.Discard, c) // returns when the relay closes its side
			seen <- err
		}()
		r := startRelay(t, []string{"relay", "8080"}, &dialRec{target: ln.Addr().String()}, nil)
		go func() { // a relay that stops reading must fail the test fast, not block the write for the whole go test timeout
			_, _ = r.in.Write([]byte("x"))
			_ = r.in.Close()
		}()
		if c := r.wait(t, 10*time.Second); c != 0 {
			t.Errorf("exit %d", c)
		}
		select {
		case <-seen:
		case <-time.After(10 * time.Second):
			t.Fatal("the server's side was not closed")
		}
	})
}

// The idle time is bounded: with nothing flowing either way the relay ends by itself; traffic in either direction keeps it open.
func TestTheRelayEndsAfterTheIdleLimitAndTrafficKeepsItOpen(t *testing.T) {
	ln := relayListener(t)
	srv := make(chan net.Conn, 1)
	go func() {
		if c, err := ln.Accept(); err == nil {
			srv <- c
		}
	}()
	r := startRelay(t, []string{"relay", "4096"}, &dialRec{target: ln.Addr().String()}, func(o *Options) { o.RelayIdle = 400 * time.Millisecond })
	var c net.Conn
	select {
	case c = <-srv:
	case code := <-r.code:
		t.Fatalf("the relay ended with %d before it dialled", code)
	case <-time.After(10 * time.Second):
		t.Fatal("the relay never dialled")
	}
	defer c.Close()
	start := time.Now()
	for i := 0; i < 8; i++ { // 8 x 150 ms = 1.2 s of traffic, three times the idle limit
		time.Sleep(150 * time.Millisecond)
		if i%2 == 0 {
			go func() { _, _ = r.in.Write([]byte("a")) }() // never blocks the test on a relay that stopped reading
		} else {
			_, _ = c.Write([]byte("b"))
		}
	}
	select {
	case code := <-r.code:
		t.Fatalf("the relay ended after %v with traffic flowing (exit %d)", time.Since(start), code)
	default:
	}
	code := r.wait(t, 10*time.Second)
	if code != 0 {
		t.Errorf("exit %d", code)
	}
	if d := time.Since(start); d < 1200*time.Millisecond {
		t.Errorf("ended after %v", d)
	}
	// the end by idleness closes the port's side too: the server reads to the end of the stream, not to a timeout
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.Copy(io.Discard, c); err != nil {
		t.Errorf("the connection to the port was left open after the idle end: %v", err)
	}
}

// A dial that fails is a closed exit with a fixed text: nothing of the error, the address or the environment is printed.
func TestTheRelayDialFailureIsClosedAndSaysNothingMore(t *testing.T) {
	d := &dialRec{} // no target: every dial fails with DIALSECRET
	r := startRelay(t, []string{"relay", "4096"}, d, nil)
	if c := r.wait(t, 10*time.Second); c != 1 {
		t.Errorf("exit %d, want 1", c)
	}
	out, _ := r.out.snapshot()
	e, _ := r.errb.snapshot()
	if len(out) != 0 || !strings.Contains(string(e), "cannot reach the port") {
		t.Errorf("stdout %q stderr %q", out, e)
	}
	for _, s := range []string{"DIALSECRET", "127.0.0.1", "ENVSECRET"} {
		if strings.Contains(string(e), s) {
			t.Errorf("stderr %q holds %q", e, s)
		}
	}
}

// The relay never reads or prints the environment: whatever the wrapper was given, nothing of it reaches either stream (a canary in Env).
func TestTheRelayNeverPrintsTheEnvironment(t *testing.T) {
	ln := relayListener(t)
	go func() {
		if c, err := ln.Accept(); err == nil {
			_, _ = c.Write([]byte("hello"))
			time.Sleep(100 * time.Millisecond)
			c.Close()
		}
	}()
	r := startRelay(t, []string{"relay", "4096"}, &dialRec{target: ln.Addr().String()}, nil)
	_ = r.wait(t, 10*time.Second)
	out, _ := r.out.snapshot()
	e, _ := r.errb.snapshot()
	if string(out) != "hello" || len(e) != 0 {
		t.Errorf("stdout %q stderr %q", out, e)
	}
	if strings.Contains(string(out)+string(e), "ENVSECRET") {
		t.Error("the environment reached a stream")
	}
}
