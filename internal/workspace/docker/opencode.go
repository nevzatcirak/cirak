package docker

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"regexp"
	"strings"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ADR-038 slice W3 (sections 4.3, 7.4 and 12), the Docker side: the password of a workspace, the egress proxy, the refusal of any port binding and the Unix-socket forwarder that
// is the only way from the Bridge into a workspace's OpenCode. Fake daemon only: the way the forwarder reaches the container (Upstream) is not built, and live is W7.

// OpenCodePort is the port `opencode serve` listens on inside the workspace network: never published, never bound on the host.
const OpenCodePort = 4096

// ProxyPort is the port of the egress proxy inside the workspace network.
const ProxyPort = 3128

const secretTarget = "/run/secrets/opencode"

// ProxyAllowEnv is the name of the environment variable that carries the proxy's allow list: the names, comma-separated. The list is not a secret, so it is not a file: a file the
// Bridge wrote (0600, its uid) cannot be read by the proxy, which runs as a uid of the daemon's own range (EGRESS-CLAUDE review P1-1), and a mount is not needed at all.
const ProxyAllowEnv = "CIRAK_PROXY_ALLOW"

// Forwarder is the only path from the Bridge into a workspace's OpenCode (7.4): a Unix socket in the workspace's private directory.
type Forwarder interface {
	Path() string
	Close() error
}

// OpenCodeConfig turns W3 on for the templates that name the `opencode` harness. nil leaves the provider as W2 built it.
type OpenCodeConfig struct {
	// Rand is the source of the passwords; nil is the system's.
	Rand io.Reader
	// ProxyImage is the egress proxy's image, pinned by digest (DESIGN-QUESTION: the ADR puts it in the templates file as `egress_proxy_image`; here it is the wiring's).
	ProxyImage string
	// WriteNew writes a file that must not exist yet, never through a link, with the given mode (OSWriteNew in production).
	WriteNew func(path string, data []byte, perm os.FileMode) error
	// Upstream opens a connection to the workspace's OpenCode port inside its network. It is the mechanism of 7.4 that is **not built** (DESIGN-QUESTION 1): without it
	// OpenCode answers provider_not_built and no forwarder is opened.
	Upstream func(ctx context.Context, id workspace.ID) (net.Conn, error)
	// Listen opens the forwarder in a workspace's directory; nil is ListenForwarder as the Bridge's uid.
	Listen func(dir string, dial func(context.Context) (net.Conn, error)) (Forwarder, error)
	// ExecRelay (ADR-038 A3 UP2) makes the Upstream the exec relay: one exec of the wrapper's `relay 4096` in the workspace's own container per connection. It is refused together with an
	// Upstream of the caller's own. Nothing in production sets it: until W7 shows the daemon's exec behaviour OpenCode stays workspace_opencode_not_wired.
	ExecRelay bool
}

// EgressConfig turns the egress proxy on for every template whose harness calls a model: `claudecode` or `opencode` (D106). It is neutral: a Claude-only operator sets only this.
// ProxyImage is the proxy's image, pinned by digest (the operator's: deploy/cirak-egress-proxy builds one).
// The older place for the image, OpenCodeConfig.ProxyImage, is still read when this is not set.
type EgressConfig struct {
	ProxyImage string
}

// ClaudeEgressHosts is the smallest set of hosts the pinned Claude Code CLI needs for a run with a token, from Anthropic's network requirements page (read 2026-12-24,
// https://code.claude.com/docs/en/network-config): the API, and the host that does OAuth token exchange, refresh and revocation. Not in it, on purpose: the telemetry and
// error-report hosts (the page says CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC disables both, and every run sets it: containerEnvRules), the update and plugin hosts, the browser
// sign-in hosts (the login helper's own list, CN2) and the connector proxy (claude.ai connectors are off). A template's `egress` is added to it.
var ClaudeEgressHosts = []string{"api.anthropic.com", "platform.claude.com"}

// ProxyHosts is the allow list of a template's proxy: the fixed Claude hosts when the template has the Claude harness, then the template's own `egress`, each name once, in order.
func ProxyHosts(t workspace.Template) []string {
	var out []string
	seen := map[string]bool{}
	add := func(h string) {
		if !seen[h] {
			seen[h] = true
			out = append(out, h)
		}
	}
	if hasHarness(t, "claudecode") {
		for _, h := range ClaudeEgressHosts {
			add(h)
		}
	}
	for _, h := range t.Egress {
		add(h)
	}
	return out
}

var proxyImagePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._:/-]{0,200}@sha256:[0-9a-f]{64}$`)

func ProxyName(id workspace.ID) string         { return "cirak-px-" + string(id) }
func EgressNetworkName(id workspace.ID) string { return "cirak-eg-" + string(id) }

// NewPassword is a fresh password: 32 random bytes as 64 hex characters. A source that gives fewer bytes, or none, makes none.
func NewPassword(r io.Reader) (string, error) {
	if r == nil {
		return "", errors.New("no source of randomness")
	}
	b := make([]byte, 32)
	if _, err := io.ReadFull(r, b); err != nil {
		return "", errors.New("the source of randomness failed")
	}
	return hex.EncodeToString(b), nil
}

// ProxyAllow is the proxy's allow list as its environment entry: one exact host name per element, comma-separated (a valid name has no comma).
func ProxyAllow(domains []string) string {
	return ProxyAllowEnv + "=" + strings.Join(domains, ",")
}

// CheckNoPorts refuses a create body that carries any port binding, exposed port or publish flag, at any depth, loopback included, whether the value is empty or not: a
// published port, even on 127.0.0.1, is reachable by every local uid (7.4). The daemon decodes keys with Go's encoding/json, which matches them with Unicode simple folding
// (U+017F matches s, U+212A matches k) and not only ASCII case (review #1169 F1). The check therefore refuses **every object key that is not ASCII**, at any depth (the
// provider builds none, and the rule does not depend on the decoder's fold table), and compares the ASCII keys case-insensitively. A body that cannot be read is refused.
func CheckNoPorts(raw []byte) error {
	var v any
	if len(raw) == 0 || json.Unmarshal(raw, &v) != nil {
		return errNotAllowed
	}
	if hasPortKey(v, 0) {
		return errNotAllowed
	}
	return nil
}

func hasPortKey(v any, depth int) bool {
	if depth > 32 {
		return true // a body this deep is not one the provider builds
	}
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			for _, c := range k {
				if c >= 0x80 {
					return true // a key the decoder could fold into a port key (a key that is not UTF-8 reads as U+FFFD and is refused here too)
				}
			}
			switch strings.ToLower(k) {
			case "portbindings", "exposedports", "publishallports", "hostport", "hostip":
				return true
			}
			if hasPortKey(e, depth+1) {
				return true
			}
		}
	case []any:
		for _, e := range x {
			if hasPortKey(e, depth+1) {
				return true
			}
		}
	}
	return false
}

// ProxyEnv is the environment that sends a harness's HTTPS to the workspace's proxy: the names the Claude CLI, git, gh and go read, in both spellings (the loopback is never sent to a proxy by the CLI, Go or git, so no NO_PROXY is set). It is the container's environment and the run's, never an argument.
func ProxyEnv(id workspace.ID) []string {
	p := "http://" + ProxyName(id) + ":3128"
	return []string{"HTTPS_PROXY=" + p, "https_proxy=" + p}
}

func proxyEnv(b ContainerBody, id workspace.ID) ContainerBody {
	// after the rest of the environment (HOME-CACHE's), never in place of it; applied twice (the proxy and OpenCode both) it still names the proxy once. A workspace with a proxy also
	// gets the entries whose value is that proxy and that the tools read in place of HTTPS_PROXY (the JVM's properties, Yarn Berry's setting).
	drop := map[string]bool{"HTTPS_PROXY": true, "https_proxy": true}
	for _, n := range proxyDependent {
		drop[n] = true
	}
	env := make([]string, 0, len(b.Env)+4)
	for _, kv := range b.Env {
		if k, _, _ := strings.Cut(kv, "="); !drop[k] {
			env = append(env, kv)
		}
	}
	b.Env = append(append(env, ProxyEnv(id)...), proxyComposed(id)...)
	return b
}

// openCodeProgram is the program that serves OpenCode in a workspace: the operator's own copy in the parts volume when the template has apps.opencode (OC-C1, ADR-038 A19 part 2), else `opencode` on
// the image's PATH as before.
func openCodeProgram(tpl workspace.Template) string {
	if tpl.Apps.OpenCode {
		return OpenCodePath
	}
	return "opencode"
}

// openCodeBody adds to the harness container what W3 gives it: the proxy as its only way out and the command that serves OpenCode on the workspace network. The command's
// exact flags and how `opencode serve` reads the password from /run/secrets/opencode are UNVERIFIED (U2, W7): the password is never an argument or an environment variable.
func openCodeBody(b ContainerBody, id workspace.ID, program string) ContainerBody {
	b = proxyEnv(b, id)
	b.Cmd = []string{program, "serve", "--hostname", "0.0.0.0", "--port", "4096"}
	b.Entrypoint = noEntrypoint() // IDLE-MAIN: an image's ENTRYPOINT would receive the command as its arguments, so `opencode` would not be the main process
	return b
}

// BuildProxyBody is the egress proxy's create body: 7.3's hardening (every capability dropped, a read-only root file system, limits, no restart, no port, no device, no socket,
// its own non-root user), on the workspace's internal network (the egress network is joined after the create), with no mount: the allow list is its environment, and its log is
// bounded (three files of 1 MiB: one line per refused CONNECT must not fill the host's disk).
func BuildProxyBody(id workspace.ID, bridgeID, image, user string, hosts []string) ContainerBody {
	return ContainerBody{
		Image:  image,
		User:   user,
		Env:    []string{ProxyAllow(hosts)},
		Labels: map[string]string{"cirak.workspace": string(id), "cirak.bridge": bridgeID, "cirak.role": "egress-proxy"},
		HostConfig: hostConfig{
			NetworkMode: NetworkName(id), CapDrop: []string{"ALL"}, ReadonlyRootfs: true, Tmpfs: map[string]string{"/tmp": "size=64m"},
			PidsLimit: 128, Memory: 256 << 20, NanoCpus: 1_000_000_000, RestartPolicy: restartPolicy{Name: "no"},
			LogConfig: &logConfig{Type: "json-file", Config: map[string]string{"max-size": "1m", "max-file": "3"}},
		},
	}
}

func newPassword(oc *OpenCodeConfig) (string, error) {
	r := oc.Rand
	if r == nil {
		r = rand.Reader
	}
	return NewPassword(r)
}
