package main

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestTunnelArgsAreAnHTTPSHopWithAVerifiedCAPool(t *testing.T) {
	args := tunnelArgs("127.0.0.1", "8443", "/home/u/.config/cirak/origin/origin.crt")
	want := []string{"tunnel", "--no-autoupdate", "--url", "https://127.0.0.1:8443", "--origin-ca-pool", "/home/u/.config/cirak/origin/origin.crt"}
	if strings.Join(args, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("args = %q", args)
	}
	joined := strings.Join(args, " ")
	for _, banned := range []string{"no-tls-verify", "http://", "--http-host-header", "--origin-server-name", "noTLSVerify", "insecure"} {
		if strings.Contains(joined, banned) {
			t.Errorf("the tunnel arguments contain %q: %s", banned, joined)
		}
	}
}

func TestTunnelEnvDropsEveryCirakAndOpenCodeName(t *testing.T) {
	in := []string{
		"PATH=/usr/bin", "HOME=/home/u", "CIRAK_TOKEN=secret", "CIRAK_TOKEN_FILE=/x", "OPENCODE_SERVER_PASSWORD=pw",
		"OPENCODE_URL=http://x", "BRIDGE_TOKEN=old", "CIRAK_CONFIG=/c", "LANG=C.UTF-8", "HARNESS_BRIDGE_X=1",
	}
	got := strings.Join(tunnelEnv(in), "\n")
	for _, name := range []string{"CIRAK_", "OPENCODE_", "BRIDGE_", "HARNESS_BRIDGE", "secret", "pw"} {
		if strings.Contains(got, name) {
			t.Errorf("the tunnel environment keeps %q:\n%s", name, got)
		}
	}
	for _, keep := range []string{"PATH=/usr/bin", "HOME=/home/u", "LANG=C.UTF-8"} {
		if !strings.Contains(got, keep) {
			t.Errorf("the tunnel environment lost %q", keep)
		}
	}
}

// fakeTunnel is the injected cloudflared process: nothing here runs a program or opens a socket.
type fakeTunnel struct {
	pr      *io.PipeReader
	pw      *io.PipeWriter
	stopped chan struct{}
	once    sync.Once
	exitErr error
}

func newFakeTunnel() *fakeTunnel {
	pr, pw := io.Pipe()
	return &fakeTunnel{pr: pr, pw: pw, stopped: make(chan struct{})}
}

func (f *fakeTunnel) Output() io.Reader { return f.pr }
func (f *fakeTunnel) Wait() error       { <-f.stopped; return f.exitErr }
func (f *fakeTunnel) Stop()             { f.once.Do(func() { close(f.stopped); f.pw.Close() }) }

// say prints one line as cloudflared would.
func (f *fakeTunnel) say(line string) { _, _ = io.WriteString(f.pw, line+"\n") }

// die simulates the process ending by itself.
func (f *fakeTunnel) die(err error) { f.exitErr = err; f.Stop() }

func TestWaitForHostReturnsTheFirstExactHost(t *testing.T) {
	f := newFakeTunnel()
	defer f.Stop()
	w := watchTunnel(f.Output())
	go func() {
		f.say("INF Requesting new quick Tunnel on trycloudflare.com...")
		f.say(`ERR Post "https://api.trycloudflare.com/tunnel": retrying`)
		f.say("INF |  https://calm-river-7.trycloudflare.com  |")
	}()
	host, err := waitForHost(context.Background(), w, 5*time.Second)
	if err != nil || host != "calm-river-7.trycloudflare.com" {
		t.Fatalf("host %q err %v", host, err)
	}
}

func TestWaitForHostNeverAcceptsAnUnmatchedHost(t *testing.T) {
	for name, line := range map[string]string{
		"look-alike": "INF |  https://evil.example/x.trycloudflare.com  |",
		"path":       "INF https://abc.trycloudflare.com/path",
		"port":       "INF https://abc.trycloudflare.com:443",
		"upper-case": "INF https://ABC.trycloudflare.com",
		"userinfo":   "INF https://user@abc.trycloudflare.com",
		"api":        "INF https://api.trycloudflare.com",
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeTunnel()
			w := watchTunnel(f.Output())
			go func() { f.say(line); f.die(nil) }()
			host, err := waitForHost(context.Background(), w, 5*time.Second)
			if err == nil || host != "" {
				t.Fatalf("accepted %q (err %v)", host, err)
			}
		})
	}
}

func TestWaitForHostRefusesTwoDifferentHostsInOneLine(t *testing.T) {
	f := newFakeTunnel()
	defer f.Stop()
	w := watchTunnel(f.Output())
	go f.say("| https://one.trycloudflare.com | https://two.trycloudflare.com |")
	if host, err := waitForHost(context.Background(), w, 5*time.Second); err == nil || host != "" {
		t.Fatalf("an ambiguous line gave %q %v", host, err)
	}
}

func TestWaitForHostTimesOutAndHonoursContext(t *testing.T) {
	f := newFakeTunnel()
	defer f.Stop()
	w := watchTunnel(f.Output())
	if _, err := waitForHost(context.Background(), w, 30*time.Millisecond); err == nil || !strings.Contains(err.Error(), "no tunnel address") {
		t.Fatalf("timeout: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := waitForHost(ctx, watchTunnel(newFakeTunnel().Output()), time.Minute); !errors.Is(err, context.Canceled) {
		t.Fatalf("context: %v", err)
	}
}

func TestWatchTunnelCapsAnUnboundedLine(t *testing.T) {
	f := newFakeTunnel()
	defer f.Stop()
	w := watchTunnel(f.Output())
	go func() {
		f.say(strings.Repeat("x", 1<<20)) // one huge line, no URL
		f.say("INF https://after-the-flood.trycloudflare.com")
	}()
	host, err := waitForHost(context.Background(), w, 5*time.Second)
	if err != nil || host != "after-the-flood.trycloudflare.com" {
		t.Fatalf("host %q err %v", host, err)
	}
}
