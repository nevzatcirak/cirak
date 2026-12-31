//go:build unix

package machineaddr

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"text/template"
	"time"
)

// ADR-042 section 14 (D160), task #2283: the CI case with a REAL Traefik. It starts the image below (pinned by digest), with one entry point that serves an HTTP router and, beside it, the
// machines' TCP router (TLS passthrough, `inFlightConn`, the PROXY protocol version 2 to a listener that is this test), and checks with the parser of this package that
//   - the address that arrives in the PROXY header is the real address of the client (and its port), not the address of Traefik;
//   - the TLS the client sees is the backend's own (passthrough: Traefik does not open it), and an HTTP router on the same entry point is still terminated by Traefik;
//   - a header from a peer that is not trusted is refused, whether a client sends it to the backend directly or Traefik's peer is not on the trusted list;
//   - a PROXY header a client sends THROUGH Traefik never reaches the backend;
//   - `inFlightConn` counts by the client's address with a passthrough router.
//
// It runs where Docker is: always in GitHub Actions (`GITHUB_ACTIONS=true`, where a missing Docker is a failure, not a skip), and on a machine only with CIRAK_TRAEFIK_TEST=1. Anywhere else it is
// skipped and says so: this repository's workers do not touch a Docker daemon of the host. It needs two addresses of the machine that are not loopback (the proxy's and the client's, which must differ).

// traefikImage is docker.io/library/traefik:v3.8.3, by the digest of its multi-architecture index (read from the registry on 2026-12-28). A tag can move; this cannot.
const traefikImage = "traefik@sha256:1b619d8d1a5b81c0669c88bb131d09e8fbf578f5105e6d4bc516121ef7db0a09"

type traefikSeen struct {
	peer net.Addr
	src  netip.AddrPort
	err  error
}

type traefikEnv struct {
	t                 *testing.T
	proxyIP           netip.Addr // the address Traefik reaches the backend from: the machine's own address
	clientIP          netip.Addr // the client's "real" address: an alias added to the loopback interface (a Docker bridge address is rewritten by Docker's own masquerade rule)
	otherIP           netip.Addr // a second client address, for the count by address
	trust             atomic.Pointer[Trust]
	seen              chan traefikSeen
	tPort             int
	backend           string
	dir               string
	dynamic           string
	cert              tls.Certificate
	name              string
	docker, container string // the Traefik that is started now (its log tells whether the port was taken)
}

func TestARealTraefikPassesTheClientsAddressByProxyProtocolAndRefusesTheRest(t *testing.T) {
	inActions := os.Getenv("GITHUB_ACTIONS") == "true"
	if !inActions && os.Getenv("CIRAK_TRAEFIK_TEST") != "1" {
		t.Skip("a real Traefik container runs in GitHub Actions, or here with CIRAK_TRAEFIK_TEST=1 (this repository's workers do not touch a Docker daemon)")
	}
	docker, err := exec.LookPath("docker")
	if err != nil {
		if inActions {
			t.Fatal("docker is not installed on this CI runner: the Traefik case would go unrun")
		}
		t.Skip("docker is not installed")
	}
	if out, err := exec.Command(docker, "version", "--format", "{{.Server.Version}}").CombinedOutput(); err != nil {
		if inActions {
			t.Fatalf("the docker daemon does not answer on this CI runner: %v %s", err, out)
		}
		t.Skipf("the docker daemon does not answer: %v", err)
	}
	proxyIP := defaultAddress(t, inActions)
	if !proxyIP.IsValid() {
		return
	}
	clientIP, otherIP := netip.MustParseAddr("198.18.77.1"), netip.MustParseAddr("198.18.77.2") // the benchmark range of RFC 2544: never a real host
	if !addLoopbackAliases(t, inActions, clientIP, otherIP) {
		return
	}
	e := &traefikEnv{t: t, proxyIP: proxyIP, clientIP: clientIP, otherIP: otherIP, seen: make(chan traefikSeen, 256), name: "machines.test"}
	tr, err := NewTrust([]string{proxyIP.String()}, false)
	if err != nil {
		t.Fatal(err)
	}
	e.trust.Store(tr)
	e.cert = selfSignedFor(t, e.name)

	backend := e.startBackend()
	web := e.startWeb()
	// FLAKY-3 (#2859): a port that was free when it was looked at can be taken before Traefik binds it; that one error makes another port and another start (see retryOnAddressInUse)
	if err := retryOnAddressInUse(4, func(attempt int) error {
		e.tPort = freePort(t, proxyIP)
		dir := t.TempDir()
		e.writeConfig(dir, backend, web, 2)
		e.startTraefik(docker, dir, attempt)
		return e.waitReady()
	}); err != nil {
		t.Fatal(err)
	}

	t.Run("the real address arrives and the TLS is the backend's", e.realAddress)
	t.Run("an HTTP router on the same entry point is still Traefik's", e.httpRouter)
	t.Run("a header from a peer that is not trusted is refused", e.untrusted)
	t.Run("a header a client sends through Traefik never reaches the backend", e.forgedThroughTraefik)
	t.Run("inFlightConn counts by the client's address with a passthrough router", e.inFlight)
	t.Run("the checks fail against a Traefik that is set wrongly", e.controls)
}

