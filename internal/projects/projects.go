// Package projects is the project registry of ADR-033 (D55), slice S1: the configuration, the one validation function every project input passes, the
// Bridge-owned registry file and the read-only listing. It clones nothing, opens no network connection and never opens the credential file: those are the
// later slices (S2 and after). A remote is never taken from the input: the clone URL is BUILT here from the validated organisation and repository.
package projects

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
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
)

var (
	orgShape  = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,37}[a-z0-9])?$`)
	repoShape = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)
	nameShape = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	keyShape  = regexp.MustCompile(`^[A-Za-z0-9._:-]{8,128}$`)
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
	// CredentialFile is a REFERENCE to the read-only token file. S1 never opens it; S2 wires it into the Claude deny list.
	CredentialFile string
	// RegistryDir is the 0700 directory that holds the registry file.
	RegistryDir string
	// MaxProjects and OnboardPerHour are the caps.
	MaxProjects    int
	OnboardPerHour int
}

// FromEnv validates the projects configuration from the environment strings the file keys resolve to. It returns a nil Config when no projects key is
// set (the feature is absent and the tool set is unchanged). A partial configuration is a refusal, never "start without it": the allowlist, the clone
// root and the registry directory are all required together.
func FromEnv(env func(string) string) (*Config, error) {
	names := []string{EnvRemoteAllow, EnvCloneRoot, EnvDefaultHarnesses, EnvCredentialFile, EnvRegistryDir, EnvMaxProjects, EnvOnboardPerHour}
	set := false
	for _, n := range names {
		if env(n) != "" {
			set = true
		}
	}
	if !set {
		return nil, nil
	}
	c := &Config{MaxProjects: DefaultMaxProjects, OnboardPerHour: DefaultOnboardPerHour}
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
	return c, nil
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
