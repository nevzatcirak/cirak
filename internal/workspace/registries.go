package workspace

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// ADR-038 A1 RG1 (section 3.5, D84 item 4 as corrected): the registry configuration. Validation only: nothing here pulls, dials or reads a credential.
//
//   - `workspace.registry_allow` is the global allowlist: the hosts of the global registries (Docker Hub, ghcr.io, mcr.microsoft.com, ...) a workspace image may
//     come from. Absent means no restriction: global registries stay usable as before.
//   - `workspace.own_registries` names the operator's own registries, each an additional trusted source (never a gate: an image of a global registry does not
//     have to come through it), with an optional Bridge-side credential FILE reference. A credential value is never a field, and the refusal never repeats one.
//   - Every image is referenced by digest (validImage), and every registry is reached over TLS: there is no insecure switch (DESIGN-QUESTION in the ADR).
//   - No registry product is named or assumed.
const (
	EnvRegistryAllow = "CIRAK_WORKSPACE_REGISTRY_ALLOW"
	EnvOwnRegistries = "CIRAK_WORKSPACE_OWN_REGISTRIES"

	maxRegistryAllow  = 32
	maxOwnHosts       = 8
	maxCredentialSize = 4096
	dockerHubHost     = "docker.io"
)

// OwnRegistry is one registry of the operator's own: its host (with an optional port) and the Bridge-side credential file that holds its pull credential ("" means an
// anonymous pull). The file is checked by its mode and owner and never opened here.
type OwnRegistry struct {
	Host           string
	CredentialFile string
}

