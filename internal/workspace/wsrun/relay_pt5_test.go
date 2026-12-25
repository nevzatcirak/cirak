package wsrun

import (
	"bufio"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// ADR-038 A5 PT5 (task #1812): the relay reaches an application port of the one rule, or one of the Bridge's own two, and nothing else; it dials 127.0.0.1 first and [::1] only
// when that failed; `listening` prints the application ports something listens on.

type ruleRow struct {
	text string
	app  bool
}

// rule.txt is the one table of the port rule, shared with internal/workspace/portrule and internal/workspace/ports.
func ruleRows(t *testing.T) []ruleRow {
	t.Helper()
	f, err := os.Open("../portrule/testdata/rule.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []ruleRow
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		l := sc.Text()
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		i := strings.LastIndexByte(l, ' ')
		txt, err := strconv.Unquote(l[:i])
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, ruleRow{txt, l[i+1:] == "app"})
	}
	if len(out) < 30 {
		t.Fatalf("%d rows", len(out))
	}
	return out
}

func anyLoopback(a string) bool { return strings.HasPrefix(a, "127.0.0.1:") }

func TestTheRelayFollowsTheOneTableOfThePortRule(t *testing.T) {
	for _, row := range ruleRows(t) {
		own := row.text == "4096" || row.text == "8080" // the Bridge's own relays: refused as applications, kept as the closed list
		t.Run(strconv.Quote(row.text), func(t *testing.T) {
			ln := relayListener(t)
			go func() {
				if c, err := ln.Accept(); err == nil {
					c.Close()
				}
			}()
			d := &dialRec{target: ln.Addr().String(), allow: anyLoopback}
			r := startRelay(t, []string{"relay", row.text}, d, nil)
			c := r.wait(t, 10*time.Second)
			got := d.calls()
			if row.app || own {
				if c != 0 || len(got) != 1 || got[0] != "tcp 127.0.0.1:"+row.text {
					t.Errorf("exit %d, dialled %v: the relay must reach 127.0.0.1:%s", c, got, row.text)
				}
				return
			}
			if c != 125 || len(got) != 0 {
				t.Errorf("exit %d, dialled %v: the rule refuses %q", c, got, row.text)
			}
		})
	}
}

func TestTheRelayFallsBackToTheIPv6LoopbackOnlyWhenTheIPv4OneFails(t *testing.T) {
	ln := relayListener(t)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_, _ = c.Write([]byte("hello from ::1"))
	}()
	d := &dialRec{target: ln.Addr().String(), allow: func(a string) bool { return a == "[::1]:5173" }}
	r := startRelay(t, []string{"relay", "5173"}, d, nil)
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if b, _ := r.out.snapshot(); string(b) == "hello from ::1" {
			break
		}
		if time.Now().After(deadline) {
			b, _ := r.out.snapshot()
			t.Fatalf("stdout %q, dialled %v", b, d.calls())
		}
	}
	_ = r.in.Close()
	if c := r.wait(t, 10*time.Second); c != 0 {
		t.Errorf("exit %d", c)
	}
	if got := d.calls(); len(got) != 2 || got[0] != "tcp 127.0.0.1:5173" || got[1] != "tcp [::1]:5173" {
		t.Errorf("dialled %v, want 127.0.0.1 then [::1]", got)
	}

	// both fail: the one fixed line, no address, exit 1
	d = &dialRec{}
	r = startRelay(t, []string{"relay", "5173"}, d, nil)
	if c := r.wait(t, 10*time.Second); c != 1 {
		t.Errorf("exit %d", c)
	}
	e, _ := r.errb.snapshot()
	if string(e) != "cirak-ws-run: relay: cannot reach the port\n" {
		t.Errorf("stderr %q", e)
	}
	if got := d.calls(); len(got) != 2 {
		t.Errorf("dialled %v", got)
	}
}

func TestTheRelayDoesNotAskTheIPv6LoopbackWhenTheIPv4OneAnswers(t *testing.T) {
	ln := relayListener(t)
	go func() {
		if c, err := ln.Accept(); err == nil {
			c.Close()
		}
	}()
	d := &dialRec{target: ln.Addr().String(), allow: func(string) bool { return true }}
	r := startRelay(t, []string{"relay", "3000"}, d, nil)
	if c := r.wait(t, 10*time.Second); c != 0 {
		t.Errorf("exit %d", c)
	}
	if got := d.calls(); len(got) != 1 || got[0] != "tcp 127.0.0.1:3000" {
		t.Errorf("dialled %v", got)
	}
}

const tcpHeader = "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n"

func tcpRow(local, st string) string {
	return "   0: " + local + " 00000000:0000 " + st + " 00000000:00000000 00:00000000 00000000  1000        0 12345 1 0000000000000000 100 0 0 10 0\n"
}