// ---- the parts ----

func (e *traefikEnv) realAddress(t *testing.T) {
	if err := e.checkRealAddress(); err != nil {
		t.Fatal(err)
	}
}

// checkRealAddress is the case's central claim, as a function that returns what is wrong: the client's own address and port arrive in the PROXY header, from Traefik's own address, and the
// TLS the client sees is the backend's. The negative controls below run it against a Traefik that is set wrongly and need it to say so.
func (e *traefikEnv) checkRealAddress() error {
	conn, err := e.tlsDial(e.clientIP, e.name, e.tPort, 6*time.Second)
	if conn != nil {
		defer conn.Close()
	}
	s, serr := e.seenWithin(2 * time.Second)
	if err != nil {
		return fmt.Errorf("the handshake through Traefik failed: %v (the backend saw: %v %v)", err, s.src, s.err)
	}
	if got := conn.ConnectionState().PeerCertificates[0].Subject.CommonName; got != e.name {
		return fmt.Errorf("the certificate the client sees is %q, want the backend's %q: Traefik opened the TLS", got, e.name)
	}
	if serr != nil {
		return fmt.Errorf("the backend saw no connection: %v", serr)
	}
	if s.err != nil {
		return fmt.Errorf("the backend could not read the header: %v", s.err)
	}
	local := conn.LocalAddr().(*net.TCPAddr)
	if s.src.Addr() != e.clientIP || int(s.src.Port()) != local.Port {
		return fmt.Errorf("the header says %v, the client is %v:%d: the real address did not arrive", s.src, e.clientIP, local.Port)
	}
	peer := s.peer.(*net.TCPAddr).AddrPort().Addr()
	if peer != e.proxyIP || s.src.Addr() == peer {
		return fmt.Errorf("the backend's peer is %v (want Traefik's %v) and the header's address %v must not be the proxy's", peer, e.proxyIP, s.src.Addr())
	}
	if key, err := Normalize(s.src.Addr()); err != nil || string(key) != e.clientIP.String() {
		return fmt.Errorf("the key of the address is %q %v", key, err)
	}
	return nil
}

