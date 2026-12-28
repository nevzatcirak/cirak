package main

// ADR-042 M1.2 (D163): `cirak machine join <host> --code <code> --server-key <fingerprint> [--name <name>] [--dial <addr>] [--state-dir <dir>]`, the machine's half of pairing. It checks the fingerprint of the
// server's key and the server's signature BEFORE it sends anything derived from the code, then waits for the owner's last approval by name, and only then writes the identity (a private file in the state
// directory). The Bridge's half (the code, the approval) is the library's; its shell commands and its keys are M1.2b. Nothing here reads a configuration file.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/nevzatcirak/cirak/internal/machine"
)

// machineStateDir is where a machine's identity lives when --state-dir is not given: $XDG_STATE_HOME/cirak/machine, else $HOME/.local/state/cirak/machine.
func machineStateDir(env func(string) string) string {
	if x := env("XDG_STATE_HOME"); x != "" && filepath.IsAbs(x) {
		return filepath.Join(x, "cirak", "machine")
	}
	if h := env("HOME"); h != "" && filepath.IsAbs(h) {
		return filepath.Join(h, ".local", "state", "cirak", "machine")
	}
	return ""
}

// joinWords turn the closed errors of a join into what a person can act on.
var joinWords = map[error]string{
	machine.ErrBadJoinInput:        "the host, the code, the fingerprint or the name is not of its shape: copy the whole join line again",
	machine.ErrFingerprintMismatch: "the server's key is NOT the one in the join command. Nothing derived from the code was sent. Check the host name you dialed; do not go on",
	machine.ErrServerSignature:     "the server could not prove it is the server of the join command (a fake server or a relay). Nothing derived from the code was sent. Check the host name you dialed",
	machine.ErrJoinRefused:         "the server refused the join: the code is wrong, old, used or burned, or this address waited too long. Ask the owner for a new join line",
	machine.ErrNameTaken:           "a machine of that name exists or waits: use --name with another name",
	machine.ErrTooManyPending:      "the owner has too many machines waiting: ask the owner to approve or deny one",
	machine.ErrApprovalDenied:      "the owner did not approve this machine. If the owner is shown a waiting machine of this name now, it is not this one, and it must be refused",
	machine.ErrApprovalExpired:     "nobody approved this machine in time: ask the owner for a new join line",
	machine.ErrNotLoopback:         "this release joins over a loopback address only (an SSH tunnel to the server's loopback listener, with --dial)",
	machine.ErrAlreadyJoined:       "this state directory already holds a machine's identity: use another --state-dir, or remove that one",
	machine.ErrJoinedFile:          "the state directory cannot hold the identity: it must be a private directory of yours (mode 0700, no group or other write on it or above it); use another --state-dir",
}

