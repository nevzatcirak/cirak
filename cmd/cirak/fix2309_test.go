package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/machine"
)

// FIX-2285-2 (task #2309).

// #2301 B P2-1: `--code -` returns on the first line; a terminal gives no end of input.
func TestTheCodeLineIsReadUpToTheFirstNewlineWithoutWaitingForTheEndOfInput(t *testing.T) {
	pr, pw := io.Pipe() // written, never closed
	defer pw.Close()
	go func() { _, _ = pw.Write([]byte("ABCDEFG\n")) }()
	type res struct {
		s   string
		err error
	}
	ch := make(chan res, 1)
	go func() { s, err := readCodeLine(pr); ch <- res{s, err} }()
	select {
	case r := <-ch:
		if r.err != nil || r.s != "ABCDEFG" {
			t.Fatalf("%q %v", r.s, r.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("readCodeLine waits for the end of input")
	}
}

func TestTheCodeLineBoundsEmptyLinesAndTheFirstLineOnly(t *testing.T) {
	c128 := strings.Repeat("A", 128)
	for name, tc := range map[string]struct {
		in   string
		want string
		fail bool
		rest string
	}{
		"the pipe form: no newline, then the end": {in: "CODE", want: "CODE"},
		"a newline ends it":                       {in: "CODE\n", want: "CODE"},
		"crlf":                                    {in: "CODE\r\n", want: "CODE"},
		"128 bytes and a newline":                 {in: c128 + "\n", want: c128},
		"129 bytes and a newline":                 {in: c128 + "A\n", fail: true},
		"more than 128 bytes with no newline":     {in: c128 + "AAAA", fail: true},
		"an empty line":                           {in: "\nCODE\n", fail: true},
		"nothing":                                 {in: "", fail: true},
		"blanks only":                             {in: "   \n", fail: true},
		"only the first line":                     {in: "ONE\nTWO\n", want: "ONE", rest: "TWO\n"},
	} {
		r := strings.NewReader(tc.in)
		got, err := readCodeLine(r)
		if (err != nil) != tc.fail || got != tc.want {
			t.Errorf("%s: %q %v", name, got, err)
		}
		if tc.rest != "" {
			b, _ := io.ReadAll(r)
			if string(b) != tc.rest {
				t.Errorf("%s: it read past the first line: %q is left", name, b)
			}
		}
	}
	if _, err := readCodeLine(nil); err == nil {
		t.Error("a nil input gave a code")
	}
}

// the whole command: the code is typed with a newline and the input stays open.
func TestJoinWithACodeOnAnOpenTerminalReturnsAfterTheLine(t *testing.T) {
	pr, pw := io.Pipe()
	defer pw.Close()
	go func() { _, _ = pw.Write([]byte("NOTACODE\n")) }()
	done := make(chan int, 1)
	var out, errb lockedBuf
	go func() {
		done <- runMachineJoin(context.Background(), []string{"nodes.test", "--code", "-", "--server-key", "sha256:" + strings.Repeat("ab", 32), "--name", "laptop", "--state-dir", fix2309Dir(t) + "/s"}, noEnv, pr, &out, &errb, nil)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the join waits for the end of input")
	}
}

// #2302 P3-C: a code in argv is still accepted and the person is warned that the process list shows it; the stdin and environment forms are not warned.
func TestACodeInTheArgumentsIsWarnedAboutAndStillTaken(t *testing.T) {
	var got string
	tweak := func(o *machine.JoinOptions) { got = o.Code; o.Dial = "127.0.0.1:1" } // nothing listens: the join fails fast, after the code is read
	fp := "sha256:" + strings.Repeat("ab", 32)
	run := func(args []string, env func(string) string, in io.Reader) string {
		var out, errb bytes.Buffer
		got = ""
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		runMachineJoin(ctx, append([]string{"nodes.test", "--server-key", fp, "--name", "laptop", "--state-dir", fix2309Dir(t) + "/s"}, args...), env, in, &out, &errb, tweak)
		return errb.String()
	}
	if e := run([]string{"--code", "SECRETCODE"}, noEnv, nil); !strings.Contains(e, "process list") || got != "SECRETCODE" || strings.Contains(e, "SECRETCODE") {
		t.Errorf("argv: warning=%q code=%q", e, got)
	}
	if e := run([]string{"--code", "-"}, noEnv, strings.NewReader("FROMSTDIN\n")); strings.Contains(e, "process list") || got != "FROMSTDIN" {
		t.Errorf("stdin: %q %q", e, got)
	}
	if e := run(nil, machinesEnv(map[string]string{"CIRAK_MACHINE_JOIN_CODE": "FROMENV"}), nil); strings.Contains(e, "process list") || got != "FROMENV" {
		t.Errorf("env: %q %q", e, got)
	}
}

// #2301 P3-2: when the owner refuses, the machine says that a waiting machine of its name that the owner is shown now is not this one.
func TestTheRefusalSentenceSaysAWaitingMachineOfThisNameIsNotThisOne(t *testing.T) {
	w := joinWords[machine.ErrApprovalDenied]
	for _, want := range []string{"not this one", "refuse"} {
		if !strings.Contains(w, want) {
			t.Errorf("the sentence lacks %q: %q", want, w)
		}
	}
}

func fix2309Dir(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	if err := os.Chmod(d, 0o700); err != nil {
		t.Fatal(err)
	}
	return d
}