var registryHost = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,61}[a-z0-9])?(:[0-9]{1,5})?$`)

func validRegistryHost(h string) bool {
	if !registryHost.MatchString(h) || strings.Contains(h, "..") {
		return false
	}
	if i := strings.IndexByte(h, ':'); i >= 0 {
		p, err := strconv.Atoi(h[i+1:])
		if err != nil || p < 1 || p > 65535 {
			return false
		}
	}
	return true
}

// parseRegistryAllow reads the comma list of hosts: distinct, lower case, no scheme, path or userinfo.
func parseRegistryAllow(v string) ([]string, error) {
	if v == "" {
		return nil, nil
	}
	parts := strings.Split(v, ",")
	if len(parts) > maxRegistryAllow {
		return nil, errors.New("workspace.registry_allow lists at most 32 hosts")
	}
	seen := map[string]bool{}
	for _, h := range parts {
		if !validRegistryHost(h) || seen[h] {
			return nil, errors.New("workspace.registry_allow must be distinct lower-case registry hosts (host or host:port; no scheme, path or user)")
		}
		seen[h] = true
	}
	return parts, nil
}

// parseOwnRegistries reads the JSON array text: objects with the closed keys host and credential_file. An unknown key (so password, token, insecure, ...) is
// refused by name class only: the message never repeats a value.
func parseOwnRegistries(v string) ([]OwnRegistry, error) {
	if v == "" {
		return nil, nil
	}
	const shape = "workspace.own_registries must be a JSON array of 1 to 8 objects {\"host\": \"<host[:port]>\", \"credential_file\": \"<absolute path>\"} (a credential is only ever a file reference; TLS is required)"
	dec := json.NewDecoder(bytes.NewReader([]byte(v)))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('[') {
		return nil, errors.New(shape)
	}
	var out []OwnRegistry
	seen := map[string]bool{}
	for dec.More() {
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, errors.New(shape)
		}
		m, err := strictObject(raw, []string{"host", "credential_file"}, false)
		if err != nil {
			return nil, errors.New(shape + ": " + err.Error())
		}
		var o OwnRegistry
		if err := field(m, "host", &o.Host); err != nil || !validRegistryHost(o.Host) || seen[o.Host] {
			return nil, errors.New("workspace.own_registries: host must be a distinct lower-case registry host (host or host:port; no scheme or path)")
		}
		seen[o.Host] = true
		if _, ok := m["credential_file"]; ok {
			if err := field(m, "credential_file", &o.CredentialFile); err != nil || !cleanAbs(o.CredentialFile) || len(o.CredentialFile) > 255 {
				return nil, errors.New("workspace.own_registries: credential_file must be an absolute, clean path to a file (never the credential itself)")
			}
		}
		if len(out) == maxOwnHosts {
			return nil, errors.New(shape)
		}
		out = append(out, o)
	}
	if _, err := dec.Token(); err != nil {
		return nil, errors.New(shape)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) || len(out) == 0 {
		return nil, errors.New(shape)
	}
	return out, nil
}

// checkRegistrySettings is the cross-check of the two keys with each other and with the provider.
func checkRegistrySettings(s Settings) error {
	if len(s.RegistryAllow) == 0 && len(s.OwnRegistries) == 0 {
		return nil
	}
	if s.Provider != "docker" {
		return errors.New("workspace.registry_allow and workspace.own_registries are only for workspace.provider docker")
	}
	global := map[string]bool{}
	for _, h := range s.RegistryAllow {
		global[h] = true
	}
	for _, o := range s.OwnRegistries {
		if global[o.Host] {
			return errors.New("workspace.own_registries: " + o.Host + " is also in workspace.registry_allow: a host is either a global registry or one of your own")
		}
	}
	return nil
}

// CheckOwnRegistryCredentials checks each credential FILE reference: a regular file (not a link, not a directory) of the process user, no access for group or others,
// 1 to 4096 bytes. It never opens the file: the content is read by the pull step, never here, and no message carries it.
// owner reports the uid of a file (the caller passes its platform function: this package imports no syscall).
func CheckOwnRegistryCredentials(s Settings, uid uint32, owner func(fs.FileInfo) (uint32, bool)) error {
	for _, o := range s.OwnRegistries {
		p := o.CredentialFile
		if p == "" {
			continue
		}
		fi, err := os.Lstat(p)
		switch {
		case err != nil:
			return fmt.Errorf("workspace.own_registries: the credential file of %s cannot be inspected: %v", o.Host, unwrap(err))
		case !fi.Mode().IsRegular():
			return fmt.Errorf("workspace.own_registries: the credential file of %s (%s) is not a regular file (a link or a directory is refused)", o.Host, p)
		case fi.Mode().Perm()&0o177 != 0:
			return fmt.Errorf("workspace.own_registries: the credential file of %s (%s) must be mode 0600 or 0400, not %04o", o.Host, p, fi.Mode().Perm())
		case fi.Size() < 1 || fi.Size() > maxCredentialSize:
			return fmt.Errorf("workspace.own_registries: the credential file of %s (%s) must be 1 to %d bytes", o.Host, p, maxCredentialSize)
		}
		if u, ok := owner(fi); !ok || u != uid {
			return fmt.Errorf("workspace.own_registries: the credential file of %s (%s) is not owned by uid %d", o.Host, p, uid)
		}
	}
	return nil
}

func unwrap(err error) error {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

// OwnAllowed is one own repository a template may pull from: the host, the repository path prefix and the Bridge-side credential reference of the host.
type OwnAllowed struct {
	Host           string
	Repo           string
	CredentialFile string
}

// Effective is what one template may reach (3.5). Global says whether global registries are reachable at all; GlobalHosts is the allowlist (nil means no
// restriction); Own are the own repositories the template names. A host that is configured as one of the operator's own is never reached as a "global" one.
type Effective struct {
	Global      bool
	GlobalHosts []string
	Own         []OwnAllowed
	ownHosts    map[string]bool
}

// EffectiveRegistries is the effective allowlist of one template. A template without `registries` (format 1 or absent) reaches the global registries as before and no
// own one; `registries.own` entries must name a host of workspace.own_registries.
func (s Settings) EffectiveRegistries(t Template) (Effective, error) {
	e := Effective{Global: true, ownHosts: map[string]bool{}}
	if len(s.RegistryAllow) > 0 {
		e.GlobalHosts = append([]string{}, s.RegistryAllow...)
	}
	cred := map[string]string{}
	for _, o := range s.OwnRegistries {
		e.ownHosts[o.Host] = true
		cred[o.Host] = o.CredentialFile
	}
	if t.Registries == nil {
		return e, nil
	}
	e.Global = t.Registries.Global
	for _, entry := range t.Registries.Own {
		host, repo, _ := strings.Cut(entry, "/")
		if !e.ownHosts[host] {
			return Effective{}, fmt.Errorf("registries.own names %s, which is not in workspace.own_registries", host)
		}
		e.Own = append(e.Own, OwnAllowed{Host: host, Repo: repo, CredentialFile: cred[host]})
	}
	return e, nil
}

// imageHost splits an image name (before the digest) into its registry host and repository path: the first component is a host when it has a dot or a port or is
// localhost; otherwise the image is on Docker Hub.
func imageHost(name string) (host, path string) {
	first, rest, ok := strings.Cut(name, "/")
	if ok && (strings.ContainsAny(first, ".:") || first == "localhost") {
		return first, rest
	}
	return dockerHubHost, name
}

// CheckImage says where an image may come from ("own" or "global") or refuses it. The image must be pinned by digest (name@sha256:<64 hex>, no tag) and its
// registry must be one the template reaches.
func (e Effective) CheckImage(image string) (string, error) {
	if !validImage(image) {
		return "", errors.New("image must be pinned by digest: name@sha256:<64 lower-case hex>")
	}
	host, path := imageHost(image[:strings.Index(image, "@")])
	for _, o := range e.Own {
		if o.Host == host && (path == o.Repo || strings.HasPrefix(path, o.Repo+"/")) {
			return "own", nil
		}
	}
	if e.ownHosts[host] {
		return "", fmt.Errorf("image %s: the template does not list that repository of the own registry %s", image, host)
	}
	if !e.Global {
		return "", fmt.Errorf("image %s: the template does not reach global registries (registries.global is not true)", image)
	}
	if e.GlobalHosts != nil {
		if !contains(e.GlobalHosts, host) {
			return "", fmt.Errorf("image %s: the registry %s is not in workspace.registry_allow", image, host)
		}
	}
	return "global", nil
}

func contains(l []string, v string) bool {
	for _, x := range l {
		if x == v {
			return true
		}
	}
	return false
}

// CheckTemplateRegistries checks every template of the file against the registry configuration: its own registries are configured, and its image comes from a
// registry it reaches. It is validation only (no pull). A nil file is nothing to check.
func CheckTemplateRegistries(s Settings, ts *Templates) error {
	if ts == nil {
		return nil
	}
	for _, name := range ts.Names() {
		t, _ := ts.Lookup(name)
		e, err := s.EffectiveRegistries(t)
		if err != nil {
			return fmt.Errorf("template %q: %v", name, err)
		}
		if t.Image == "" {
			continue
		}
		if _, err := e.CheckImage(t.Image); err != nil {
			return fmt.Errorf("template %q: %v", name, err)
		}
	}
	return nil
}