func (e *traefikEnv) httpRouter(t *testing.T) {
	conn, cs := e.dialTLS(e.clientIP, "web.test", e.tPort)
	defer conn.Close()
	if cn := cs.PeerCertificates[0].Subject.CommonName; !strings.Contains(strings.ToUpper(cn), "TRAEFIK") {
		t.Fatalf("the HTTP router's certificate is %q: Traefik should answer it with its own", cn)
	}
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.WriteString(conn, "GET / HTTP/1.1\r\nHost: web.test\r\nConnection: close\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(conn)
	if !bytes.Contains(b, []byte("web-ok")) {
		t.Fatalf("the HTTP router did not reach its service: %q", b)
	}
	e.wantNoSeen(500 * time.Millisecond)
	// another name that no router knows: it is not the machines' router
	c2, err := e.tlsDial(e.clientIP, "other.test", e.tPort, 5*time.Second)
	if err == nil {
		c2.Close()
	}
	e.wantNoSeen(500 * time.Millisecond)
}

func (e *traefikEnv) untrusted(t *testing.T) {
	// 1. a client that talks to the backend directly and sends a header of its own: its peer is not Traefik's address
	c, err := (&net.Dialer{LocalAddr: &net.TCPAddr{IP: e.clientIP.AsSlice()}, Timeout: 3 * time.Second}).Dial("tcp4", e.backendAddr())
	if err != nil {
		t.Fatal(err)
	}
	io.WriteString(c, "PROXY TCP4 198.51.100.7 203.0.113.9 4000 443\r\n")
	s := e.wantSeen(3 * time.Second)
	c.Close()
	if !errors.Is(s.err, ErrUntrustedHeader) {
		t.Fatalf("a header sent straight to the backend by a peer that is not trusted: %v (src %v)", s.err, s.src)
	}
	// 2. the same Traefik, but the list of trusted proxies does not hold its address
	other, err := NewTrust([]string{e.clientIP.String()}, false)
	if err != nil {
		t.Fatal(err)
	}
	e.trust.Store(other)
	defer func() {
		tr, _ := NewTrust([]string{e.proxyIP.String()}, false)
		e.trust.Store(tr)
	}()
	conn, err := e.tlsDial(e.clientIP, e.name, e.tPort, 4*time.Second)
	if conn != nil {
		conn.Close()
	}
	s = e.wantSeen(3 * time.Second)
	if !errors.Is(s.err, ErrUntrustedHeader) {
		t.Fatalf("Traefik's header while its address is not on the list: %v (dial %v)", s.err, err)
	}
	if err == nil {
		t.Fatal("the TLS handshake went on after the header was refused")
	}
}

func (e *traefikEnv) forgedThroughTraefik(t *testing.T) {
	c, err := (&net.Dialer{LocalAddr: &net.TCPAddr{IP: e.clientIP.AsSlice()}, Timeout: 3 * time.Second}).Dial("tcp4", net.JoinHostPort(e.proxyIP.String(), strconv.Itoa(e.tPort)))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	io.WriteString(c, "PROXY TCP4 198.51.100.7 203.0.113.9 4000 443\r\n") // what a client could put before its hello
	_ = c.SetDeadline(time.Now().Add(6 * time.Second))
	h := tls.Client(c, &tls.Config{ServerName: e.name, InsecureSkipVerify: true})
	if err := h.Handshake(); err == nil {
		t.Fatal("a TLS handshake after a forged PROXY line went through Traefik")
	}
	e.wantNoSeen(1 * time.Second)
}

func (e *traefikEnv) inFlight(t *testing.T) {
	if err := e.checkInFlight(); err != nil {
		t.Fatal(err)
	}
}

// checkInFlight: with amount 2, two held connections of one address make a third from it be closed by Traefik before the backend is asked; another address is another count; and when the
// held ones end the address may connect again.
func (e *traefikEnv) checkInFlight() error {
	time.Sleep(time.Second) // what the cases before closed has been released
	var held []net.Conn
	defer func() {
		for _, c := range held {
			c.Close()
		}
	}()
	for i := 0; i < 2; i++ {
		var ok bool
		for try := 0; try < 10 && !ok; try++ {
			c, err := e.tlsDial(e.clientIP, e.name, e.tPort, 4*time.Second)
			if err == nil {
				held = append(held, c)
				ok = true
			} else {
				time.Sleep(300 * time.Millisecond)
			}
		}
		if !ok {
			return fmt.Errorf("held connection %d could not be made", i+1)
		}
	}
	for len(e.seen) > 0 {
		<-e.seen
	}
	if c, err := e.tlsDial(e.clientIP, e.name, e.tPort, 4*time.Second); err == nil {
		c.Close()
		return errors.New("a third connection from one address went through `inFlightConn` with amount 2")
	}
	if s, err := e.seenWithin(500 * time.Millisecond); err == nil {
		return fmt.Errorf("the backend was asked for the closed third connection: %v", s.peer)
	}
	oc, err := e.tlsDial(e.otherIP, e.name, e.tPort, 4*time.Second)
	if err != nil {
		return fmt.Errorf("a connection from another address was closed with two held from the first: %v", err)
	}
	oc.Close()
	if s, err := e.seenWithin(3 * time.Second); err != nil || s.err != nil || s.src.Addr() != e.otherIP {
		return fmt.Errorf("the other address arrived as %v %v %v", s.src, s.err, err)
	}
	for _, c := range held {
		c.Close()
	}
	held = nil
	time.Sleep(time.Second)
	for try := 0; try < 10; try++ {
		if c, err := e.tlsDial(e.clientIP, e.name, e.tPort, 4*time.Second); err == nil {
			c.Close()
			return nil
		}
		time.Sleep(300 * time.Millisecond)
	}
	return errors.New("the count of an address did not go down when its connections ended")
}

// The negative controls: the same checks against a Traefik that is set wrongly must FAIL, or the checks would pass on anything. The dynamic file is rewritten (the file provider watches it).
func (e *traefikEnv) controls(t *testing.T) {
	good := e.dynamic
	defer func() {
		e.setDynamic(t, good)
		time.Sleep(2 * time.Second)
	}()
	cases := []struct {
		name  string
		edit  func(string) string
		check func() error
	}{
		{"no PROXY protocol to the backend", func(s string) string {
			return strings.Replace(s, "      proxyProtocol:\n        version: 2\n", "      dialTimeout: 5s\n", 1)
		}, e.checkRealAddress},
		{"PROXY protocol version 1 instead of 2 (the header is still read, so this one must PASS)", func(s string) string { return strings.Replace(s, "version: 2", "version: 1", 1) }, nil},
		{"TLS terminated by Traefik instead of passed", func(s string) string {
			return strings.Replace(s, "        passthrough: true", "        passthrough: false", 1)
		}, e.checkRealAddress},
		{"no limit of connections", func(s string) string {
			return strings.Replace(s, "      middlewares:\n        - machines-limit\n", "", 1)
		}, e.checkInFlight},
	}
	for _, c := range cases {
		edited := c.edit(good)
		if edited == good {
			t.Fatalf("%s: the edit changed nothing in the dynamic file", c.name)
		}
		e.setDynamic(t, edited)
		time.Sleep(3 * time.Second) // the file provider reloads
		for len(e.seen) > 0 {
			<-e.seen
		}
		if c.check == nil {
			if err := e.checkRealAddress(); err != nil {
				t.Errorf("%s: %v", c.name, err)
			}
			continue
		}
		if err := c.check(); err == nil {
			t.Errorf("%s: the check passed against a Traefik that is set wrongly: it would pass on anything", c.name)
		} else {
			t.Logf("%s: the check fails as it must: %v", c.name, err)
		}
	}
}

// ---- the backend, the web service, Traefik ----

func (e *traefikEnv) backendAddr() string { return e.backend }

func (e *traefikEnv) startBackend() string {
	t := e.t
	ln, err := net.Listen("tcp4", e.proxyIP.String()+":0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	addr := ln.Addr().String()
	e.backend = addr
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go e.serve(c)
		}
	}()
	return addr
}

