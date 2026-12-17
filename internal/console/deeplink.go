package console

import (
	"errors"
	"net/url"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/config"
)

// ADR-031 slice S5: the "Open in VS Code" deep link (section 5). The builder takes the admitted roots and ONE root and returns
// `https://<code host>/?folder=<root>`; it has no way to read a request: the host is the configured console.code_url's, the
// folder is a root that is byte-equal to an admitted one. The link is a convenience, not a confinement: code-server can open
// any folder the cirak user can read.

// Environment names of the deep-link keys (console.code_url and console.code_hosts, ADR-031 section 7).
const (
	EnvCodeURL   = "CIRAK_CONSOLE_CODE_URL"
	EnvCodeHosts = "CIRAK_CONSOLE_CODE_HOSTS"
)

// CodeLink is the validated deep-link configuration; the zero value is disabled.
type CodeLink struct {
	host string // the code-server host: lower-case, in console.code_hosts, no port
}

// ParseCodeLink validates console.code_url and console.code_hosts. Both unset is a disabled link (no error); one without the
// other, a URL that is not exactly `https://<host>[/]` (userinfo, port, path, query, fragment or an IP literal refused), a
// host that is not byte-equal to an entry of the list, or an invalid list entry is an error. The URL is not lower-cased: a
// case variant or a trailing dot is a different host and is refused.
func ParseCodeLink(codeURL string, hosts []string) (CodeLink, error) {
	if codeURL == "" && len(hosts) == 0 {
		return CodeLink{}, nil
	}
	if codeURL == "" || len(hosts) == 0 {
		return CodeLink{}, errors.New("console.code_url and console.code_hosts must be set together")
	}
	for _, h := range hosts {
		if !config.ValidConsoleHost(h) || strings.ToLower(h) != h {
			return CodeLink{}, errors.New("console.code_hosts entries must be plain lower-case DNS names (no wildcard, port, slash or trailing dot)")
		}
	}
	for i := 0; i < len(codeURL); i++ {
		if c := codeURL[i]; c <= 0x20 || c >= 0x7f {
			return CodeLink{}, errors.New("console.code_url must be a plain https URL")
		}
	}
	u, err := url.Parse(codeURL)
	if err != nil || u.Scheme != "https" || u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(codeURL, "#") ||
		(u.Path != "" && u.Path != "/") || u.Port() != "" || u.Host == "" {
		return CodeLink{}, errors.New("console.code_url must be https://<host> only: no userinfo, port, path, query or fragment")
	}
	host := u.Host
	if !config.ValidConsoleHost(host) || strings.ToLower(host) != host || strings.Count(host, ".") < 1 || allDigitsAndDots(host) {
		return CodeLink{}, errors.New("console.code_url must name a lower-case DNS host (no IP literal, wildcard or trailing dot)")
	}
	for _, h := range hosts {
		if h == host {
			return CodeLink{host: host}, nil
		}
	}
	return CodeLink{}, errors.New("console.code_url's host must be one of console.code_hosts")
}

func allDigitsAndDots(h string) bool {
	for i := 0; i < len(h); i++ {
		if (h[i] < '0' || h[i] > '9') && h[i] != '.' {
			return false
		}
	}
	return true
}

// CodeLinkFromEnv reads console.code_url and console.code_hosts through the injected environment (the effective
// configuration of ADR-027); the hosts are trimmed and lower-cased like console.hosts.
func CodeLinkFromEnv(env func(string) string) (CodeLink, error) {
	var hosts []string
	if h := env(EnvCodeHosts); h != "" {
		for _, e := range strings.Split(h, ",") {
			hosts = append(hosts, strings.ToLower(strings.TrimSpace(e)))
		}
	}
	return ParseCodeLink(env(EnvCodeURL), hosts)
}

// Enabled reports whether a code-server link is configured.
func (c CodeLink) Enabled() bool { return c.host != "" }

// Build returns the deep link of root, or ok=false. root must be byte-equal to one of admittedRoots (the roots the session
// list returned) AND be an absolute, clean path: no `..` or `.` element, no empty element or trailing slash, no NUL or other
// control character, valid UTF-8. The value is percent-encoded byte by byte (only A-Z a-z 0-9 - . _ ~ and / are kept), so a
// `?`, `#`, `&`, `+`, `%`, space or quote in a root can neither end nor split the query.
func (c CodeLink) Build(admittedRoots []string, root string) (string, bool) {
	if !c.Enabled() || !cleanRoot(root) {
		return "", false
	}
	found := false
	for _, r := range admittedRoots {
		if r == root {
			found = true
			break
		}
	}
	if !found {
		return "", false
	}
	return "https://" + c.host + "/?folder=" + encodeFolder(root), true
}

// openCodeSessionID is the harness-qualified ID of an OpenCode session as the console renders it (ADR-022: `opencode:ses_<alphanumeric>`), bounded.
func openCodeSessionID(id string) bool {
	const prefix = "opencode:ses_"
	if len(id) <= len(prefix) || len(id) > len(prefix)+128 || id[:len(prefix)] != prefix {
		return false
	}
	for i := len(prefix); i < len(id); i++ {
		c := id[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

// claudeSessionID is the canonical `claudecode:<uuid>` (lower-case, 8-4-4-4-12), the form claudecode.ParseSessionID accepts and nothing else.
func claudeSessionID(id string) bool {
	uuid, err := claudecode.ParseSessionID(id)
	return err == nil && id == claudecode.SessionPrefix+uuid
}

// BuildSession is Build plus the two parameters of ADR-037 S1 and S2: `harness` and `session`. Two shapes qualify: the harness "opencode" with
// `opencode:ses_<alphanumeric>` (S1), and the harness "claudecode" with the canonical `claudecode:<uuid>` (S2); an ID of the other harness never does. The link carries the admitted folder, the
// harness and the session ID, in that order, and nothing else: no secret, no command, no server URL. The extension validates all three against the
// console list before it opens anything.
func (c CodeLink) BuildSession(admittedRoots []string, root, harness, id string) (string, bool) {
	switch {
	case harness == "opencode" && openCodeSessionID(id):
	case harness == "claudecode" && claudeSessionID(id):
	default:
		return "", false
	}
	base, ok := c.Build(admittedRoots, root)
	if !ok {
		return "", false
	}
	return base + "&harness=" + harness + "&session=" + encodeFolder(id), true
}

func cleanRoot(p string) bool {
	if p == "" || p[0] != '/' || !utf8.ValidString(p) || path.Clean(p) != p {
		return false
	}
	for i := 0; i < len(p); i++ {
		if p[i] < 0x20 || p[i] == 0x7f {
			return false
		}
	}
	return true
}

const upperhex = "0123456789ABCDEF"

func encodeFolder(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-', c == '.', c == '_', c == '~', c == '/':
			b.WriteByte(c)
		default:
			b.WriteByte('%')
			b.WriteByte(upperhex[c>>4])
			b.WriteByte(upperhex[c&15])
		}
	}
	return b.String()
}
