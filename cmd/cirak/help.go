package main

import (
	"fmt"
	"io"
	"strings"
)

// ADR-029 S5 (section 2 E): the one list of commands. `cirak help`, `cirak --help` and `cirak -h` print it. A test
// compares it with what main dispatches and with the commands QUICKSTART uses, so a command cannot be added to one
// place and forgotten in another.

type commandInfo struct {
	name    string // the first word
	args    string // the rest of the usage line (a subcommand and its shape)
	summary string
}

var commandHelp = []commandInfo{
	{"init", "", "interactive setup: finds OpenCode, writes and checks the config and the token file"},
	{"start", "", "start Cirak as a user service (systemd --user, a LaunchAgent, or the foreground)"},
	{"stop", "", "stop the user service (refused while an execution is in flight; --force)"},
	{"restart", "", "apply the config on disk to the running service: stop (through the in-flight guard) then start; --force overrides the guard"},
	{"status", "", "one screen: running or not, config, mode, token expiry, executions in flight"},
	{"doctor", "", "diagnose a setup: the single troubleshooting entry point (--smoke runs one real call)"},
	{"connect", "[--tunnel cloudflared]", "print the connector values for Claude Chat; --tunnel starts an EXPERIMENTAL Cloudflare quick tunnel (a third party sees the traffic)"},
	{"token", "rotate [--valid-for 168h]", "write a fresh token to a new file and point the config at it; --valid-for sets its lifetime (within limits.token_max_lifetime, at most 720h)"},
	{"oauth", "client|list|revoke|unlock --store F --owner N | pair", "EXPERIMENTAL, off by default (auth.mode bearer stays the default). The OAuth grant store (ADR-039 S1): register a client, list or revoke grants, clear the /authorize lockout; pair lists the waiting authorization requests of the running Bridge and prints one pairing code"},
	{"publish", "forget <project> <workspace> <agent>", "forget one branch the Bridge published (ADR-022 A3): it stops calling that workspace and agent's branch its own; the branch on GitHub is not touched; run it when nothing is being published"},
	{"upgrade", "", "download and verify the signed release (cosign bundle over checksums.txt) and replace the running binary; --channel stable|rc picks the latest release or the newest published rc; --if-idle skips instead of forcing; --insecure-checksum-only for sha256 only"},
	{"autoupdate", "on [--channel stable|rc] | off | status", "opt-in: a daily timer runs the verified upgrade on a channel, only when nothing is in flight, and rolls back on a failed start (systemd user timer or launchd agent)"},
	{"uninstall", "", "remove the user service file Cirak wrote (--purge: also its own config, token and state)"},
	{"config", "check | import", "check the configuration a start would use; import a unit's environment"},
	{"admin", "release-guard", "operator-only release of a session guard over the admin socket"},
	{"claude", "extensions show|approve <worker>", "the approved plugins and connectors of a Claude worker (D81): show the diff, approve after a typed confirmation; host CLI only"},
	{"worker", "add <worker> --repo <owner/repo> | remove <worker>", "set up one Claude worker in one command (D85): clone, private directories, git identity, config, guided logins, worker checks, restart; remove takes it out of the config"},
	{"console", "serve | install-extension (--vsix FILE | --check | --print-settings)", "serve: run the ADR-031 remote console gate (TLS, shared secret, identity pair) in front of the dashboard socket; install-extension: install the pinned Cirak attach extension into code-server, check it, or print its settings.json keys"},
	{"workspace", "apps build --out DIR (--claude FILE | --without-claude) [--opencode FILE] (--from-release TAG | --archive FILE --checksums FILE) | apps pin DIR | cache clear WS_ID --ticket ID | delete WS_ID --ticket ID [--yes]", "make the apps volume's directory of a Docker workspace (cirak-ws-run and cirak-ws-agent from a verified release, your own Claude Code binary) and print its apps.volume pin, reading no configuration and contacting no daemon; or empty one stopped workspace's download cache through the Bridge's admin socket (as the service user, audited with the ticket)"},
	{"machine", "join HOST --code CODE|- --server-key FINGERPRINT [--name N] [--dial ADDR] [--state-dir DIR] | code | pending | approve NAME FINGERPRINT | deny NAME | revoke NAME | cancel [--socket PATH]", "EXPERIMENTAL, off by default (no machines.* key is set). ADR-042 M1.2/M1.2b: pair this computer with a server (join: checks the server's key fingerprint and signature first, loopback only in this release); on the Bridge, through machines.pair_socket: make a join code, list the machines that wait, approve one by name and key, refuse, remove, end the live codes."},
	{"docker-filter", "--listen SOCKET --upstream SOCKET --state-dir DIR [--apps-dir DIR]", "Part of the main way, Cirak in a container (ADR-038 A17): the one process that holds the Docker daemon's socket when Cirak runs in a container; it forwards only the calls the Docker provider makes, with closed bodies and every bind source under the state directory"},
	{"container-init", "--config FILE --token-file FILE --tls-cert FILE --tls-key FILE --lock-dir DIR --listen IP:PORT --public-origin URL --principal NAME", "Part of the main way, Cirak in a container (ADR-038 A17): the first start of Cirak in a container: writes the configuration, a connector token (0600, never printed) and a certificate for the private address, once; starts nothing"},
	{"clone-credential", "--dir DIR --orgs A,B get", "git's credential helper for the key for reading private projects (CLONE-KEY): answers git over stdin and stdout, only for an allowed organisation on github.com; it is not run by hand"},
	{"project-credential", "--dir DIR --project NAME --repo ORG/REPO get", "git's credential helper for one project's own publishing key (PROJECT-KEY): answers only for that one repository on github.com while the key is usable; it is not run by hand"},
	{"container-health", "--addr IP:PORT --cert FILE", "Part of the main way, Cirak in a container (ADR-038 A17): the container's health check: a TLS handshake with the certificate container-init made, pinned; sends no request"},
	{"node", "code | password reset", "EXPERIMENTAL, off by default (server.role is main). For a computer that runs Cirak as a node (server.role: node): print the setup code of its page, or delete its password, end its sessions and make a new code (files only, the same user)"},
	{"version", "", "print the version"},
	{"serve", "", "run Cirak in the foreground (the default when no command is given, except on a terminal: there a bare cirak prints this help); a second start of the same configuration refuses and changes nothing"},
	{"help", "", "print this list"},
}

