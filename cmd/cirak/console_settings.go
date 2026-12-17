package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os/exec"
	"path/filepath"
	"regexp"

	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/dashboard"
)

// Task #1185 (and task #1201: consoleSocket): `cirak console install-extension --print-settings [--config path]` prints the code-server settings.json keys of the attach extension (ADR-037)
// from the effective configuration, as one JSON object on stdout. It reads no secret: the OpenCode password is printed as its file path only, and an inline
// password, an unresolved systemd credential, a URL with userinfo or a URL that is not loopback is never printed. Every key it cannot print is a note on
// stderr (a key name and a reason, never a value or a path), and the exit is 1 when a key an OpenCode attach needs is missing. It runs no command and writes
// nothing.

var settingsUsername = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// loopbackOrigin is the extension's normalizeLoopbackUrl rule (extension/cirak-attach/src/core.ts): http(s), a loopback host, no userinfo, path, query or
// fragment. It returns the origin, or "" when the URL does not qualify.
func loopbackOrigin(raw string) string {
	if raw == "" || len(raw) > 256 {
		return ""
	}
	for i := 0; i < len(raw); i++ {
		if c := raw[i]; c <= 0x20 || c >= 0x7f {
			return ""
		}
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
		(u.Path != "" && u.Path != "/") {
		return ""
	}
	switch u.Hostname() {
	case "127.0.0.1", "localhost", "::1":
	default:
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func cleanAbs(p string) bool {
	return p != "" && filepath.IsAbs(p) && filepath.Clean(p) == p && p != "/"
}

func printAttachSettings(cfgPath string, d consoleDeps) int {
	loaded, err := loadEffective(serveFlags{config: cfgPath}, d.env, d.uid, d.home)
	if err != nil {
		fmt.Fprintf(d.stderr, "cirak console: %v\n", err)
		return 1
	}
	get := loaded.res.Get
	out := map[string]string{}
	missing := false
	note := func(key, why string, required bool) {
		fmt.Fprintf(d.stderr, "cirak console: note: %s is not printed: %s\n", key, why)
		if required {
			missing = true
		}
	}

	// the console the extension reads GET /api/state from, exactly one of two keys (the dashboard serves one of the two, never both): consoleUrl from the
	// dashboard's loopback HTTP address, or consoleSocket from the dashboard's Unix socket (task #1201, D72 item 2: ADR-037 DESIGN-QUESTION 2 option (a); the
	// extension checks the socket like the Bridge makes it: code-server's user, 0600, in a 0700 directory of that user)
	dash, derr := dashboard.ConfigFromEnv(get)
	switch {
	case derr == nil && dash.Addr != "":
		host, port, err := net.SplitHostPort(dash.Addr)
		if err != nil {
			note("cirakAttach.consoleUrl", "dashboard.addr is not host:port", true)
			break
		}
		out["cirakAttach.consoleUrl"] = "http://" + net.JoinHostPort(host, port)
	case derr == nil && dash.Socket != "" && cleanAbs(dash.Socket):
		out["cirakAttach.consoleSocket"] = dash.Socket
	case derr == nil && dash.Socket != "":
		note("cirakAttach.consoleSocket", "dashboard.socket is not an absolute clean path", true)
	case derr != nil:
		// the dashboard's own configuration does not load (both dashboard.addr and dashboard.socket set, an address that is not a loopback host:port, a bad label): the note names
		// the keys and never a value (review #1189 F3)
		note("cirakAttach.consoleUrl", "the dashboard configuration is not valid (dashboard.addr must be 127.0.0.1 or [::1] with a port, and dashboard.addr and dashboard.socket are never both set)", true)
	default:
		note("cirakAttach.consoleSocket or cirakAttach.consoleUrl", "no dashboard address is configured (dashboard.addr) and no dashboard socket (dashboard.socket)", true)
	}

	// OpenCode
	if p, err := lookPathOf(d, "opencode"); err == nil && cleanAbs(p) {
		out["cirakAttach.opencodeBinary"] = p
	} else {
		note("cirakAttach.opencodeBinary", "no opencode client was found on PATH; set the absolute path by hand", true)
	}
	ocURL := get("OPENCODE_URL")
	if ocURL == "" {
		ocURL = "http://127.0.0.1:4096" // the schema's default for harness.opencode.url
	}
	if o := loopbackOrigin(ocURL); o != "" {
		out["cirakAttach.opencodeUrl"] = o
	} else {
		note("cirakAttach.opencodeUrl", "harness.opencode.url is not a plain loopback URL (http(s), 127.0.0.1, localhost or [::1], no userinfo, path or query)", true)
	}
	if u := get("OPENCODE_SERVER_USERNAME"); u != "" && u != "opencode" {
		if settingsUsername.MatchString(u) {
			out["cirakAttach.opencodeUsername"] = u
		} else {
			note("cirakAttach.opencodeUsername", "harness.opencode.username has an unusual shape", true)
		}
	}
	unresolvedCred := false
	for _, k := range loaded.res.SortedUnresolved() {
		if k == "harness.opencode.password_credential" {
			unresolvedCred = true
		}
	}
	switch pw := get("OPENCODE_SERVER_PASSWORD_FILE"); {
	case unresolvedCred:
		note("cirakAttach.opencodePasswordFile", "the OpenCode password is a systemd credential, which has no path outside the service; the extension needs a file it can read (0600, yours)", true)
	case get(config.EnvInlinePassword) != "":
		note("cirakAttach.opencodePasswordFile", "the OpenCode password is set inline; the extension reads a password file only (0600, yours)", true)
	case pw != "" && cleanAbs(pw):
		out["cirakAttach.opencodePasswordFile"] = pw
	case pw != "":
		note("cirakAttach.opencodePasswordFile", "harness.opencode.password_file is not an absolute clean path", true)
	default:
		note("cirakAttach.opencodePasswordFile", "no OpenCode password file is configured (harness.opencode.password_file)", true)
	}

	// Claude Code (optional: only for Claude sessions)
	if c := get("CIRAK_CLAUDE_COMMAND"); cleanAbs(c) {
		out["cirakAttach.claudeBinary"] = c
	} else {
		note("cirakAttach.claudeBinary", "harness.claude.command is not set; set the absolute path of claude by hand for Claude sessions", false)
	}
	note("cirakAttach.claudeConfigDir", "the worker profile's CLAUDE_CONFIG_DIR is not a configuration key; set it by hand for a worker profile (ADR-035 Q7 a), leave it empty otherwise", false)

	b, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		fmt.Fprintf(d.stderr, "cirak console: %v\n", err)
		return 1
	}
	fmt.Fprintf(d.stdout, "%s\n", b)
	if missing {
		return 1
	}
	return 0
}

func lookPathOf(d consoleDeps, name string) (string, error) {
	if d.lookPath != nil {
		return d.lookPath(name)
	}
	return exec.LookPath(name)
}
