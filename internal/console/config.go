package console

import (
	"errors"
	"fmt"
	"net/netip"
	"path/filepath"
	"strings"

	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/console/loginsettings"
	"github.com/nevzatcirak/cirak/internal/security"
)

// Environment names of the console.* keys (ADR-031 section 7). Secrets are only ever referenced by file.
const (
	EnvListen           = "CIRAK_CONSOLE_LISTEN"
	EnvTLSCert          = "CIRAK_CONSOLE_TLS_CERT"
	EnvTLSKey           = "CIRAK_CONSOLE_TLS_KEY"
	EnvSocket           = "CIRAK_CONSOLE_SOCKET"
	EnvProjectsSocket   = "CIRAK_CONSOLE_PROJECTS_SOCKET"
	EnvExtensionsSocket = "CIRAK_CONSOLE_EXTENSIONS_SOCKET"
	EnvProfilesSocket   = "CIRAK_CONSOLE_PROFILES_SOCKET"
	// EnvWorkspacesSocket is console.workspaces_socket (ADR-038 A6 TF1c): the Bridge's dedicated workspace start and stop socket.
	EnvWorkspacesSocket = "CIRAK_CONSOLE_WORKSPACES_SOCKET"
	// EnvSettingsSocket is console.settings_socket (SETTINGS-S4, D202): the Bridge's dedicated settings socket.
	EnvSettingsSocket = "CIRAK_CONSOLE_SETTINGS_SOCKET"
	// EnvGitHubClientID is console.github_client_id: the public client id of the maintainer's OAuth app for the GitHub device flow (ADR-038 A4 CN5). Not a secret; read by the Bridge.
	EnvGitHubClientID    = "CIRAK_CONSOLE_GITHUB_CLIENT_ID"
	EnvWorkersSocket     = "CIRAK_CONSOLE_WORKERS_SOCKET"
	EnvHosts             = "CIRAK_CONSOLE_HOSTS"
	EnvGateSecretFile    = "CIRAK_CONSOLE_GATE_SECRET_FILE"
	EnvAllowedIdentities = "CIRAK_CONSOLE_ALLOWED_IDENTITIES"
	// EnvLogin and EnvLoginProviders are console.login and console.login_providers (LOGIN-L1, ADR-031 A4).
	EnvLogin          = "CIRAK_CONSOLE_LOGIN"
	EnvLoginProviders = "CIRAK_CONSOLE_LOGIN_PROVIDERS"
	// EnvLoginStateFile is console.login_state_file (LOGIN-L2): the file with the provider's state.
	EnvLoginStateFile = "CIRAK_CONSOLE_LOGIN_STATE_FILE"
	// EnvPasswordDir is console.password_dir (FIRST-LOGIN, D188): the 0700 directory that holds the password sign-in's files; set, it turns the password sign-in on.
	EnvPasswordDir = "CIRAK_CONSOLE_PASSWORD_DIR"
	// EnvTrustedProxies is console.trusted_proxies (D191): the addresses (IP or CIDR, comma separated) of the reverse proxies in front of the console. Only for the password sign-in: a request that comes from one of them is counted under the address its X-Forwarded-For names (the rightmost entry that is not a proxy of the list), never under the proxy's.
	EnvTrustedProxies = "CIRAK_CONSOLE_TRUSTED_PROXIES"
	// EnvLoginSettingsFile is console.login_settings_file (LOGIN-L2b-3, D161 item 1): the provider's settings as the console writes them; the other source than console.login_providers.
	EnvLoginSettingsFile = "CIRAK_CONSOLE_LOGIN_SETTINGS_FILE"
	// EnvLoginSocket is console.login_socket (LOGIN-L2b-2, D161): the dedicated socket of the console login's POST templates.
	EnvLoginSocket = "CIRAK_CONSOLE_LOGIN_SOCKET"
	// EnvLoginAllowPrivateIssuer is console.login_allow_private_issuer (FIX-2269): "1" lets a provider NAMED BY console.login_providers sit at a private address; never one typed in the console.
	EnvLoginAllowPrivateIssuer = "CIRAK_CONSOLE_LOGIN_ALLOW_PRIVATE_ISSUER"
)

