package main

// D81: `cirak claude extensions show|approve <worker>` — the host CLI of the approved-extension set. It reads and writes files only; it is not reachable through MCP, the dashboard or the
// console, and it never starts Claude Code. `approve` shows the difference between the approved set and what the last refused worker start observed, and writes only after an explicit typed
// confirmation. Names only are ever printed.

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/claudewire"
)

const claudeExtensionsUsage = `usage: cirak claude extensions show <worker>
       cirak claude extensions approve <worker>

show     prints the approved set of one worker, the set its last refused start observed, and the difference.
approve  replaces the approved set by the observed one after you type the confirmation it asks for. Denied connectors are never approved.
`

type claudeExtDeps struct {
	env    func(string) string // the effective configuration
	sys    func(string) string // the process environment (XDG_STATE_HOME)
	home   string
	uid    int
	stdin  io.Reader
	stdout io.Writer
	stderr io.Writer
}

func runClaudeExtensions(args []string, d claudeExtDeps) int {
	if len(args) != 2 || (args[0] != "show" && args[0] != "approve") || !claudecode.ValidWorkerName(args[1]) {
		fmt.Fprint(d.stderr, claudeExtensionsUsage)
		return 2
	}
	account, mcpDeny, err := claudeWorkerExtensions(d.env)
	if err != nil {
		fmt.Fprintln(d.stderr, err)
		return 1
	}
	store := claudewire.ExtensionStore{Dir: filepath.Join(claudeStateBase(d.sys, d.home), "claude-worker-extensions"), UID: d.uid}
	worker := args[1]
	approved, found, err := store.Load(worker, false)
	if err != nil {
		fmt.Fprintf(d.stderr, "the approved set of %s is unusable (%v): fix or remove %s/%s.json, then run this again\n", worker, err, store.Dir, worker)
		return 1
	}
	observed, seen, err := store.Load(worker, true)
	if err != nil {
		fmt.Fprintf(d.stderr, "the observed list of %s is unusable (%v)\n", worker, err)
		return 1
	}
	pol := claudecode.ExtensionPolicy{Account: true, Deny: mcpDeny}
	var deniedObs, unsupported []string
	var okMCP []string
	for _, n := range observed.MCP {
		if pol.IsDenied(n) {
			deniedObs = append(deniedObs, n)
		} else {
			okMCP = append(okMCP, n)
		}
	}
	var builtinP, obsPlugins, appPlugins []string // the builtin plugins need no approval (live S4): listed apart, never new or gone
	for _, n := range observed.Plugins {
		if isBuiltinPluginName(n) {
			builtinP = append(builtinP, n)
		} else {
			obsPlugins = append(obsPlugins, n)
		}
	}
	for _, n := range approved.Plugins {
		if !isBuiltinPluginName(n) {
			appPlugins = append(appPlugins, n)
		}
	}
	newP, goneP := diffNames(appPlugins, obsPlugins)
	newM, goneM := diffNames(approved.MCP, okMCP)
	for _, l := range [][]string{observed.Plugins, observed.MCP} {
		for _, n := range l {
			if strings.Contains(n, "?") {
				unsupported = append(unsupported, n)
			}
		}
	}
	w := d.stdout
	fmt.Fprintf(w, "worker %s: account extensions %s\n", worker, onOff(account))
	if !found {
		fmt.Fprintf(w, "approved set: none recorded\n")
	} else {
		fmt.Fprintf(w, "approved set: %d plugin(s), %d MCP server(s)\n", len(approved.Plugins), len(approved.MCP))
	}
	if !seen {
		fmt.Fprintln(w, "observed: nothing (no refused start has been recorded; start a worker session first)")
	} else {
		fmt.Fprintf(w, "observed at the last refused start: %d plugin(s), %d MCP server(s)\n", len(observed.Plugins), len(observed.MCP))
		printNames(w, "  builtin plugin (no approval needed)", builtinP)
		printNames(w, "  new plugin", newP)
		printNames(w, "  new MCP server", newM)
		printNames(w, "  no longer present (plugin)", goneP)
		printNames(w, "  no longer present (MCP server)", goneM)
		printNames(w, "  denied, never approved", deniedObs)
		printNames(w, "  unsupported name, cannot be approved", unsupported)
	}
	if args[0] == "show" {
		return 0
	}
	if !account {
		fmt.Fprintln(d.stderr, "harness.claude.worker_account_extensions is off: there is nothing to approve")
		return 1
	}
	if !seen {
		fmt.Fprintln(d.stderr, "nothing to approve: no refused start has been recorded")
		return 1
	}
	if len(unsupported) > 0 {
		fmt.Fprintln(d.stderr, "refused: a name uses characters outside the supported set and cannot be approved")
		return 1
	}
	if len(newP)+len(newM)+len(goneP)+len(goneM) == 0 {
		fmt.Fprintln(w, "the approved set already equals the observed set (denied connectors excluded)")
		return 0
	}
	want := "approve " + worker
	fmt.Fprintf(w, "type %q to replace the approved set by the observed one: ", want)
	line, _ := bufio.NewReader(d.stdin).ReadString('\n')
	if strings.TrimSpace(line) != want {
		fmt.Fprintln(d.stderr, "not confirmed: nothing was written")
		return 1
	}
	if err := store.Save(worker, false, claudecode.ExtensionSet{Version: 1, Plugins: observed.Plugins, MCP: okMCP}); err != nil {
		fmt.Fprintf(d.stderr, "the approved set could not be written: %v\n", err)
		return 1
	}
	fmt.Fprintf(w, "approved: %d plugin(s), %d MCP server(s) for %s\n", len(observed.Plugins), len(okMCP), worker)
	return 0
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func printNames(w io.Writer, label string, names []string) {
	for _, n := range names {
		fmt.Fprintf(w, "%s: %s\n", label, n)
	}
}

// diffNames returns the names in obs that are not in have, and those in have that are not in obs.
func diffNames(have, obs []string) (added, removed []string) {
	h, o := map[string]bool{}, map[string]bool{}
	for _, n := range have {
		h[n] = true
	}
	for _, n := range obs {
		o[n] = true
		if !h[n] {
			added = append(added, n)
		}
	}
	for _, n := range have {
		if !o[n] {
			removed = append(removed, n)
		}
	}
	return added, removed
}

func productionClaudeExtensions(args []string, getenv func(string) string) int {
	flags := serveFlags{}
	l, err := loadEffective(flags, getenv, uint32(os.Geteuid()), processHome)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	home, err := processHome()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return runClaudeExtensions(args, claudeExtDeps{env: l.res.Get, sys: os.Getenv, home: home, uid: os.Geteuid(), stdin: os.Stdin, stdout: os.Stdout, stderr: os.Stderr})
}

// isBuiltinPluginName is one of the builtin plugins every start reports (claudecode.BuiltinBaseline): never "new", never a reason to approve.
func isBuiltinPluginName(n string) bool {
	for _, b := range claudecode.BuiltinBaseline {
		if n == b {
			return true
		}
	}
	return false
}