func (e *traefikEnv) serve(c net.Conn) {
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	br := bufio.NewReaderSize(c, 512)
	src, err := ReadProxy(br, c.RemoteAddr(), e.trust.Load())
	e.seen <- traefikSeen{peer: c.RemoteAddr(), src: src, err: err}
	if err != nil {
		return
	}
	tc := tls.Server(&replayConn{Conn: c, r: br}, &tls.Config{Certificates: []tls.Certificate{e.cert}, MinVersion: tls.VersionTLS12})
	if tc.Handshake() != nil {
		return
	}
	_ = c.SetReadDeadline(time.Time{})
	io.Copy(io.Discard, tc) // held until the client ends it
}

type replayConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *replayConn) Read(p []byte) (int, error) { return c.r.Read(p) }

func (e *traefikEnv) startWeb() string {
	ln, err := net.Listen("tcp4", e.proxyIP.String()+":0")
	if err != nil {
		e.t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "web-ok") })}
	go srv.Serve(ln)
	e.t.Cleanup(func() { srv.Close() })
	return ln.Addr().String()
}

func (e *traefikEnv) writeConfig(dir, backend, web string, amount int) {
	vars := map[string]any{"TraefikPort": e.tPort, "MachinesHost": e.name, "Amount": amount, "BackendAddr": backend, "WebHost": "web.test", "WebAddr": web}
	e.dir = dir
	for _, name := range []string{"traefik.yml", "dynamic.yml"} {
		tpl, err := template.ParseFiles(filepath.Join("testdata", "traefik", name+".tmpl"))
		if err != nil {
			e.t.Fatal(err)
		}
		var b bytes.Buffer
		if err := tpl.Execute(&b, vars); err != nil {
			e.t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), b.Bytes(), 0o644); err != nil {
			e.t.Fatal(err)
		}
		if name == "dynamic.yml" {
			e.dynamic = b.String()
		}
	}
}