// Config is the gate's configuration: the S1 subset of the console.* keys.
type Config struct {
	Listen           string     // console.listen: a private IP literal and port, like CIRAK_LISTEN
	TLSCert          string     // console.tls_cert
	TLSKey           string     // console.tls_key
	Socket           string     // console.socket: the dashboard's Unix socket
	ProjectsSocket   string     // console.projects_socket: the Bridge's projects socket (ADR-033 S5); empty means the gate is read-only
	ExtensionsSocket string     // console.extensions_socket: the Bridge's worker-extension approval socket (D85 item 4); empty means that one template is off
	ProfilesSocket   string     // console.profiles_socket: the Bridge's harness profile socket (ADR-038 A2 HP1); empty means the two profile templates are off
	WorkspacesSocket string     // console.workspaces_socket: the Bridge's workspace start and stop socket (ADR-038 A6 TF1c); empty means the two workspace templates are off
	WorkersSocket    string     // console.workers_socket: the Bridge's add-worker socket (D91, task #1448); empty means that one template is off
	Hosts            []string   // console.hosts: lower-case DNS names
	GateSecretFile   string     // console.gate_secret_file
	Identities       []Identity // console.allowed_identities: exactly one entry in v1
	// Login is console.login: "" or "proxy" (the forward-auth path alone, today's behaviour) or "both" (that path and one OIDC provider, LOGIN-L1).
	Login string
	// Providers is console.login_providers: the one OIDC provider and who may enter through it; used only when Login is "both".
	Providers []config.ConsoleLoginProvider
	// PasswordDir is console.password_dir: set, the gate has the password sign-in from a setup code (FIRST-LOGIN, D188). Never beside a provider.
	PasswordDir string
	// TrustedProxies is console.trusted_proxies (D191), parsed; empty: every request is counted under its TCP peer.
	TrustedProxies []netip.Prefix
	// LoginStateFile is console.login_state_file: where the provider's state (draft, tested, on) and the reset's mark are kept (LOGIN-L2). Required with login=both or oidc.
	LoginStateFile string
	// LoginSocket is console.login_socket (LOGIN-L2b-2, D161): the Bridge's guarded socket for the login's writes (test, on, off, link); empty means the console cannot write the login state.
	LoginSocket string
	// SettingsSocket is console.settings_socket (SETTINGS-S5, task #2941, D202): the Bridge's settings socket; empty means the one settings template is off.
	SettingsSocket string
	// LoginSettingsFile is console.login_settings_file (LOGIN-L2b-3): the settings the console wrote. ProvidersFromKey says console.login_providers was set (the other source): the two are never
	// both in force.
	LoginSettingsFile string
	ProvidersFromKey  bool
	// LoginAllowPrivate is console.login_allow_private_issuer; it counts only for a provider from console.login_providers (AllowPrivate says whether it does).
	LoginAllowPrivate bool
}

// ConfigFromEnv reads the console.* values through the injected environment (the effective configuration of ADR-027).
// It parses the structured value and lower-cases the hosts; Validate is the start refusal.
func ConfigFromEnv(env func(string) string) (Config, error) {
	c := Config{Listen: env(EnvListen), TLSCert: env(EnvTLSCert), TLSKey: env(EnvTLSKey), Socket: env(EnvSocket), ProjectsSocket: env(EnvProjectsSocket), ExtensionsSocket: env(EnvExtensionsSocket), WorkersSocket: env(EnvWorkersSocket), ProfilesSocket: env(EnvProfilesSocket), WorkspacesSocket: env(EnvWorkspacesSocket), GateSecretFile: env(EnvGateSecretFile)}
	if h := env(EnvHosts); h != "" {
		for _, e := range strings.Split(h, ",") {
			c.Hosts = append(c.Hosts, strings.ToLower(strings.TrimSpace(e)))
		}
	}
	c.Login = env(EnvLogin)
	c.LoginStateFile = env(EnvLoginStateFile)
	c.PasswordDir = env(EnvPasswordDir)
	if v := env(EnvTrustedProxies); v != "" {
		for _, e := range strings.Split(v, ",") {
			p, err := ParseProxy(strings.TrimSpace(e))
			if err != nil {
				return Config{}, fmt.Errorf("console.trusted_proxies: %w", err)
			}
			c.TrustedProxies = append(c.TrustedProxies, p)
		}
	}
	c.LoginSocket = env(EnvLoginSocket)
	c.SettingsSocket = env(EnvSettingsSocket)
	switch v := env(EnvLoginAllowPrivateIssuer); v {
	case "", "0", "false":
	case "1", "true":
		c.LoginAllowPrivate = true
	default:
		return c, errors.New("console.login_allow_private_issuer must be true or false")
	}
	raw := env(EnvLoginProviders)
	if raw != "" {
		ps, err := config.ParseConsoleLoginProviders(raw)
		if err != nil {
			return c, err
		}
		c.Providers, c.ProvidersFromKey = ps, true
	}
	if c.LoginSettingsFile = env(EnvLoginSettingsFile); c.LoginSettingsFile != "" { // LOGIN-L2b-3: the other source; one at a time
		p, present, err := loginsettings.Read(c.LoginSettingsFile)
		if present && raw != "" {
			return c, loginsettings.ErrTwoSources
		}
		if err != nil {
			return c, errors.New("console.login_settings_file: it is not a settings file this version wrote, or it is a link or not private (" + err.Error() + "); remove it and enter the settings again on the Sign-in page")
		}
		if present {
			c.Providers = []config.ConsoleLoginProvider{p}
		}
	}
	if raw := env(EnvAllowedIdentities); raw != "" {
		ids, err := ParseIdentities(raw)
		if err != nil {
			return c, err
		}
		c.Identities = ids
	}
	return c, nil
}

