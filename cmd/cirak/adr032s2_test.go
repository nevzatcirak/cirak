package main

import (
	"bytes"
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/admin"
)

// ADR-032 S2 (items 1, 2a): the listener the process actually bound, reported over the admin socket, is the verdict of
// `status` and `doctor`; the host's TCP dial is the second, labelled check (in remote mode it may be filtered by the host's
// own firewall, the live rc.4/rc.5 false alarm).

func boundReport(bound string, tls bool) func(context.Context, string) (admin.Report, error) {
	return func(context.Context, string) (admin.Report, error) {
		return admin.Report{Protocol: 1, Version: "v0.4.0", Status: admin.Status{Listen: &admin.Listener{Bound: bound, TLS: tls, StartedAt: "2026-12-08T13:00:00Z"}}}, nil
	}
}

func s2Status(t *testing.T, remote bool, dialErr error, report func(context.Context, string) (admin.Report, error)) (string, []string) {
	t.Helper()
	h := r685Harness(t)
	if remote {
		h.cfg.Remote = true
		h.cfg.Listen = "172.18.0.1:8444"
		r685Edit(t, h, `{"server":{"listen":"172.18.0.1:8444"}}`+"\n")
	}
	r685Started(t, h)
	d := h.deps()
	var dialed []string
	d.dial = func(addr string) error {
		dialed = append(dialed, addr)
		return dialErr
	}
	d.report = report
	if code := runService("status", nil, d); code != 0 {
		t.Fatalf("status: %s", h.all())
	}
	return h.out.String(), dialed
}

func TestS2RemoteStatusWithAFilteredDialReportsTheBoundListener(t *testing.T) {
	out, dialed := s2Status(t, true, errors.New("i/o timeout"), boundReport("172.18.0.1:8444", true))
	if !strings.Contains(out, "listening: unknown from the host (the process reports bound 172.18.0.1:8444; the host dial is filtered)") {
		t.Errorf("remote mode, filtered dial:\n%s", out)
	}
	if strings.Contains(out, "listening: no") {
		t.Errorf("a failed host dial was reported as not listening:\n%s", out)
	}
	if len(dialed) != 1 || dialed[0] != "172.18.0.1:8444" {
		t.Errorf("dialed %v", dialed)
	}
}

func TestS2RemoteStatusWithAnAnsweringDialSaysYesFromTheProcess(t *testing.T) {
	out, _ := s2Status(t, true, nil, boundReport("172.18.0.1:8444", true))
	if !strings.Contains(out, "listening: yes (bound 172.18.0.1:8444, TLS, reported by the process)") {
		t.Errorf("remote mode, dial answers:\n%s", out)
	}
}

func TestS2StatusPrintsTheBoundAddressNotTheConfiguredOne(t *testing.T) {
	// the process bound a different address than the config names (a wildcard, port 0, a stale config): the report wins
	out, _ := s2Status(t, true, errors.New("i/o timeout"), boundReport("[::]:8444", true))
	if !strings.Contains(out, "the process reports bound [::]:8444") {
		t.Errorf("the configured address was printed instead of the bound one:\n%s", out)
	}
}

func TestS2LocalStatusKeepsTheDial(t *testing.T) {
	out, dialed := s2Status(t, false, nil, boundReport("127.0.0.1:8080", false))
	if !strings.Contains(out, "listening: yes (bound 127.0.0.1:8080, no TLS, reported by the process; 127.0.0.1:8080 answers)") || len(dialed) != 1 {
		t.Errorf("local mode, dial answers:\n%s (dialed %v)", out, dialed)
	}
	out, _ = s2Status(t, false, errors.New("connection refused"), boundReport("127.0.0.1:8080", false))
	if !strings.Contains(out, "listening: bound but not answering (the process reports bound 127.0.0.1:8080, no TLS; the dial to 127.0.0.1:8080 failed)") || strings.Contains(out, "listening: no") {
		t.Errorf("local mode, dial fails but the process reports its listener:\n%s", out)
	}
}

func TestS2NoAdminReportKeepsTheCurrentWording(t *testing.T) {
	for name, report := range map[string]func(context.Context, string) (admin.Report, error){
		"unreachable": func(context.Context, string) (admin.Report, error) {
			return admin.Report{}, errors.New("connect admin socket: no such file")
		},
		"legacy":    func(context.Context, string) (admin.Report, error) { return admin.Report{Protocol: 0}, nil },
		"not bound": boundReport(admin.ListenUnknown, false),
		"not asked": nil,
	} {
		out, _ := s2Status(t, false, errors.New("connection refused"), report)
		if !strings.Contains(out, "listening: no (nothing answers on 127.0.0.1:8080)") {
			t.Errorf("%s: the current wording changed:\n%s", name, out)
		}
	}
}

