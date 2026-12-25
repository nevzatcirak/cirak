// Package portrule is the one rule of which port of a workspace may be opened as an application (ADR-038 A5 3.2, task #1812, slice PT3). It is imported by the record of opened ports
// (internal/workspace/ports) and by the wrapper's relay (cirak-ws-run, internal/workspace/wsrun), so that the two cannot drift: one table of this package's tests pins both. It has no
// dependency at all, not even the standard library, because the wrapper is a static program on a pinned volume and the rule must read the same in both.
//
// An application port is a canonical decimal (no sign, no leading zero, no space, no other character) from 1024 to 65535 that is not a port a Cirak part listens on inside the
// container: 4096 (OpenCode) and 8080 (code-server). Those two are refused as applications, so neither the console nor Chat can open an OpenCode or code-server port as one; the
// Bridge reaches them only through its own relays of the closed list (OpenCode's and the editor's), never through the record.
package portrule

// The bounds of an application port: the unprivileged range.
const (
	Min = 1024
	Max = 65535
)

// The ports a Cirak part listens on inside a workspace's container. They are the provider's OpenCodePort and CodeServerPort (a test of that package pins them to these).
const (
	OpenCode   = 4096
	CodeServer = 8080
)

// refused is every port a Cirak part listens on inside the container. A part that gains a listening port is added here, or a test of the docker package fails.
var refused = [...]int{OpenCode, CodeServer}

// Refused returns the refused set (a copy: nobody can change it).
func Refused() [len(refused)]int { return refused }

// App reports whether p may be opened as an application port.
func App(p int) bool {
	if p < Min || p > Max {
		return false
	}
	for _, r := range refused {
		if p == r {
			return false
		}
	}
	return true
}

// Parse reads a canonical decimal port: one to five ASCII digits, no leading zero, nothing else, from 1 to 65535. It says nothing about the rule; AppText does.
func Parse(s string) (int, bool) {
	if len(s) < 1 || len(s) > 5 || s[0] == '0' {
		return 0, false
	}
	n := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
	}
	if n > Max {
		return 0, false
	}
	return n, true
}

// AppText reads a canonical decimal port and holds it to the rule: the one check of the wrapper's relay for an application port.
func AppText(s string) (int, bool) {
	n, ok := Parse(s)
	if !ok || !App(n) {
		return 0, false
	}
	return n, true
}
