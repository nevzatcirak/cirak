package main

// ADR-042 M1.2b (task #2300): the owner's shell commands of pairing, `cirak machine code|pending|approve|deny|revoke|cancel`. Each is one call to the pair socket (machines.pair_socket) and prints what the
// socket answered. `approve` names the machine AND its key (D164): the person gives the fingerprint they were shown by `pending` (the 12 digits the machine printed, or all of it), and the call
// carries the whole fingerprint of the entry that matches; a name whose key is not the one given is refused. Nothing here reads a credential.

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/machine"
)

const machineOwnerUsage = `usage: cirak machine <command> [--socket <path>] [--config <file>]
  code                          make a one-time join code and print the join command for the machine
  pending                       list the machines that proved a code and wait: name and key
  approve <name> <fingerprint>  approve the waiting machine whose key starts like this (12 hex digits, or the whole fingerprint)
  deny <name>                   refuse a waiting machine
  revoke <name>                 remove a machine that was approved
  cancel                        end every live join code
  join <host> --code ...        (on the machine) join this Bridge
`

var shortFpRE = regexp.MustCompile(`^[0-9a-f]{12}$`)

// machinePairWords turn the closed words of the socket into what a person can act on.
var machinePairWords = map[string]string{
	"machines_too_many_codes":      "four join codes are live already: use one, or run `cirak machine cancel`",
	"machines_no_pending_machine":  "no waiting machine of that name (it may have expired, or been approved or refused): run `cirak machine pending`",
	"machines_no_machine":          "no such machine in the registry",
	"machines_approve_key_differs": "the key of that machine is NOT the one you gave: nothing was approved. Run `cirak machine pending` and compare again",
	"machines_registry_full":       "the registry holds sixteen machines: revoke one first",
	"machines_name_taken":          "a machine of that name is in the registry already",
	"machines_pairing_registry":    "pairing is not switched on in this Bridge",
	"pair_bad_request":             "the Bridge refused the request as malformed",
	"pair_failed":                  "the Bridge could not do it (see its log)",
}

// pairCaller is the call to the socket (a test's fake, or callPairSocket on a path).
type pairCaller func(ctx context.Context, req pairReq) (pairResp, error)

