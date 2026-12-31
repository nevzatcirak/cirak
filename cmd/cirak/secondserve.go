package main

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/nevzatcirak/cirak/internal/console"
	"github.com/nevzatcirak/cirak/internal/unixsock"
)

// liveSocketKeys are the keys of every unix socket the Bridge opens (through admin.Listen, and the dashboard's own): a live Bridge of this configuration answers on
// them. A new socket is added here (TestEverySocketOfTheBridgeIsProbedAtTheStart turns red until it is).
var liveSocketKeys = []string{
	"CIRAK_ADMIN_SOCKET",
	"CIRAK_DASHBOARD_SOCKET",
	console.EnvProjectsSocket,
	console.EnvExtensionsSocket,
	console.EnvProfilesSocket,
	console.EnvWorkspacesSocket,
	console.EnvSettingsSocket,
	console.EnvLoginSocket,
	console.EnvWorkersSocket,
	envMachinesPairSocket, // FIX-2308 (review #2347 P2-1): the machines' pair socket of PR #2308, opened through admin.Listen
}

// refuseLiveSockets is the second half of the start's instance check (FIX-2324, review #2320 P2-1). The TCP bind stops a second start of the SAME address; a
// configuration copied with another port gets past it, and would open the locks, the workspaces, the Claude adapter and the lifecycle state (in docker mode the
// recovery of removals) before it met the first socket. So, right after the bind and before anything else, every configured socket path is probed: when a process
// answers on one, the start refuses with the plain sentence. Nothing is removed or written here; a path that is absent, not a socket or not of its shape is left to
// its opener, which checks it as before. The probe sends nothing: the admin server neither answers nor audits an empty connection.
func refuseLiveSockets(env func(string) string) error {
	for _, k := range liveSocketKeys {
		p := env(k)
		if p == "" || !filepath.IsAbs(p) || filepath.Clean(p) != p {
			continue
		}
		fi, err := os.Lstat(p)
		if err != nil || fi.Mode()&os.ModeSocket == 0 {
			continue
		}
		if err := unixsock.CheckStale(p, "socket"); errors.Is(err, unixsock.ErrInUse) {
			return err
		}
	}
	return nil
}