func usageLine(c commandInfo) string {
	if c.args == "" {
		return "cirak " + c.name
	}
	return "cirak " + c.name + " " + c.args
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, "usage: <command> [flags]   (every command also answers --help)")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Commands:")
	width := 0
	for _, c := range commandHelp {
		if n := len(usageLine(c)); n > width {
			width = n
		}
	}
	for _, c := range commandHelp {
		fmt.Fprintf(w, "  %-*s  %s\n", width, usageLine(c), c.summary)
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, strings.TrimSpace(`
The manual first-run steps are in docs/QUICKSTART.md; ADR-029 describes the setup commands.`))
}

// bareOnTerminal is a bare `cirak` (no argument at all) with a terminal on standard input or standard output: a person who typed it to see what it is
// (FIX-SECOND-SERVE, incident #2315: it started a second Bridge beside the running one). It prints the help and a note and starts nothing. The service units
// (the package's and the user unit `cirak start` writes) start the bare command with no terminal, so they go on serving; `cirak serve` serves on a terminal.
func bareOnTerminal(args []string, stdinTTY, stdoutTTY bool, w io.Writer) bool {
	if len(args) != 0 || !stdinTTY && !stdoutTTY {
		return false
	}
	printUsage(w)
	fmt.Fprintln(w)
	fmt.Fprintln(w, "A bare cirak on a terminal starts nothing. To run the Bridge in the foreground: cirak serve. As a service: cirak start (and cirak status).")
	return true
}

// topLevelHelp prints the command list for `help`, `--help` and `-h` given alone, and reports whether it did. A
// command's own help (`serve --help`, `init --help`) is never taken over.
func topLevelHelp(args []string, w io.Writer) bool {
	if len(args) == 1 && (args[0] == "help" || args[0] == "--help" || args[0] == "-h") {
		printUsage(w)
		return true
	}
	return false
}