// runMachineOwner runs one of the owner's commands.
func runMachineOwner(ctx context.Context, sub string, args []string, call pairCaller, stdout, stderr io.Writer) int {
	rest := args
	need := map[string]int{pairOpCode: 0, pairOpPending: 0, pairOpCancel: 0, pairOpDeny: 1, pairOpRevoke: 1, pairOpApprove: 2}
	n, ok := need[sub]
	if !ok || len(rest) != n {
		fmt.Fprint(stderr, machineOwnerUsage)
		return 2
	}
	fail := func(resp pairResp, err error) bool {
		switch {
		case err != nil:
			fmt.Fprintf(stderr, "machine %s: %v\n", sub, err)
		case !resp.OK:
			w := machinePairWords[resp.Error]
			if w == "" {
				w = "refused (" + resp.Error + ")"
			}
			fmt.Fprintf(stderr, "machine %s: %s\n", sub, w)
		default:
			return false
		}
		return true
	}
	switch sub {
	case pairOpCode:
		resp, err := call(ctx, pairReq{Op: pairOpCode})
		if fail(resp, err) {
			return 1
		}
		fmt.Fprintf(stdout, "join code (shown once, good until %s): %s\n", resp.Expires, resp.Code)
		fmt.Fprintf(stdout, "on the machine, type the code when it is asked for:\n  cirak machine join %s --server-key %s --code -\n", resp.Host, resp.ServerKey)
		fmt.Fprintln(stdout, "then compare the key the machine prints with `cirak machine pending`, and approve it there.")
	case pairOpPending:
		resp, err := call(ctx, pairReq{Op: pairOpPending})
		if fail(resp, err) {
			return 1
		}
		if len(resp.Waiting) == 0 {
			fmt.Fprintln(stdout, "no machine is waiting")
			return 0
		}
		for _, w := range resp.Waiting {
			fmt.Fprintf(stdout, "%s\t%s\t%s\tuntil %s\n", w.Name, w.Short, w.Fingerprint, w.Expires)
		}
	case pairOpApprove:
		name, given := rest[0], strings.ToLower(rest[1])
		if !machine.ValidMachineID(name) || !(shortFpRE.MatchString(given) || machine.ValidFingerprint(given)) {
			fmt.Fprintln(stderr, "machine approve: the name or the fingerprint is not of its shape (12 hex digits, or sha256: and 64)")
			return 2
		}
		list, err := call(ctx, pairReq{Op: pairOpPending})
		if fail(list, err) {
			return 1
		}
		var full string
		for _, w := range list.Waiting {
			if w.Name == name && (w.Short == given || machine.FingerprintEqual(w.Fingerprint, given)) {
				if full != "" && full != w.Fingerprint {
					fmt.Fprintln(stderr, "machine approve: more than one waiting key starts like that: give the whole fingerprint")
					return 1
				}
				full = w.Fingerprint
			}
		}
		if full == "" {
			fmt.Fprintf(stderr, "machine approve: %s\n", machinePairWords["machines_approve_key_differs"])
			return 1
		}
		resp, err := call(ctx, pairReq{Op: pairOpApprove, Name: name, Fingerprint: full})
		if fail(resp, err) {
			return 1
		}
		fmt.Fprintf(stdout, "approved %s (key %s)\n", name, machine.ShortFingerprint(full))
	case pairOpDeny, pairOpRevoke:
		resp, err := call(ctx, pairReq{Op: sub, Name: rest[0]})
		if fail(resp, err) {
			return 1
		}
		fmt.Fprintf(stdout, "%s: %s\n", map[string]string{pairOpDeny: "refused", pairOpRevoke: "removed"}[sub], rest[0])
	case pairOpCancel:
		resp, err := call(ctx, pairReq{Op: pairOpCancel})
		if fail(resp, err) {
			return 1
		}
		fmt.Fprintf(stdout, "ended %d live join code(s)\n", resp.Count)
	}
	return 0
}

// runMachineOwnerCLI parses --socket and --config, finds the socket and runs the command against it.
func runMachineOwnerCLI(ctx context.Context, sub string, args []string, env func(string) string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("machine "+sub, flag.ContinueOnError)
	fs.SetOutput(stderr)
	sock := fs.String("socket", "", "the pair socket (default: CIRAK_MACHINES_PAIR_SOCKET, then machines.pair_socket of the configuration)")
	cfgPath := fs.String("config", "", "path of the config file (it must exist)")
	// the positional arguments come first, then the flags, as `join` does
	var pos []string
	for len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		pos, args = append(pos, args[0]), args[1:]
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 { // a flag before the words (FIX-2308, #2321 P3-3): the usage, never a silent exit
		fmt.Fprint(stderr, machineOwnerUsage)
		return 2
	}
	path := *sock
	if path == "" {
		path = env(envMachinesPairSocket)
	}
	if path == "" {
		l, err := loadEffective(serveFlags{config: *cfgPath}, env, uint32(os.Geteuid()), processHome)
		if err != nil { // FIX-2308 (#2321 P3-3): a configuration that cannot be read is said, not taken for "no socket"
			fmt.Fprintf(stderr, "machine %s: the configuration cannot be read: %v\n", sub, err)
			return 1
		}
		path = l.res.Get(envMachinesPairSocket)
	}
	if path == "" {
		fmt.Fprintln(stderr, "machine "+sub+": no pair socket: set machines.pair_socket, or give --socket")
		return 2
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return runMachineOwner(cctx, sub, pos, func(c context.Context, r pairReq) (pairResp, error) { return callPairSocket(c, path, r) }, stdout, stderr)
}
