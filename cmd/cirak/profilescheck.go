package main

import (
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/profiles"
)

// checkProfiles is the ADR-038 A2 HP1 section of `cirak config check` and `cirak doctor`: the profile socket's keys, the ADR-040 same-uid rule for it, the strictness
// of the store, and the expiry warnings of the secrets (at 30 days, at 7 days and on the day: A2 2.4). A line names a profile and a secret and a count of days, never a value.
// checkWorkspacesSocket is the ADR-038 A6 TF1c line of `cirak config check` and `cirak doctor`: console.workspaces_socket needs the docker provider (nothing else can start a
// workspace), and, as every write socket, the harness listener must run under another user than the Bridge (ADR-040 3.1). Unset: no line.
func checkWorkspacesSocket(rep *report, env func(string) string, uid int, read func(string) ([]byte, error)) {
	if env("CIRAK_CONSOLE_WORKSPACES_SOCKET") == "" {
		return
	}
	if env("CIRAK_WORKSPACE_PROVIDER") != "docker" {
		rep.refuse("console.workspaces_socket is set but workspace.provider is not docker: there is no workspace to start or stop")
		return
	}
	word, detail := prodWorkspacesGate(env, uid, read, containerPID)()
	switch word {
	case extensionsGateOK:
		if strings.HasPrefix(detail, "in a container") { // DOCKER-7: the sure answer of a container Bridge
			rep.ok("console.workspaces_socket: %s", detail)
			break
		}
		rep.ok("console.workspaces_socket: the harness listener runs under another user than the Bridge")
	case gateSameUser:
		rep.refuse("console.workspaces_socket: %s (same user, ADR-040 3.1)", detail)
	default:
		rep.refuse("console.workspaces_socket: %s", detail)
	}
}

func checkProfiles(rep *report, env func(string) string, uid int, read func(string) ([]byte, error), now time.Time) {
	dir := profilesStoreDir(env)
	socket := env("CIRAK_CONSOLE_PROFILES_SOCKET")
	if dir == "" {
		if socket != "" {
			rep.refuse("console.profiles_socket is set but workspace.state_dir is not: the profile store has no directory")
		}
		return
	}
	if socket != "" {
		word, detail := prodExtensionsGate(env, uid, read)()
		switch word {
		case extensionsGateOK:
			rep.ok("console.profiles_socket: the harness listener runs under another user than the Bridge")
		case gateSameUser:
			rep.refuse("console.profiles_socket: %s (same user, ADR-040 3.1)", detail)
		default:
			rep.refuse("console.profiles_socket: %s", detail)
		}
	}
	ps, err := (&profiles.Store{Dir: dir}).ListIfExists()
	if err != nil {
		rep.warn("profiles: the store is not usable (it must be a 0700 directory of the Bridge's user with a 0600 strict profiles.json): %s", profiles.Reason(err))
		return
	}
	secrets := 0
	for _, p := range ps {
		secrets += len(p.Secrets)
	}
	if len(ps) > 0 {
		rep.ok("profiles: %d profile(s), %d secret(s)", len(ps), secrets)
	}
	for _, n := range profiles.ExpiryNotes(ps, now) {
		rep.warn("%s", n.Line())
	}
}