func writeTable(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func runListening(t *testing.T, argv []string, tables []string) (int, string, string) {
	t.Helper()
	var out, errb strings.Builder
	c := Run(argv, Options{Stdout: &out, Stderr: &errb, ProcNet: tables, Env: []string{"CANARY=ENVSECRET"}})
	return c, out.String(), errb.String()
}

func TestListeningPrintsTheApplicationPortsInListenStateAndNothingElse(t *testing.T) {
	d := t.TempDir()
	v4 := writeTable(t, d, "tcp", tcpHeader+
		tcpRow("00000000:0BB8", "0A")+ // 0.0.0.0:3000 listening
		tcpRow("0100007F:1435", "0A")+ // 127.0.0.1:5173 listening
		tcpRow("0100007F:1000", "0A")+ // 4096: OpenCode, refused
		tcpRow("0100007F:1F90", "0A")+ // 8080: code-server, refused
		tcpRow("00000000:0016", "0A")+ // 22: privileged
		tcpRow("0100007F:0BB9", "01")+ // 3001 established, not listening
		tcpRow("0100007F:FA0", "0A")+ // three hex digits (4000): not the kernel's shape
		tcpRow("0100007F:ZZZZ", "0A")+ // not hex
		"garbage line\n")
	v6 := writeTable(t, d, "tcp6", tcpHeader+
		tcpRow("00000000000000000000000001000000:0BB8", "0A")+ // ::1:3000, again
		tcpRow("00000000000000000000000000000000:2328", "0A")) // :::9000
	c, out, e := runListening(t, []string{"listening"}, []string{v4, v6})
	if c != 0 || out != "3000\n5173\n9000\n" || e != "" {
		t.Errorf("exit %d stdout %q stderr %q", c, out, e)
	}
}

func TestListeningPrintsAtMost32PortsInOrder(t *testing.T) {
	d := t.TempDir()
	var b strings.Builder
	b.WriteString(tcpHeader)
	for p := 20000 + 39; p >= 20000; p-- {
		b.WriteString(tcpRow("00000000:"+strings.ToUpper(strconv.FormatInt(int64(p), 16)), "0A"))
	}
	c, out, _ := runListening(t, []string{"listening"}, []string{writeTable(t, d, "tcp", b.String())})
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if c != 0 || len(lines) != MaxListening || lines[0] != "20000" || lines[31] != "20031" {
		t.Errorf("exit %d, %d lines: %q", c, len(lines), out)
	}
}

func TestListeningRefusesAnArgumentAndSaysOneLineWhenNoTableCanBeRead(t *testing.T) {
	d := t.TempDir()
	good := writeTable(t, d, "tcp", tcpHeader+tcpRow("00000000:0BB8", "0A"))
	for _, argv := range [][]string{{"listening", "x"}, {"listening", "--all"}, {"Listening"}, {"listening", ""}} {
		c, out, e := runListening(t, argv, []string{good})
		if c != 125 || out != "" || !strings.Contains(e, "refused command line") {
			t.Errorf("%q: exit %d stdout %q stderr %q", argv, c, out, e)
		}
	}
	noHeader := writeTable(t, d, "bad", tcpRow("00000000:0BB8", "0A"))
	c, out, e := runListening(t, []string{"listening"}, []string{filepath.Join(d, "missing"), noHeader})
	if c != 1 || out != "" || e != "cirak-ws-run: listening: cannot read the socket table\n" {
		t.Errorf("exit %d stdout %q stderr %q", c, out, e)
	}
	// one table readable is enough; an empty answer is not an error
	empty := writeTable(t, d, "empty", tcpHeader)
	if c, out, _ := runListening(t, []string{"listening"}, []string{filepath.Join(d, "missing"), empty}); c != 0 || out != "" {
		t.Errorf("exit %d stdout %q", c, out)
	}
	if c, out, _ := runListening(t, []string{"listening"}, []string{filepath.Join(d, "missing"), good}); c != 0 || out != "3000\n" {
		t.Errorf("exit %d stdout %q", c, out)
	}
}

func TestTheWrapperSaysItIsTheOneThatRelaysApplicationPorts(t *testing.T) {
	var out strings.Builder
	if c := Run([]string{"version"}, Options{Stdout: &out}); c != 0 || out.String() != "cirak-ws-run 2\n" {
		t.Errorf("exit %d %q", c, out.String())
	}
	if len(ProcNetTables) != 2 || ProcNetTables[0] != "/proc/net/tcp" || ProcNetTables[1] != "/proc/net/tcp6" {
		t.Errorf("%v", ProcNetTables)
	}
}
