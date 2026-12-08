package main

import (
	"bytes"
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/nevzatcirak/cirak/internal/admin"
)

// R985-FIX-1 (#988, review #986 A): the peer's `bound` and `version` are socket-peer text. Only a re-rendered, zone-free
// address and a plain version word reach `status` and `doctor`; status and doctor agree in local mode; a port that differs
// from the configured one is not called "filtered"; the bind is wired to the admin status.

// hostileBounds are A's accepted probes plus control bytes, C1 controls and over-long values.
var hostileBounds = []string{
	"[::1%\x1bc]:80",
	"[::1%\u009b2J]:80",
	"[::1%\b\b\b\b\bevil]:80",
	"127.0.0.1%\x1bc:80",
	"[fe80::1%eth0]:80",
	"[::1%\x00]:80",
	"127.0.0.1:80\x1b[2J",
	"\x1b[2J127.0.0.1:80",
	"127.0.0.1:0",
	"127.0.0.1:65536",
	"[::1%" + strings.Repeat("a", 80) + "]:80",
	"[" + strings.Repeat("0:", 7) + "1%" + strings.Repeat("x", 40) + "]:8444",
	"127.0.0.1:8080\u202e",
	"localhost:80",
}

// printable reports whether s holds no control byte, no C1 control and no bidi/format rune beyond the newlines.
func printable(s string) bool {
	for _, r := range s {
		if r == '\n' {
			continue
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\uFFFD' {
			return false
		}
	}
	return true
}

func TestR985HostileBoundNeverReachesStatus(t *testing.T) {
	for _, b := range hostileBounds {
		for _, remote := range []bool{true, false} {
			out, _ := s2Status(t, remote, errors.New("i/o timeout"), boundReport(b, true))
			if !printable(out) || strings.Contains(out, "evil") || strings.Contains(out, "%") || strings.Contains(out, "reports bound") {
				t.Errorf("remote=%v bound %q reached status:\n%q", remote, b, out)
			}
		}
	}
}

func TestR985HostileBoundNeverReachesDoctor(t *testing.T) {
	for _, b := range hostileBounds {
		for _, remote := range []bool{true, false} {
			rpt := &admin.Report{Protocol: 1, Version: "v0.4.0", Status: admin.Status{Listen: &admin.Listener{Bound: b, TLS: true}}}
			out := s2Doctor(t, remote, errors.New("connection refused"), rpt, true)
			if !printable(out) || strings.Contains(out, "evil") || strings.Contains(out, "%") || strings.Contains(out, "reports bound") {
				t.Errorf("remote=%v bound %q reached doctor:\n%q", remote, b, out)
			}
		}
	}
}

func TestR985StatusAndDoctorPrintTheRerenderedAddress(t *testing.T) {
	// a non-canonical but valid spelling is printed as the parser renders it, never as the peer sent it
	out, _ := s2Status(t, true, errors.New("i/o timeout"), boundReport("[0:0:0:0:0:0:0:1]:8444", true))
	if !strings.Contains(out, "the process reports bound [::1]:8444") {
		t.Errorf("status did not print the re-rendered address:\n%s", out)
	}
	rpt := &admin.Report{Protocol: 1, Version: "v0.4.0", Status: admin.Status{Listen: &admin.Listener{Bound: "[0:0:0:0:0:0:0:1]:8444", TLS: true}}}
	if out := s2Doctor(t, true, errors.New("i/o timeout"), rpt, true); !strings.Contains(out, "reports bound [::1]:8444 (TLS)") {
		t.Errorf("doctor did not print the re-rendered address:\n%s", out)
	}
}

func TestR985HostileVersionIsNeverPrinted(t *testing.T) {
	for _, v := range []string{"\x1b]0;pwned\a", "v1\u009b2J", "v1\bX", "v 1", strings.Repeat("v", 65), "v1\u202e", ""} {
		rpt := &admin.Report{Protocol: 1, Version: v, Status: admin.Status{Listen: &admin.Listener{Bound: "172.18.0.1:8444", TLS: true}}}
		out := s2Doctor(t, true, errors.New("i/o timeout"), rpt, true)
		if !printable(out) || !strings.Contains(out, "(protocol 1, unknown version)") {
			t.Errorf("version %q:\n%q", v, out)
		}
	}
	rpt := &admin.Report{Protocol: 1, Version: "v0.4.0-rc.7+g1a2b", Status: admin.Status{Listen: &admin.Listener{Bound: "172.18.0.1:8444", TLS: true}}}
	if out := s2Doctor(t, true, errors.New("i/o timeout"), rpt, true); !strings.Contains(out, "(protocol 1, v0.4.0-rc.7+g1a2b)") {
		t.Errorf("a plain version was not printed:\n%s", out)
	}
}

