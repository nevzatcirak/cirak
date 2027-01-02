package releasecheck

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TEST-PORT (#3222): a port somebody took between the test's pick and the script's look is replaced once, and only for the script's refusal that names exactly it.
func TestAPortTakenBeforeTheScriptLooksIsReplacedAndTheRunGoesOn(t *testing.T) {
	f := newFI(t)
	first := f.port
	l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(first))
	if err != nil {
		t.Skip("the port was taken already: " + err.Error())
	}
	defer l.Close()
	code, out := f.run("y\n", args()...)
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if f.retries != 1 || f.port == first {
		t.Errorf("retries %d, port %d (first %d)", f.retries, f.port, first)
	}
}

// Another refusal, or a refusal naming another port, is the first run's: no blind retry.
func TestAnotherRefusalIsNeverRunAgain(t *testing.T) {
	if portTaken("STOPPED at the step: the daemon's user map", 4000) || portTaken("something listens on 127.0.0.1:4001 already (a proxy of yours?)", 4000) || portTaken("something listens on 127.0.0.1:40001 already (", 4000) {
		t.Error("portTaken accepts what is not the refusal for that port")
	}
	if !portTaken("x something listens on 127.0.0.1:4000 already (a proxy of yours?)", 4000) {
		t.Error("portTaken does not know the refusal")
	}
	g := newFI(t)
	if err := os.WriteFile(filepath.Join(g.bin, "uidmap"), []byte("0 1006 1\n1 100000 65536\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out := g.run("y\n", args()...); code == 0 || g.retries != 0 || !strings.Contains(out, "STOPPED at the step: the daemon's user map") {
		t.Errorf("another refusal is the first run's: exit %d, retries %d\n%s", code, g.retries, out)
	}
	f := newFI(t)
	l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(f.port))
	if err != nil {
		t.Skip("taken already")
	}
	defer l.Close()
	if code, _ := f.run("y\n", args("--console-port", strconv.Itoa(f.port))...); code == 0 || f.retries != 0 {
		t.Errorf("a port the test named is never replaced: exit %d, retries %d", code, f.retries)
	}
}