// ParseIdentities parses the JSON array of {"user", "email"} objects strictly.
func ParseIdentities(raw string) ([]Identity, error) { return config.ParseConsoleIdentities(raw) }

// Validate is the start refusal of ADR-031 invariant 3: the gate does not start without TLS, a host list, a secret
// file, the dashboard socket and an identity allowlist of exactly one entry.
func (c Config) Validate() error {
	if c.Listen == "" {
		return errors.New("console.listen is required")
	}
	if err := security.ValidateListen(c.Listen, true); err != nil {
		return errors.New("console.listen must use loopback or an explicit private IP literal with a numeric port (no wildcard, public address or name)")
	}
	for _, f := range []struct{ name, v string }{{"console.tls_cert", c.TLSCert}, {"console.tls_key", c.TLSKey}, {"console.socket", c.Socket}, {"console.gate_secret_file", c.GateSecretFile}} {
		if f.v == "" {
			return fmt.Errorf("%s is required: the gate refuses to start without TLS, the dashboard socket and a secret file", f.name)
		}
		if !filepath.IsAbs(f.v) || filepath.Clean(f.v) != f.v {
			return fmt.Errorf("%s must be an absolute, clean path", f.name)
		}
	}
	if c.ProjectsSocket != "" {
		if !filepath.IsAbs(c.ProjectsSocket) || filepath.Clean(c.ProjectsSocket) != c.ProjectsSocket {
			return errors.New("console.projects_socket must be an absolute, clean path")
		}
		if c.ProjectsSocket == c.Socket {
			return errors.New("console.projects_socket must not be the dashboard socket (console.socket): the write surface never shares the read-only socket")
		}
	}
	if c.ExtensionsSocket != "" {
		if !filepath.IsAbs(c.ExtensionsSocket) || filepath.Clean(c.ExtensionsSocket) != c.ExtensionsSocket {
			return errors.New("console.extensions_socket must be an absolute, clean path")
		}
		if c.ExtensionsSocket == c.Socket || c.ExtensionsSocket == c.ProjectsSocket {
			return errors.New("console.extensions_socket must not be the dashboard socket (console.socket) or the projects socket (console.projects_socket): each write surface has its own socket")
		}
	}
	if c.WorkersSocket != "" {
		if !filepath.IsAbs(c.WorkersSocket) || filepath.Clean(c.WorkersSocket) != c.WorkersSocket {
			return errors.New("console.workers_socket must be an absolute, clean path")
		}
		if c.WorkersSocket == c.Socket || c.WorkersSocket == c.ProjectsSocket || c.WorkersSocket == c.ExtensionsSocket || c.WorkersSocket == c.ProfilesSocket {
			return errors.New("console.workers_socket must not be the dashboard, projects, extensions or profiles socket: each write surface has its own socket")
		}
	}
	if c.ProfilesSocket != "" {
		if !filepath.IsAbs(c.ProfilesSocket) || filepath.Clean(c.ProfilesSocket) != c.ProfilesSocket {
			return errors.New("console.profiles_socket must be an absolute, clean path")
		}
		if c.ProfilesSocket == c.Socket || c.ProfilesSocket == c.ProjectsSocket || c.ProfilesSocket == c.ExtensionsSocket { // the workers socket's check above already refuses the same path both ways
			return errors.New("console.profiles_socket must not be the dashboard, projects or extensions socket (nor the workers socket): each write surface has its own socket")
		}
	}
	if c.WorkspacesSocket != "" {
		if !filepath.IsAbs(c.WorkspacesSocket) || filepath.Clean(c.WorkspacesSocket) != c.WorkspacesSocket {
			return errors.New("console.workspaces_socket must be an absolute, clean path")
		}
		for _, other := range []string{c.Socket, c.ProjectsSocket, c.ExtensionsSocket, c.WorkersSocket, c.ProfilesSocket} {
			if c.WorkspacesSocket == other {
				return errors.New("console.workspaces_socket must not be the dashboard, projects, extensions, workers or profiles socket: each write surface has its own socket")
			}
		}
	}
	if err := validateTrustedProxies(c); err != nil {
		return err
	}
	if err := validatePasswordDir(c); err != nil {
		return err
	}
	if c.LoginSocket != "" {
		if !filepath.IsAbs(c.LoginSocket) || filepath.Clean(c.LoginSocket) != c.LoginSocket {
			return errors.New("console.login_socket must be an absolute, clean path")
		}
		for _, other := range []string{c.Socket, c.ProjectsSocket, c.ExtensionsSocket, c.WorkersSocket, c.ProfilesSocket, c.WorkspacesSocket} {
			if c.LoginSocket == other {
				return errors.New("console.login_socket must not be the dashboard, projects, extensions, workers, profiles or workspaces socket: each write surface has its own socket")
			}
		}
		if c.LoginStateFile == "" {
			return errors.New("console.login_socket needs console.login_state_file: the writes are to the state file")
		}
	}
	if c.SettingsSocket != "" { // SETTINGS-S5: the change of a setting has a socket of its own, as every write surface
		if !filepath.IsAbs(c.SettingsSocket) || filepath.Clean(c.SettingsSocket) != c.SettingsSocket {
			return errors.New("console.settings_socket must be an absolute, clean path")
		}
		for _, other := range []string{c.Socket, c.ProjectsSocket, c.ExtensionsSocket, c.WorkersSocket, c.ProfilesSocket, c.WorkspacesSocket, c.LoginSocket} {
			if c.SettingsSocket == other {
				return errors.New("console.settings_socket must not be the dashboard, projects, extensions, workers, profiles, workspaces or login socket: each write surface has its own socket")
			}
		}
	}
	if err := config.ValidateConsoleLoginMode(c.Login); err != nil {
		return err
	}
	if c.LoginSettingsFile != "" && (!filepath.IsAbs(c.LoginSettingsFile) || filepath.Clean(c.LoginSettingsFile) != c.LoginSettingsFile) {
		return errors.New("console.login_settings_file must be an absolute, clean path")
	}
	// `both` with console.login_settings_file and no settings yet is the first setup: the gate starts with the forward-auth path alone and the Sign-in page enters the settings; `oidc` alone never does
	firstSetup := c.Login == "both" && c.LoginSettingsFile != "" && !c.ProvidersFromKey && len(c.Providers) == 0
	if (c.Login == "both" || c.Login == "oidc") && len(c.Providers) != 1 && !firstSetup {
		return errors.New("console.login=" + c.Login + " needs exactly one provider in console.login_providers (the gate does not start with a login mode that has no provider)")
	}
	if c.Login == "both" || c.Login == "oidc" {
		if c.LoginStateFile == "" || !filepath.IsAbs(c.LoginStateFile) || filepath.Clean(c.LoginStateFile) != c.LoginStateFile {
			return errors.New("console.login=" + c.Login + " needs console.login_state_file, an absolute clean path: the provider is on only after a test, and the state is kept there")
		}
	}
	if len(c.Hosts) == 0 {
		return errors.New("console.hosts is required: the gate does not start without a host list")
	}
	for _, h := range c.Hosts {
		if !ValidHost(h) {
			return errors.New("console.hosts entries must be plain lower-case DNS names (no wildcard, port, slash or trailing dot)")
		}
	}
	return ValidateIdentityAllowlist(c.Identities)
}