func TestR985DoctorWarnsWhenTheReportAndTheSocketsDisagree(t *testing.T) {
	var out bytes.Buffer
	rep := &report{out: &out}
	d := doctorDeps{
		dial:       func(string, string, time.Duration) error { return errors.New("i/o timeout") },
		procListen: func(pid, port int) (bool, error) { return false, nil },
		unit:       &unitContext{svc: &unitService{Active: "active", MainPID: 4242}},
	}
	rpt := &admin.Report{Protocol: 1, Version: "v0.4.0", Status: admin.Status{Listen: &admin.Listener{Bound: "172.18.0.1:8444", TLS: true}}}
	reportListenerWithProcess(rep, "172.18.0.1:8444", true, rpt, d)
	if !strings.Contains(out.String(), "warning  listener: the host dial") || !strings.Contains(out.String(), "the report and the process's sockets disagree") || rep.warnings != 1 {
		t.Errorf("a report the process's sockets contradict is not a warning:\n%s", out.String())
	}
}

func TestR985LocalStatusAndDoctorAgreeWhenTheProcessReportsButTheDialFails(t *testing.T) {
	out, _ := s2Status(t, false, errors.New("connection refused"), boundReport("127.0.0.1:8080", false))
	if !strings.Contains(out, "listening: bound but not answering (the process reports bound 127.0.0.1:8080, no TLS; the dial to 127.0.0.1:8080 failed)") ||
		strings.Contains(out, "listening: yes") || strings.Contains(out, "listening: no") {
		t.Errorf("local status, report and failed dial:\n%s", out)
	}
	var buf bytes.Buffer
	rep := &report{out: &buf}
	d := doctorDeps{dial: func(string, string, time.Duration) error { return errors.New("connection refused") }}
	rpt := &admin.Report{Protocol: 1, Version: "v0.4.0", Status: admin.Status{Listen: &admin.Listener{Bound: "127.0.0.1:8080"}}}
	reportListenerWithProcess(rep, "127.0.0.1:8080", false, rpt, d)
	got := buf.String()
	if !strings.Contains(got, "warning  listener: the process reports bound 127.0.0.1:8080 (no TLS) but the dial to 127.0.0.1:8080 failed (") ||
		!strings.Contains(got, "it is running and bound but does not accept connections there") ||
		strings.Contains(got, "not running") || strings.Contains(got, "nothing is listening") {
		t.Errorf("local doctor, report and failed dial:\n%s", got)
	}
}

func TestR985RemotePortMismatchIsNotCalledFiltered(t *testing.T) {
	out, _ := s2Status(t, true, errors.New("i/o timeout"), boundReport("172.18.0.1:9000", true))
	if strings.Contains(out, "filtered") || !strings.Contains(out, "listening: yes (bound 172.18.0.1:9000, TLS, reported by the process; the config names port 8444: the config changed after the start, run `cirak restart` to apply it)") {
		t.Errorf("remote status, port mismatch:\n%s", out)
	}
	rpt := &admin.Report{Protocol: 1, Version: "v0.4.0", Status: admin.Status{Listen: &admin.Listener{Bound: "172.18.0.1:9000", TLS: true}}}
	got := s2Doctor(t, true, errors.New("i/o timeout"), rpt, true)
	if strings.Contains(got, "filtered") || !strings.Contains(got, "warning  listener: the process reports bound port 9000 but the config names port 8444 (the config changed after the start; run `cirak restart` to apply it)") {
		t.Errorf("remote doctor, port mismatch:\n%s", got)
	}
}

// TestR985MainRecordsTheBoundListenerInTheAdminStatus pins the wiring A's mutant removed: main passes
// adminServer.SetListen to bindBridge, so the admin status reports the listener the process bound.
func TestR985MainRecordsTheBoundListenerInTheAdminStatus(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	recorder := ""
	var bindArg ast.Expr
	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.AssignStmt:
			if len(x.Lhs) == 1 && len(x.Rhs) == 1 {
				if s, ok := x.Rhs[0].(*ast.SelectorExpr); ok && s.Sel.Name == "SetListen" {
					if r, ok := s.X.(*ast.Ident); ok && r.Name == "adminServer" {
						if id, ok := x.Lhs[0].(*ast.Ident); ok {
							recorder = id.Name
						}
					}
				}
			}
		case *ast.CallExpr:
			if id, ok := x.Fun.(*ast.Ident); ok && id.Name == "bindBridge" && len(x.Args) == 4 {
				bindArg = x.Args[2]
			}
		}
		return true
	})
	if recorder == "" {
		t.Fatal("main never assigns adminServer.SetListen: the admin status would never report the bound listener")
	}
	if id, ok := bindArg.(*ast.Ident); !ok || id.Name != recorder {
		t.Fatalf("bindBridge is not given %s (got %#v): the bound listener is never recorded", recorder, bindArg)
	}
}

// keep context imported for helpers shared with adr032s2_test.go
var _ = context.Background
