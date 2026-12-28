package main

import (
	"strings"

	"github.com/nevzatcirak/cirak/internal/config"
)

// FIX-2308 (P2-1 of #2321 D and #2322 C, class of incident #2315): every write surface of the Bridge has its own unix socket, and `admin.Listen` replaces a socket file
// that is another socket's. The list of the socket keys is ONE list, taken from the config schema, so a socket key added later is in every "never share" check
// without anyone remembering it.

// socketEnvKeys is the environment name of every socket key of the schema (a key whose name ends in _SOCKET), in schema order.
func socketEnvKeys() []string {
	var out []string
	for _, k := range config.Keys {
		if strings.HasSuffix(k.Env, "_SOCKET") {
			out = append(out, k.Env)
		}
	}
	return out
}

// socketsMayMatch is the one pair of socket keys that is meant to name one path: the console gate's console.socket is the dashboard socket it connects to.
func socketsMayMatch(a, b string) bool {
	return a == "CIRAK_CONSOLE_SOCKET" && b == "CIRAK_DASHBOARD_SOCKET" || a == "CIRAK_DASHBOARD_SOCKET" && b == "CIRAK_CONSOLE_SOCKET"
}

// sharedSocket returns the name of another socket key that has the same non-empty value as self, or "".
func sharedSocket(env func(string) string, self string) string {
	v := env(self)
	if v == "" {
		return ""
	}
	for _, other := range socketEnvKeys() {
		if other != self && !socketsMayMatch(self, other) && env(other) == v {
			return other
		}
	}
	return ""
}

// checkSocketsDistinct is the `cirak config check` rule: no two socket keys name one path (a listener never replaces another's socket file).
func checkSocketsDistinct(rep *report, env func(string) string) {
	seen := map[string]string{}
	var order []string // schema order: the lines of a refusal come in the same order every time (review #2347 P3-4)
	for _, k := range socketEnvKeys() {
		v := env(k)
		if v == "" {
			continue
		}
		for _, prev := range order {
			if seen[prev] == v && !socketsMayMatch(prev, k) {
				rep.refuse("%s: names the same path as %s: every socket of the Bridge has its own path", k, prev)
			}
		}
		seen[k] = v
		order = append(order, k)
	}
}