func (e *traefikEnv) setDynamic(t *testing.T, content string) {
	t.Helper()
	tmp := filepath.Join(e.dir, "dynamic.yml.new")
	if err := os.WriteFile(tmp, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, filepath.Join(e.dir, "dynamic.yml")); err != nil { // a whole file at once
		t.Fatal(err)
	}
}

func (e *traefikEnv) startTraefik(docker, dir string, attempt int) {
	t := e.t
	name := fmt.Sprintf("cirak-traefik-ci-%d-%d", os.Getpid(), attempt)
	e.docker, e.container = docker, name
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute) // the first pull of the image
	defer cancel()
	out, err := exec.CommandContext(ctx, docker, "run", "-d", "--name", name, "--network", "host", "-v", dir+":/cfg:ro", traefikImage, "--configFile=/cfg/traefik.yml").CombinedOutput()
	if err != nil {
		t.Fatalf("docker run: %v\n%s", err, out)
	}
	t.Cleanup(func() {
		if t.Failed() {
			logs, _ := exec.Command(docker, "logs", "--tail", "150", name).CombinedOutput()
			t.Logf("the Traefik log (last lines):\n%s", logs)
		}
		_ = exec.Command(docker, "rm", "-f", name).Run()
	})
	if v, err := exec.Command(docker, "exec", name, "traefik", "version").CombinedOutput(); err == nil {
		t.Logf("traefik version:\n%s", v)
		if !bytes.Contains(v, []byte("3.8.3")) {
			t.Errorf("the pinned image is not Traefik 3.8.3: %s", v)
		}
	}
}

// errAddressInUse is the one failure of a start that is worth another: Traefik could not bind the port it was given.
var errAddressInUse = errors.New("Traefik could not bind its port: address already in use")

// retryOnAddressInUse runs try (attempt 1, 2, ...) up to n times while it answers errAddressInUse; any other answer, nil or an error, ends it. When every try finds the port taken, the error is
// returned.
func retryOnAddressInUse(n int, try func(attempt int) error) error {
	var err error
	for attempt := 1; attempt <= n; attempt++ {
		if err = try(attempt); !errors.Is(err, errAddressInUse) {
			return err
		}
	}
	return err
}

// logSaysAddressInUse says whether a Traefik log tells the port was taken (the kernel's words, in either case).
func logSaysAddressInUse(log string) bool {
	return strings.Contains(strings.ToLower(log), "address already in use")
}

func (e *traefikEnv) waitReady() error {
	deadline := time.Now().Add(60 * time.Second)
	errs := map[string]int{}
	var records []string
	for time.Now().Before(deadline) {
		for _, from := range []netip.Addr{e.clientIP} {
			c, err := e.tlsDial(from, e.name, e.tPort, 2*time.Second)
			for drained := false; !drained; {
				select {
				case s := <-e.seen:
					records = append(records, fmt.Sprintf("peer %v src %v err %v", s.peer, s.src, s.err))
				default:
					drained = true
				}
			}
			if err == nil {
				c.Close()
				time.Sleep(300 * time.Millisecond)
				for len(e.seen) > 0 {
					<-e.seen
				}
				return nil
			}
			errs[fmt.Sprintf("from %v: %v", from, err)]++
		}
		if logs, _ := exec.Command(e.docker, "logs", "--tail", "50", e.container).CombinedOutput(); logSaysAddressInUse(string(logs)) {
			e.t.Logf("port %d was taken before Traefik bound it; another one is tried", e.tPort)
			_ = exec.Command(e.docker, "rm", "-f", e.container).Run()
			return errAddressInUse
		}
		time.Sleep(500 * time.Millisecond)
	}
	var sb strings.Builder
	for k, n := range errs {
		fmt.Fprintf(&sb, "  %d x %s\n", n, k)
	}
	if len(records) > 8 {
		records = records[:8]
	}
	return fmt.Errorf("Traefik did not route the machines' name in 60 seconds.\nthe client's errors:\n%sthe backend saw %d connections, the first ones: %q", sb.String(), len(records), records)
}

// ---- helpers ----