func runMachine(args []string, env func(string) string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "join" {
		fmt.Fprintln(stderr, "usage: cirak machine join <host> --code <code> --server-key <fingerprint> [--name <name>] [--dial <loopback address>] [--state-dir <dir>]")
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runMachineJoin(ctx, args[1:], env, os.Stdin, stdout, stderr, nil)
}

// runMachineJoin is `cirak machine join`; dialFn is a test's way to a listener.
func runMachineJoin(ctx context.Context, args []string, env func(string) string, stdin io.Reader, stdout, stderr io.Writer, tweak func(*machine.JoinOptions)) int {
	fs := flag.NewFlagSet("machine join", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var code, fp, name, dial, dir string
	fs.StringVar(&code, "code", "", "the one-time join code; `-` reads it from standard input (so it is not in the process list or the shell history); without the flag the environment variable CIRAK_MACHINE_JOIN_CODE is read")
	fs.StringVar(&fp, "server-key", "", "the fingerprint of the server's key")
	fs.StringVar(&name, "name", "", "the name this machine asks for (default: the host's own name)")
	fs.StringVar(&dial, "dial", "", "where to connect when that is not the host (a loopback address: an SSH tunnel)")
	fs.StringVar(&dir, "state-dir", "", "where the identity is kept")
	// the host comes first, then the flags
	if len(args) == 0 || len(args[0]) == 0 || args[0][0] == '-' {
		fmt.Fprintln(stderr, "usage: cirak machine join <host> --code <code> --server-key <fingerprint> [--name <name>]")
		return 2
	}
	host := args[0]
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 0 {
		return 2
	}
	if code != "" && code != "-" {
		fmt.Fprintln(stderr, "machine join: warning: the code is on the command line, so the process list and the shell history show it; use --code - (typed or piped) or CIRAK_MACHINE_JOIN_CODE next time")
	}
	switch {
	case code == "-": // the code is on standard input: one line, not an argument of the command (review #2289 DQ, #2290 P2-1)
		line, err := readCodeLine(stdin)
		if err != nil {
			fmt.Fprintln(stderr, "machine join: no join code on standard input")
			return 2
		}
		code = line
	case code == "":
		code = strings.TrimSpace(env("CIRAK_MACHINE_JOIN_CODE"))
	}
	if name == "" {
		if h, err := os.Hostname(); err == nil {
			name = sanitizeMachineName(h)
		}
	}
	if dir == "" {
		dir = machineStateDir(env)
	}
	if dir == "" {
		fmt.Fprintln(stderr, "machine join: no state directory (set --state-dir)")
		return 2
	}
	// BEFORE the server is asked: an identity that could not be kept after the owner approved would leave an approved machine whose key nobody holds (reviews #2289 P3-2 and #2290 P3-2)
	_, statErr := os.Lstat(dir)
	made := errors.Is(statErr, os.ErrNotExist) // the preflight makes the directory: a join that then fails takes the empty directory away again
	if err := machine.PreflightJoined(dir); err != nil {
		w := joinWords[err]
		if w == "" {
			w = "the state directory cannot hold an identity"
		}
		fmt.Fprintln(stderr, "machine join: "+w)
		return 1
	}
	o := machine.JoinOptions{Host: host, Dial: dial, Code: code, Fingerprint: fp, Name: name, OnPending: func(n, kfp string) {
		fmt.Fprintf(stdout, "waiting for the owner to approve the machine %q: its key starts with %s (the owner compares it with the one they are shown, and approves that one)\n", n, machine.ShortFingerprint(kfp))
	}}
	if tweak != nil {
		tweak(&o)
	}
	j, err := machine.Join(ctx, o)
	if err != nil {
		if made {
			_ = os.Remove(dir) // only an empty directory goes
		}
		w := joinWords[err]
		if w == "" {
			var known bool
			for k, v := range joinWords {
				if errors.Is(err, k) {
					w, known = v, true
				}
			}
			if !known {
				w = "the join did not complete (" + err.Error() + ")"
			}
		}
		fmt.Fprintln(stderr, "machine join: "+w)
		return 1
	}
	if err := machine.SaveJoined(dir, j); err != nil {
		fmt.Fprintln(stderr, "machine join: the owner approved this machine but its identity could not be saved ("+err.Error()+"): ask the owner to revoke it, then join again")
		return 1
	}
	fmt.Fprintf(stdout, "joined as %q; the server's key %s is pinned; the identity is in %s\n", j.ID, j.Fingerprint, dir)
	return 0
}

// readCodeLine reads the first line of r, at most 128 bytes before its newline, and returns on that newline: a terminal gives no end of input, so it is never waited for (review #2301 P2-1). It reads one
// byte at a time, so nothing after the line is taken from the input. The pipe form (a line with no newline, then the end) works too.
func readCodeLine(r io.Reader) (string, error) {
	if r == nil {
		return "", io.EOF
	}
	var line []byte
	one := make([]byte, 1)
	for {
		n, err := r.Read(one)
		if n == 1 {
			if one[0] == '\n' {
				break
			}
			if len(line) >= 128 {
				return "", errors.New("code too long")
			}
			line = append(line, one[0])
		}
		if err != nil {
			break // the end of input ends the line
		}
	}
	code := strings.TrimSpace(string(line))
	if code == "" {
		return "", io.EOF
	}
	return code, nil
}

// sanitizeMachineName makes a host's own name into an id: lowercase letters, digits and -, a letter or digit first, at most 32.
func sanitizeMachineName(h string) string {
	out := make([]byte, 0, len(h))
	for _, c := range []byte(h) {
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
			out = append(out, c)
		case c >= 'A' && c <= 'Z':
			out = append(out, c+'a'-'A')
		case c == '-' || c == '.' || c == '_':
			out = append(out, '-')
		}
	}
	for len(out) > 0 && out[0] == '-' {
		out = out[1:]
	}
	if len(out) > 32 {
		out = out[:32]
	}
	return string(out)
}
