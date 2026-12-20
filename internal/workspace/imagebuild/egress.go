package imagebuild

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// The build egress policy (ADR-038 A1 3.2) is DATA: the hosts the build may reach (the registries of the template, 3.5, and the hosts a devcontainer feature needs) and,
// optionally, the egress proxy the build goes through. This package never opens a connection to any of them: it checks the hosts a build NAMES before the daemon is asked,
// and renders the list the proxy is configured from. What the proxy then enforces for a RUN step is the proxy's (UNVERIFIED with the rootless daemon).

const maxPolicyHosts = 64

// EgressPolicy is the validated, sorted, de-duplicated host list and the proxy ("" means the build has no network: networkmode none).
type EgressPolicy struct {
	Hosts []string
	Proxy string
}

// validHost is a lower-case DNS name or IPv4 literal with an optional :port (no scheme, path, user, wildcard or IPv6 literal).
func validHost(h string) bool {
	name, port := h, ""
	if i := strings.IndexByte(h, ':'); i >= 0 {
		name, port = h[:i], h[i+1:]
		if port == "" || len(port) > 5 || strings.ContainsAny(port, "+-") {
			return false
		}
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
			return false
		}
	}
	if name == "" || len(name) > 253 {
		return false
	}
	for _, label := range strings.Split(name, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

// validProxy is exactly http://host:port (a proxy on the build's own side; no credential, no path, no TLS).
func validProxy(p string) bool {
	rest, ok := strings.CutPrefix(p, "http://")
	if !ok || !strings.Contains(rest, ":") {
		return false
	}
	return validHost(rest)
}

// NewEgressPolicy validates and merges the two lists (the registries of the template and the hosts of features) and the proxy.
func NewEgressPolicy(registries, featureHosts []string, proxy string) (EgressPolicy, error) {
	seen := map[string]bool{}
	var out []string
	for _, h := range append(append([]string{}, registries...), featureHosts...) {
		if !validHost(h) {
			return EgressPolicy{}, fmt.Errorf("%w: %q is not a host the policy can hold", ErrEgress, clip(h))
		}
		if !seen[h] {
			seen[h] = true
			out = append(out, h)
		}
	}
	if len(out) > maxPolicyHosts {
		return EgressPolicy{}, fmt.Errorf("%w: more than %d hosts", ErrEgress, maxPolicyHosts)
	}
	if proxy != "" && !validProxy(proxy) {
		return EgressPolicy{}, fmt.Errorf("%w: the proxy is not http://host:port", ErrEgress)
	}
	sort.Strings(out)
	return EgressPolicy{Hosts: out, Proxy: proxy}, nil
}

// Allows is an exact comparison: no wildcard, no sub-domain, no port left out.
func (p EgressPolicy) Allows(host string) bool {
	for _, h := range p.Hosts {
		if h == host {
			return true
		}
	}
	return false
}

// Check names the first host that the policy does not allow.
func (p EgressPolicy) Check(hosts []string) error {
	for _, h := range hosts {
		if !p.Allows(h) {
			return fmt.Errorf("%w: %s", ErrEgress, clip(h))
		}
	}
	return nil
}

// Render is the list the proxy is configured from: one host per line, sorted, nothing else.
func (p EgressPolicy) Render() []byte {
	var b strings.Builder
	for _, h := range p.Hosts {
		b.WriteString(h)
		b.WriteByte('\n')
	}
	return []byte(b.String())
}

// Digest identifies the policy (the list and the proxy), for a record that says under which policy an image was built.
func (p EgressPolicy) Digest() string {
	s := sha256.New()
	s.Write([]byte("cirak-build-egress-v1\n"))
	s.Write(p.Render())
	s.Write([]byte("proxy:" + p.Proxy + "\n"))
	return hex.EncodeToString(s.Sum(nil))
}

// clip bounds and quotes text that came from a repository before it enters an error.
func clip(s string) string {
	if len(s) > 80 {
		s = s[:80] + "..."
	}
	return strconv.Quote(s)
}