// AllowPrivate says the provider may be at a private address: the key is set AND the provider is the operator's own (console.login_providers). A provider typed in the console is always
// public-only, whatever the key says.
func (c Config) AllowPrivate() bool { return c.LoginAllowPrivate && c.ProvidersFromKey }

// validatePasswordDir is the rule of console.password_dir (FIRST-LOGIN, D188): an absolute clean path, and never beside an identity provider.
func validatePasswordDir(c Config) error {
	if c.PasswordDir == "" {
		return nil
	}
	if !filepath.IsAbs(c.PasswordDir) || filepath.Clean(c.PasswordDir) != c.PasswordDir {
		return errors.New("console.password_dir must be an absolute, clean path")
	}
	if c.Login == "both" || c.Login == "oidc" || len(c.Providers) > 0 || c.LoginSettingsFile != "" {
		return errors.New("console.password_dir is the sign-in for a console that has no identity provider: it cannot be set beside console.login_providers or console.login=both or oidc")
	}
	return nil
}

// validateTrustedProxies is the rule of console.trusted_proxies (D191): only with the password sign-in.
func validateTrustedProxies(c Config) error {
	if len(c.TrustedProxies) > 0 && c.PasswordDir == "" {
		return errors.New("console.trusted_proxies is only for the password sign-in (console.password_dir): the forward-auth path keeps its own rule (ADR-031 section 3: the TCP peer)")
	}
	return nil
}
