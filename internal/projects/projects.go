// Package projects is the project registry of ADR-033 (D55): the configuration, the one validation function every project input passes, the Bridge-owned
// registry file and the read-only listing (slice S1), and the clone runner of slice S2 (the fixed git argv, the private environment, the post-clone
// verification, the onboarding service). Cirak never opens the credential file: git reaches the token only through the configured helper. A remote is
// never taken from the input: the clone URL is BUILT here from the validated organisation and repository.
package projects

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Environment names of the keys of ADR-033 section 3 (the file keys resolve to these, ADR-027 section 1.5).
const (
	EnvRemoteAllow      = "CIRAK_PROJECTS_REMOTE_ALLOW"
	EnvCloneRoot        = "CIRAK_PROJECTS_CLONE_ROOT"
	EnvDefaultHarnesses = "CIRAK_PROJECTS_DEFAULT_HARNESSES"
	EnvCredentialFile   = "CIRAK_PROJECTS_CREDENTIAL_FILE"
	EnvRegistryDir      = "CIRAK_PROJECTS_REGISTRY_DIR"
	EnvMaxProjects      = "CIRAK_PROJECTS_MAX_PROJECTS"
	EnvOnboardPerHour   = "CIRAK_PROJECTS_ONBOARD_PER_HOUR"
	// ADR-033 S2: the credential helper path and the clone bounds (section 4 and section 5).
	EnvCredentialHelper = "CIRAK_PROJECTS_CREDENTIAL_HELPER"
	// EnvPublishCredentialFile is the publishing key's file (publish.credential_file): the key for reading private projects must not hold the same value.
	EnvPublishCredentialFile = "CIRAK_PUBLISH_CREDENTIAL_FILE"
	EnvCloneMaxBytes         = "CIRAK_PROJECTS_CLONE_MAX_BYTES"
	EnvCloneTimeoutS         = "CIRAK_PROJECTS_CLONE_TIMEOUT_S"
	// ADR-033 S3: the projects whose OpenCode project configuration the operator trusts.
	EnvTrustProjectConfig = "CIRAK_PROJECTS_TRUST_PROJECT_CONFIG"
)

// The harness names a project may use.
const (
	HarnessOpenCode = "opencode"
	HarnessClaude   = "claudecode"
)

// Defaults and bounds of the caps (ADR-033 section 3: "projects.max_projects / projects.onboard_per_hour (caps)").
const (
	DefaultMaxProjects    = 50
	MaxMaxProjects        = 500
	DefaultOnboardPerHour = 10
	MaxOnboardPerHour     = 100
	// MaxRemoteInput bounds a remote as typed (section 3 "size").
	MaxRemoteInput = 200
	// MaxAllowOrgs bounds the organisation allowlist.
	MaxAllowOrgs = 32

	// The clone bounds (ADR-033 section 5: "a wall-clock timeout (default 10 minutes), a disk bound (projects.clone_max_bytes)").
	DefaultCloneMaxBytes int64 = 2 << 30
	MinCloneMaxBytes     int64 = 1 << 20
	MaxCloneMaxBytes     int64 = 100 << 30
	DefaultCloneTimeoutS       = 600
	MinCloneTimeoutS           = 10
	MaxCloneTimeoutS           = 3600
)