func TestS2BindRecordsTheBoundAddressNotTheConfiguredOne(t *testing.T) {
	var got admin.Listener
	at := time.Date(2026, 12, 8, 13, 0, 0, 0, time.UTC)
	ln, line, err := bindBridge("127.0.0.1:0", true, func(l admin.Listener) { got = l }, func() time.Time { return at })
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	bound := ln.Addr().String()
	if strings.HasSuffix(bound, ":0") || got.Bound != bound || !got.TLS || got.StartedAt != "2026-12-08T13:00:00Z" {
		t.Fatalf("recorded %+v for listener %s", got, bound)
	}
	if line != "Bridge listening on 127.0.0.1:0 (bound "+bound+", tls=true)" {
		t.Fatalf("log line %q", line)
	}
}

func TestS2AFailedBindRecordsNothing(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	called := false
	if ln, _, err := bindBridge(busy.Addr().String(), false, func(admin.Listener) { called = true }, time.Now); err == nil {
		ln.Close()
		t.Fatal("a second bind of a used port succeeded")
	}
	if called {
		t.Fatal("a failed bind was recorded as bound")
	}
}

func s2Doctor(t *testing.T, remote bool, dialErr error, rpt *admin.Report, procOK bool) string {
	t.Helper()
	var out bytes.Buffer
	rep := &report{out: &out}
	d := doctorDeps{
		dial:       func(network, addr string, timeout time.Duration) error { return dialErr },
		procListen: func(pid, port int) (bool, error) { return procOK, nil },
	}
	reportListenerWithProcess(rep, "172.18.0.1:8444", remote, rpt, d)
	return out.String()
}

func TestS2DoctorRemoteFilteredDialTrustsTheProcessReport(t *testing.T) {
	rpt := &admin.Report{Protocol: 1, Version: "v0.4.0", Status: admin.Status{Listen: &admin.Listener{Bound: "172.18.0.1:8444", TLS: true}}}
	out := s2Doctor(t, true, errors.New("i/o timeout"), rpt, true)
	if !strings.Contains(out, "ok       listener: the process reports bound 172.18.0.1:8444 (TLS) over the admin socket (protocol 1, v0.4.0)") {
		t.Errorf("no process report:\n%s", out)
	}
	if strings.Contains(out, "warning") || strings.Contains(out, "nothing is listening") {
		t.Errorf("a filtered host dial was a warning in remote mode:\n%s", out)
	}
	if !strings.Contains(out, "the host dial to 172.18.0.1:8444 failed (") {
		t.Errorf("the dial is not labelled:\n%s", out)
	}
}

func TestS2DoctorWithoutAReportKeepsTheDialVerdict(t *testing.T) {
	out := s2Doctor(t, true, errors.New("connection refused"), nil, false)
	if !strings.Contains(out, "nothing is listening on 172.18.0.1:8444") {
		t.Errorf("no report: the dial verdict changed:\n%s", out)
	}
	legacy := &admin.Report{Protocol: 0}
	if out := s2Doctor(t, true, errors.New("connection refused"), legacy, false); !strings.Contains(out, "nothing is listening on 172.18.0.1:8444") {
		t.Errorf("a legacy report: the dial verdict changed:\n%s", out)
	}
}

func TestS2DoctorLocalKeepsTheDialVerdictBesideTheReport(t *testing.T) {
	rpt := &admin.Report{Protocol: 1, Version: "v0.4.0", Status: admin.Status{Listen: &admin.Listener{Bound: "127.0.0.1:8080"}}}
	var out bytes.Buffer
	rep := &report{out: &out}
	d := doctorDeps{dial: func(string, string, time.Duration) error { return errors.New("connection refused") }}
	reportListenerWithProcess(rep, "127.0.0.1:8080", false, rpt, d)
	// R985-FIX-1 (#986 A P3-3): the process has just answered on its admin socket, so the failed dial is "bound but does
	// not accept connections", the same verdict as `status`, never "nothing is listening ... not running"
	if !strings.Contains(out.String(), "the process reports bound 127.0.0.1:8080 (no TLS)") || !strings.Contains(out.String(), "does not accept connections there") || strings.Contains(out.String(), "not running") {
		t.Errorf("local mode keeps the dial and adds the report:\n%s", out.String())
	}
}