func (e *traefikEnv) seenWithin(d time.Duration) (traefikSeen, error) {
	select {
	case s := <-e.seen:
		return s, nil
	case <-time.After(d):
		return traefikSeen{}, fmt.Errorf("the backend saw no connection in %v", d)
	}
}

func (e *traefikEnv) wantSeen(d time.Duration) traefikSeen {
	e.t.Helper()
	select {
	case s := <-e.seen:
		return s
	case <-time.After(d):
		e.t.Fatalf("the backend saw no connection in %v", d)
	}
	return traefikSeen{}
}

func (e *traefikEnv) wantNoSeen(d time.Duration) {
	e.t.Helper()
	select {
	case s := <-e.seen:
		e.t.Fatalf("the backend saw a connection it should not have: peer %v src %v err %v", s.peer, s.src, s.err)
	case <-time.After(d):
	}
}

func (e *traefikEnv) dialTLS(from netip.Addr, sni string, port int) (*tls.Conn, tls.ConnectionState) {
	e.t.Helper()
	c, err := e.tlsDial(from, sni, port, 8*time.Second)
	if err != nil {
		e.t.Fatalf("tls dial %s from %v: %v", sni, from, err)
	}
	return c, c.ConnectionState()
}

// tlsDial connects from the given address of this machine to Traefik's listener (on the machine's own address, so the connection stays on the machine) and does the handshake.
func (e *traefikEnv) tlsDial(from netip.Addr, sni string, port int, d time.Duration) (*tls.Conn, error) {
	dialer := &net.Dialer{LocalAddr: &net.TCPAddr{IP: from.AsSlice()}, Timeout: d}
	raw, err := dialer.Dial("tcp4", net.JoinHostPort(e.proxyIP.String(), strconv.Itoa(port)))
	if err != nil {
		return nil, err
	}
	_ = raw.SetDeadline(time.Now().Add(d))
	c := tls.Client(raw, &tls.Config{ServerName: sni, InsecureSkipVerify: true, MinVersion: tls.VersionTLS12})
	if err := c.Handshake(); err != nil {
		raw.Close()
		return nil, err
	}
	_ = raw.SetDeadline(time.Time{})
	return c, nil
}

// defaultAddress is the address the machine reaches the world from: Traefik's peer at the backend, and the one trusted proxy of the case.
func defaultAddress(t *testing.T, inActions bool) netip.Addr {
	t.Helper()
	if c, err := net.Dial("udp4", "192.0.2.1:9"); err == nil { // no packet is sent: the route is chosen
		defer c.Close()
		if ap, err := netip.ParseAddrPort(c.LocalAddr().String()); err == nil && !ap.Addr().IsLoopback() && !ap.Addr().IsUnspecified() {
			return ap.Addr()
		}
	}
	msg := "this machine has no address that is not loopback to reach the world from"
	if inActions {
		t.Fatal(msg)
	}
	t.Skip(msg)
	return netip.Addr{}
}

// addLoopbackAliases gives the machine two more addresses on its loopback interface, for the clients (a client must have an address of its own that is not the proxy's, not loopback,
// and not one Docker rewrites: the addresses of its bridges are masqueraded when they leave for another interface, and then Traefik sees the host's address). It needs `sudo -n ip`; where that
// is missing the case is skipped, and in GitHub Actions (where the runner user has sudo) it is a failure.
func addLoopbackAliases(t *testing.T, inActions bool, addrs ...netip.Addr) bool {
	t.Helper()
	if out, err := exec.Command("sudo", "-n", "true").CombinedOutput(); err != nil {
		if inActions {
			t.Fatalf("sudo without a password is not available to add the client addresses: %v %s", err, out)
		}
		t.Skip("sudo without a password is not available to add the client addresses")
		return false
	}
	for _, a := range addrs {
		a := a
		if out, err := exec.Command("sudo", "-n", "ip", "addr", "add", a.String()+"/32", "dev", "lo").CombinedOutput(); err != nil {
			t.Fatalf("ip addr add %v: %v %s", a, err, out)
		}
		t.Cleanup(func() { _ = exec.Command("sudo", "-n", "ip", "addr", "del", a.String()+"/32", "dev", "lo").Run() })
	}
	return true
}

func freePort(t *testing.T, ip netip.Addr) int {
	t.Helper()
	ln, err := net.Listen("tcp4", ip.String()+":0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func selfSignedFor(t *testing.T, name string) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name}, DNSNames: []string{name}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}
