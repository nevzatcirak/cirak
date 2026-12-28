package main

import "github.com/nevzatcirak/cirak/internal/console"

// liveSocketKeys: RED stub (FIX-2324).
var liveSocketKeys = []string{
	"CIRAK_ADMIN_SOCKET",
	"CIRAK_DASHBOARD_SOCKET",
	console.EnvProjectsSocket,
	console.EnvExtensionsSocket,
	console.EnvProfilesSocket,
	console.EnvWorkspacesSocket,
	console.EnvLoginSocket,
	console.EnvWorkersSocket,
}

// refuseLiveSockets: RED stub (FIX-2324).
func refuseLiveSockets(env func(string) string) error { return nil }