var (
	orgShape  = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,37}[a-z0-9])?$`)
	repoShape = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)
	nameShape = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	keyShape  = regexp.MustCompile(`^[A-Za-z0-9._:-]{8,128}$`)
	// helperShape: git runs a credential.helper value through the shell, so the helper path is confined to a closed character set (ADR-033 section 4).
	helperShape = regexp.MustCompile(`^/[A-Za-z0-9/._-]+$`)
)

// Remote is a validated repository: an allowlisted organisation and a repository name.
type Remote struct {
	Org  string
	Repo string
}

// String is the registry form, "<org>/<repo>".
func (r Remote) String() string { return r.Org + "/" + r.Repo }

// URL is the clone URL, BUILT from the validated parts as https://github.com/<org>/<repo>.git. It is never taken from the input.
func (r Remote) URL() string { return "https://github.com/" + r.Org + "/" + r.Repo + ".git" }

// ParseRemote is the one validation of a remote (ADR-033 section 3), shared by Chat and the console; every check fails closed. The input is exactly
// "<org>/<repo>" or "github.com/<org>/<repo>": first ONE optional leading "github.com/" is stripped (lower-case, nothing else is a prefix), then an
// optional ".git" suffix, then what is left must be exactly <org>/<repo> with one slash. The organisation is compared with the allowlist. No scheme,
// "@", ":", "?", "#", "%", backslash, space, control character, port or second slash can pass the shapes below, so file://, ssh://, ext::, git@host:,
// https://user:token@..., another host, a trailing-dot host and an upper-case organisation are all refused by construction.
func ParseRemote(in string, allow []string) (Remote, error) {
	if in == "" || len(in) > MaxRemoteInput {
		return Remote{}, errors.New("remote must be <org>/<repo> (at most 200 bytes)")
	}
	rest := strings.TrimPrefix(in, "github.com/")
	rest = strings.TrimSuffix(rest, ".git")
	org, repo, ok := strings.Cut(rest, "/")
	if !ok || strings.Contains(repo, "/") {
		return Remote{}, errors.New("remote must be <org>/<repo> with exactly one slash")
	}
	if !orgShape.MatchString(org) {
		return Remote{}, errors.New("remote organisation is not a valid lower-case GitHub organisation name")
	}
	if !repoShape.MatchString(repo) || repo == "." || repo == ".." {
		return Remote{}, errors.New("remote repository name is not valid")
	}
	for _, a := range allow {
		if a == org {
			return Remote{Org: org, Repo: repo}, nil
		}
	}
	return Remote{}, errors.New("remote organisation is not in projects.remote_allow")
}

// ValidName reports whether name is a valid project name: it becomes the directory <clone_root>/<name>, never a path from a request.
func ValidName(name string) error {
	if !nameShape.MatchString(name) || name == "." || name == ".." {
		return errors.New("name must match ^[a-z0-9][a-z0-9._-]{0,63}$")
	}
	return nil
}

// ValidKey reports whether an idempotency key has the shape of the other tools' keys (8 to 128 bytes of a closed set).
func ValidKey(key string) error {
	if !keyShape.MatchString(key) {
		return errors.New("idempotency key must be 8 to 128 characters of A-Z a-z 0-9 . _ : -")
	}
	return nil
}

// ParseHarnesses validates a harness list: a subset of opencode and claudecode that the process has enabled, without duplicates, order kept. An empty
// list is the caller's to default (defaults).
func ParseHarnesses(list []string, enabled map[string]bool) ([]string, error) {
	seen := map[string]bool{}
	out := make([]string, 0, len(list))
	for _, h := range list {
		if h != HarnessOpenCode && h != HarnessClaude {
			return nil, fmt.Errorf("harness %q is not one of opencode, claudecode", h)
		}
		if !enabled[h] {
			return nil, fmt.Errorf("harness %q is not enabled in this process", h)
		}
		if seen[h] {
			return nil, fmt.Errorf("harness %q is listed twice", h)
		}
		seen[h] = true
		out = append(out, h)
	}
	return out, nil
}

// Config is the validated projects configuration (ADR-033 section 3). It is file-only and immutable at runtime.
type Config struct {
	// RemoteAllow is the allowlist of GitHub ORGANISATION names (lower-case), never a URL.
	RemoteAllow []string
	// CloneRoot is the absolute directory the clones will live under (S2). S1 never writes there.
	CloneRoot string
	// DefaultHarnesses applies to a project registered without a harness list.
	DefaultHarnesses []string
	// CredentialFile is a REFERENCE to the read-only token file. Cirak never opens it (only the helper does); it is wired into the Claude deny list.
	CredentialFile string
	// CredentialHelper is the absolute path of the credential helper git runs for the allowlisted organisation (ADR-033 section 4). Empty means an
	// anonymous clone (public repositories). Confined to [A-Za-z0-9/._-] because git runs it through the shell.
	CredentialHelper string
	// KeyHelper is the helper of the key for reading private projects that the console set (CLONE-KEY): asked at every clone and fetch, "" while there is no usable key. The operator's
	// CredentialHelper, when set, wins over it.
	KeyHelper func() string
	// CloneMaxBytes aborts a clone whose destination passes it; CloneTimeout is the wall-clock bound of one clone (ADR-033 section 5).
	CloneMaxBytes int64
	CloneTimeout  time.Duration
	// RegistryDir is the 0700 directory that holds the registry file.
	RegistryDir string
	// MaxProjects and OnboardPerHour are the caps.
	MaxProjects    int
	OnboardPerHour int
	// TrustProjectConfig names the projects whose OpenCode project configuration the operator trusts (ADR-033 section 6).
	TrustProjectConfig []string
}

// EffectiveHelper is the credential helper of this clone or fetch: the operator's, else the one of the console's key for reading private projects, else none (an anonymous clone).
func (c *Config) EffectiveHelper() string {
	if c.CredentialHelper != "" {
		return c.CredentialHelper
	}
	if c.KeyHelper != nil {
		return c.KeyHelper()
	}
	return ""
}

// Trusts reports whether the operator marked the project trust_project_config in the configuration file.
func (c *Config) Trusts(name string) bool {
	return name != "" && slices.Contains(c.TrustProjectConfig, name)
}

// FromEnv validates the projects configuration from the environment strings the file keys resolve to. It returns a nil Config when no projects key is
// set (the feature is absent and the tool set is unchanged). A partial configuration is a refusal, never "start without it": the allowlist, the clone
// root and the registry directory are all required together.
func FromEnv(env func(string) string) (*Config, error) {
	names := []string{EnvRemoteAllow, EnvCloneRoot, EnvDefaultHarnesses, EnvCredentialFile, EnvRegistryDir, EnvMaxProjects, EnvOnboardPerHour,
		EnvCredentialHelper, EnvCloneMaxBytes, EnvCloneTimeoutS, EnvTrustProjectConfig}
	set := false
	for _, n := range names {
		if env(n) != "" {
			set = true
		}
	}
	if !set {
		return nil, nil
	}
	c := &Config{MaxProjects: DefaultMaxProjects, OnboardPerHour: DefaultOnboardPerHour, CloneMaxBytes: DefaultCloneMaxBytes,
		CloneTimeout: DefaultCloneTimeoutS * time.Second}
	var err error
	if c.RemoteAllow, err = parseOrgs(env(EnvRemoteAllow)); err != nil {
		return nil, fmt.Errorf("%s: %w", EnvRemoteAllow, err)
	}
	if len(c.RemoteAllow) == 0 {
		return nil, fmt.Errorf("%s is required when any projects key is set: the allowlist of organisations", EnvRemoteAllow)
	}
	for _, p := range []struct {
		env string
		dst *string
	}{{EnvCloneRoot, &c.CloneRoot}, {EnvRegistryDir, &c.RegistryDir}, {EnvCredentialFile, &c.CredentialFile}} {
		v := env(p.env)
		if v == "" {
			continue
		}
		if err := absClean(v); err != nil {
			return nil, fmt.Errorf("%s: %w", p.env, err)
		}
		*p.dst = v
	}
	if c.CloneRoot == "" {
		return nil, fmt.Errorf("%s is required when any projects key is set", EnvCloneRoot)
	}
	if c.RegistryDir == "" {
		return nil, fmt.Errorf("%s is required when any projects key is set", EnvRegistryDir)
	}
	if v := env(EnvDefaultHarnesses); v != "" {
		for _, h := range strings.Split(v, ",") {
			h = strings.TrimSpace(h)
			if h != HarnessOpenCode && h != HarnessClaude {
				return nil, fmt.Errorf("%s: %q is not one of opencode, claudecode", EnvDefaultHarnesses, h)
			}
			c.DefaultHarnesses = append(c.DefaultHarnesses, h)
		}
	}
	if len(c.DefaultHarnesses) == 0 {
		c.DefaultHarnesses = []string{HarnessOpenCode}
	}
	if c.MaxProjects, err = intIn(env(EnvMaxProjects), DefaultMaxProjects, 1, MaxMaxProjects); err != nil {
		return nil, fmt.Errorf("%s: %w", EnvMaxProjects, err)
	}
	if c.OnboardPerHour, err = intIn(env(EnvOnboardPerHour), DefaultOnboardPerHour, 1, MaxOnboardPerHour); err != nil {
		return nil, fmt.Errorf("%s: %w", EnvOnboardPerHour, err)
	}
	if v := env(EnvCloneMaxBytes); v != "" {
		n, perr := strconv.ParseInt(v, 10, 64)
		if perr != nil || n < MinCloneMaxBytes || n > MaxCloneMaxBytes {
			return nil, fmt.Errorf("%s: must be an integer from %d to %d", EnvCloneMaxBytes, MinCloneMaxBytes, MaxCloneMaxBytes)
		}
		c.CloneMaxBytes = n
	}
	secs, err := intIn(env(EnvCloneTimeoutS), DefaultCloneTimeoutS, MinCloneTimeoutS, MaxCloneTimeoutS)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", EnvCloneTimeoutS, err)
	}
	c.CloneTimeout = time.Duration(secs) * time.Second
	if c.TrustProjectConfig, err = parseTrust(env(EnvTrustProjectConfig)); err != nil {
		return nil, fmt.Errorf("%s: %w", EnvTrustProjectConfig, err)
	}
	if h := env(EnvCredentialHelper); h != "" {
		if err := ValidHelperPath(h); err != nil {
			return nil, fmt.Errorf("%s: %w", EnvCredentialHelper, err)
		}
		if c.CredentialFile == "" {
			return nil, fmt.Errorf("%s needs %s: the token file the helper reads must be named so the Claude deny list covers it", EnvCredentialHelper, EnvCredentialFile)
		}
		c.CredentialHelper = h
	}
	return c, nil
}

// ValidHelperPath validates a credential helper path at configuration load: git executes the value through the shell, so the path is absolute, clean and
// made only of [A-Za-z0-9/._-] (a space or any metacharacter refuses to start). "No shell" in ADR-033 means no shell in Cirak's own argv; this is the one
// shell git uses, and it only ever sees this constrained path.
func ValidHelperPath(p string) error {
	if err := absClean(p); err != nil {
		return err
	}
	if !helperShape.MatchString(p) {
		return errors.New("the credential helper path may contain only A-Z a-z 0-9 / . _ - (git runs it through the shell)")
	}
	return nil
}

func parseOrgs(v string) ([]string, error) {
	if v == "" {
		return nil, nil
	}
	seen := map[string]bool{}
	var out []string
	for _, o := range strings.Split(v, ",") {
		o = strings.TrimSpace(o)
		if !orgShape.MatchString(o) {
			return nil, fmt.Errorf("%q is not a lower-case GitHub organisation name (an organisation, never a URL)", o)
		}
		if seen[o] {
			return nil, fmt.Errorf("%q is listed twice", o)
		}
		seen[o] = true
		out = append(out, o)
	}
	if len(out) > MaxAllowOrgs {
		return nil, fmt.Errorf("at most %d organisations", MaxAllowOrgs)
	}
	sort.Strings(out)
	return out, nil
}

// parseTrust reads projects.trust_project_config: a comma-separated list of project NAMES (the one name shape, so a path or a pattern can never match), no
// duplicate, no empty element, at most projects.max_projects' ceiling. The list is file-only: no tool and no console field can change it (ADR-033 section 6).
func parseTrust(v string) ([]string, error) {
	if v == "" {
		return nil, nil
	}
	seen := map[string]bool{}
	var out []string
	for _, n := range strings.Split(v, ",") {
		n = strings.TrimSpace(n)
		if err := ValidName(n); err != nil {
			return nil, fmt.Errorf("%q: %w", n, err)
		}
		if seen[n] {
			return nil, fmt.Errorf("%q is listed twice", n)
		}
		seen[n] = true
		out = append(out, n)
	}
	if len(out) > MaxMaxProjects {
		return nil, fmt.Errorf("at most %d project names", MaxMaxProjects)
	}
	sort.Strings(out)
	return out, nil
}

func absClean(p string) error {
	if strings.ContainsAny(p, "\x00\n\r") || !filepath.IsAbs(p) || filepath.Clean(p) != p {
		return errors.New("must be an absolute, clean path")
	}
	return nil
}

func intIn(v string, def, lo, hi int) (int, error) {
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < lo || n > hi {
		return 0, fmt.Errorf("must be an integer from %d to %d", lo, hi)
	}
	return n, nil
}
