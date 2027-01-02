package workspace

import (
	"errors"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// The environment names of the five ADR-038 section 6.6 keys of the config file (workspace.provider, workspace.templates_file, workspace.state_dir,
// workspace.artifact_dir, workspace.docker.host); the schema of internal/config carries the same names (a test pins that).
const (
	EnvProvider      = "CIRAK_WORKSPACE_PROVIDER"
	EnvTemplatesFile = "CIRAK_WORKSPACE_TEMPLATES_FILE"
	EnvStateDir      = "CIRAK_WORKSPACE_STATE_DIR"
	EnvArtifactDir   = "CIRAK_WORKSPACE_ARTIFACT_DIR"
	EnvDockerHost    = "CIRAK_WORKSPACE_DOCKER_HOST"
	// EnvDockerMode (DOCKER-1 DF-2, ADR-038 A17 2.4) is workspace.docker.mode: "rootless" (the default: the socket is the rootless daemon's own, accepted by its access list) or "filtered" (the
	// socket is the filter's, accepted by its owner and its identity answer). Docker provider only.
	EnvDockerMode = "CIRAK_WORKSPACE_DOCKER_MODE"
	// EnvDockerStateVolume and EnvDockerAppsVolume (DOCKER-1b, ADR-038 A17 2.2a) are workspace.docker.state_volume and workspace.docker.apps_volume: volume mode, for a daemon that runs as root.
	// The state tree is the named volume the Bridge's container mounts at workspace.state_dir, and the parts directory the other one; no path of the host is ever named. Filtered mode only.
	EnvDockerStateVolume = "CIRAK_WORKSPACE_DOCKER_STATE_VOLUME"
	EnvDockerAppsVolume  = "CIRAK_WORKSPACE_DOCKER_APPS_VOLUME"
	// EnvDockerDaemonUID (D189, DQ-R2482-1) is workspace.docker.daemon_uid: the uid of the Docker daemon behind the filter, the operator's word and never the filter's own; required with the filtered mode.
	EnvDockerDaemonUID = "CIRAK_WORKSPACE_DOCKER_DAEMON_UID"
	// EnvDockerUIDMap (D256, TRIAL-FIX-8) is workspace.docker.uid_map: the daemon's user map as the OPERATOR states it, lines of `inside outside count` joined by `;` (the text of /proc/<pid>/uid_map of the
	// daemon's process). Cirak in a container cannot read that file (another PID namespace, a filter in between), so the map is the operator's word, as the daemon's uid is (D189); the provider proves it on the
	// first workspace. Only with workspace.docker.mode filtered in the bind mode; its shape is checked by docker.ParseUIDMapText.
	EnvDockerUIDMap = "CIRAK_WORKSPACE_DOCKER_UID_MAP"
	// EnvAppsDir (WIRE-1a, task #1508) is the sixth key: the operator's directory of Cirak's parts (ADR-038 A1 VP1), optional with the docker provider.
	EnvAppsDir = "CIRAK_WORKSPACE_APPS_DIR"
	// EnvProfileSecrets (SECRETS-KEY, task #1592, D98) is the seventh key, workspace.profile_secrets: "1" opens the secrets gate of ADR-038 A2 section 5, "0" or unset keeps it
	// closed. Docker provider only.
	EnvProfileSecrets = "CIRAK_WORKSPACE_PROFILE_SECRETS"
	// EnvEgressProxyImage (EGRESS-CLAUDE, task #1700, D106) is the eighth key, workspace.egress_proxy_image: the egress proxy's image, pinned by digest. A workspace whose template has
	// a harness that calls a model (`claudecode` or `opencode`) reaches the model's API only through it, so the docker provider needs it.
	EnvEgressProxyImage = "CIRAK_WORKSPACE_EGRESS_PROXY_IMAGE"
	// EnvDefaultTemplate (ADR-022 A1 WP1, task #1810, D117) is workspace.default_template: the template of a workspace that Chat binds to a cloned project, which names none
	// (a template is not Chat's choice). Unset in the product: Chat then opens only projects that are already bound. Docker provider only.
	EnvDefaultTemplate = "CIRAK_WORKSPACE_DEFAULT_TEMPLATE"
	// EnvCodeServerExecRelay (CS2-START, ADR-038 A1 CS2) is the ninth key, workspace.code_server_exec_relay: "1" lets the editor of a workspace whose template has `apps.code_server` be
	// started on the first connection and reached through the wrapper's relay exec; "0" or unset keeps it closed. Docker provider only.
	EnvCodeServerExecRelay = "CIRAK_WORKSPACE_CODE_SERVER_EXEC_RELAY"
	// EnvOpenCodeInWorkspaces (OC-C1, ADR-038 A19 part 3) is workspace.opencode_in_workspaces: "1" lets a template with the `opencode` harness and `apps.opencode` run OpenCode in its container and be reached
	// through the wrapper's relay exec; "0" or unset keeps it refused (workspace_opencode_not_wired, D95 item 3). Docker provider only; needs the egress proxy's image.
	EnvOpenCodeInWorkspaces = "CIRAK_WORKSPACE_OPENCODE_IN_WORKSPACES"
	// EnvHostMemoryMiB (LIMITS-1, ADR-022 A2 section 5.4) is workspace.host_memory_mib: the most the memory limits of the running workspaces may add up to, in MiB. Unset: three quarters of
	// the host's memory, read at start-up. Docker provider only.
	EnvHostMemoryMiB = "CIRAK_WORKSPACE_HOST_MEMORY_MIB"
	// EnvHostDiskGiB (SPLIT-1, ADR-022 A2 section 5.4) is workspace.host_disk_gib: the most the disk_gib of the workspaces that are not deleted may add up to, in GiB. Unset: the size of
	// the state directory's file system less 10 GiB, read at start-up. Not counted under an xfs project quota (the quota is the bound). Docker provider only.
	EnvHostDiskGiB = "CIRAK_WORKSPACE_HOST_DISK_GIB"
	// EnvStartMinFreeGiB (START-SPACE, task #2505, ADR-038 7.6) is workspace.start_min_free_gib: the free space a Start of an existing workspace needs, in GiB, 1 to 64; unset it is 2. A Create
	// keeps the larger of 10 GiB and twice the workspace's disk. Docker provider only.
	EnvStartMinFreeGiB = "CIRAK_WORKSPACE_START_MIN_FREE_GIB"
	// The keys of the kubernetes provider (K8S-6, task #2660, ADR-038 A16). workspace.kubernetes.parts_image is Cirak's parts as an OCI image pinned by digest (D201: the wrapper and
	// the CLI, and the witness); parts_copy "1" copies them by an init container where the cluster has no image volumes; storage_class and runtime_class name the claim's class and the
	// pods' runtime class. The API server, its CA and the token are the pod's service account, never a key (A16 section 4: Cirak runs in the cluster).
	EnvKubernetesPartsImage   = "CIRAK_WORKSPACE_KUBERNETES_PARTS_IMAGE"
	EnvKubernetesPartsCopy    = "CIRAK_WORKSPACE_KUBERNETES_PARTS_COPY"
	EnvKubernetesStorageClass = "CIRAK_WORKSPACE_KUBERNETES_STORAGE_CLASS"
	EnvKubernetesRuntimeClass = "CIRAK_WORKSPACE_KUBERNETES_RUNTIME_CLASS"
)

// Settings are the validated workspace keys. Absent means the host provider and nothing else.
type Settings struct {
	Provider      string
	TemplatesFile string
	StateDir      string
	ArtifactDir   string
	DockerHost    string
	DockerMode    string // workspace.docker.mode: rootless (the default) or filtered
	// DockerStateVolume and DockerAppsVolume are volume mode (DOCKER-1b); empty: the bind mode.
	DockerStateVolume, DockerAppsVolume string
	// DockerDaemonUID is workspace.docker.daemon_uid (D189): the daemon's uid in the filtered mode, 0 when not set.
	DockerDaemonUID uint32
	// DockerUIDMap is workspace.docker.uid_map (D256): the daemon's user map as the operator states it, "" when not set (the map is then read from /proc, as before).
	DockerUIDMap string
	// AppsDir is the host directory of Cirak's parts volume (VP1): bin/cirak-ws-run, bin/claude and the other apps, pinned by digest in the template. Empty: no workspace
	// gets apps, and a Claude run in a workspace is refused with the closed reason apps_volume.
	AppsDir string
	// ProfileGate is workspace.profile_secrets (D98): the secrets gate of A2 section 5 is open. Default false. The operator turns it on only after the two probes of the W7 runbook
	// have passed on the host.
	ProfileGate bool
	// EgressProxyImage is workspace.egress_proxy_image (D106): name@sha256:<64 hex>. Empty: no proxy, and CheckEgressProxy refuses a docker start that has a template to serve.
	EgressProxyImage string
	// DefaultTemplate is workspace.default_template (ADR-022 A1, D117): a template name of the templates file, or empty (the product's default). A name other than `untrusted` is the
	// operator's statement that he trusts the build files of every project under projects.remote_allow (config check says so).
	DefaultTemplate string
	// KubernetesPartsImage, KubernetesPartsCopy, KubernetesStorageClass and KubernetesRuntimeClass are the kubernetes provider's keys (K8S-6).
	KubernetesPartsImage                           string
	KubernetesPartsCopy                            bool
	KubernetesStorageClass, KubernetesRuntimeClass string
	// CodeServerExecRelay is workspace.code_server_exec_relay (CS2): the editor is reachable. Default false.
	CodeServerExecRelay bool
	// OpenCodeInWorkspaces is workspace.opencode_in_workspaces (OC-C1): OpenCode runs in a workspace's container. Default false.
	OpenCodeInWorkspaces bool
	// HostMemoryMiB is workspace.host_memory_mib (LIMITS-1): zero means "not set": the Bridge then takes three quarters of the host's memory (HostMemoryDefault).
	HostMemoryMiB int
	// HostDiskGiB is workspace.host_disk_gib (SPLIT-1): zero means "not set": the Bridge then takes the state directory's file system size less 10 GiB (HostDiskDefault).
	HostDiskGiB int
	// StartMinFreeGiB is workspace.start_min_free_gib (START-SPACE): zero means "not set": a Start then needs 2 GiB free (docker.DefaultStartMinFreeGiB).
	StartMinFreeGiB int
	// ADR-038 A1 RG1: the global registry allowlist (nil: no restriction) and the operator's own registries.
	RegistryAllow []string
	OwnRegistries []OwnRegistry
}

// The bounds of workspace.host_memory_mib: 256 MiB to 16 TiB.
const (
	MinHostMemoryMiB = 256
	MaxHostMemoryMiB = 16 << 20
)

// The bounds of workspace.start_min_free_gib (START-SPACE): 1 GiB to 64 GiB.
const (
	MinStartMinFreeGiB = 1
	MaxStartMinFreeGiB = 64
)

// The bounds of workspace.host_disk_gib: 1 GiB to 1 PiB.
const (
	MinHostDiskGiB = 1
	MaxHostDiskGiB = 1 << 20
)

// HostDiskDefault is the disk bound when workspace.host_disk_gib is not set: the state directory's file system size (fsGiB, read at start-up) less 10 GiB, and never less than the smallest
// bound a key may name.
func HostDiskDefault(fsGiB int) int {
	if n := fsGiB - 10; n >= MinHostDiskGiB {
		return n
	}
	return MinHostDiskGiB
}

// HostMemoryDefault is the memory bound when workspace.host_memory_mib is not set: three quarters of the host's memory (hostMiB, read at start-up), and never less than the smallest
// bound a key may name.
func HostMemoryDefault(hostMiB int) int {
	if n := hostMiB * 3 / 4; n >= MinHostMemoryMiB {
		return n
	}
	return MinHostMemoryMiB
}

var defaultTemplatePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

var egressImagePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._:/-]{0,200}@sha256:[0-9a-f]{64}$`)

// ValidEgressProxyImage says v is an image pinned by digest, name@sha256:<64 hex>: the shape workspace.egress_proxy_image takes (container-init checks it before it writes the configuration).
func ValidEgressProxyImage(v string) bool { return egressImagePattern.MatchString(v) }

// CheckEgressProxy is the start-time refusal of D106: with the docker provider, a template whose harness calls a model needs the egress proxy (a workspace network is internal, so
// without it the run could only fail inside with the CLI's own API error). Without a templates file there is nothing to serve.
func CheckEgressProxy(s Settings, t *Templates) error {
	if s.Provider != "docker" || s.EgressProxyImage != "" || t == nil {
		return nil
	}
	for _, name := range t.Names() {
		tpl, _ := t.Lookup(name)
		for _, h := range tpl.Harnesses {
			if h == "claudecode" || h == "opencode" {
				return errors.New("workspace.egress_proxy_image is required: template " + name + " runs " + h + ", which reaches its model's API only through the egress proxy; " +
					"set the image pinned by digest (name@sha256:<64 hex>; deploy/cirak-egress-proxy builds one, docs/runbooks/ADR-038-W7-live-check.md section 2.1b says how)")
			}
		}
	}
	return nil
}

// CheckDefaultTemplate is the start-time cross-check of workspace.default_template: it must name a template of the templates file (a name that is not there would make every Chat
// bind fail late). Unset passes. Without a templates file there is nothing to name.
func CheckDefaultTemplate(s Settings, t *Templates) error {
	if s.DefaultTemplate == "" {
		return nil
	}
	if t == nil {
		return errors.New("workspace.default_template needs workspace.templates_file")
	}
	if _, ok := t.Lookup(s.DefaultTemplate); !ok {
		return errors.New("workspace.default_template names a template that is not in workspace.templates_file")
	}
	return nil
}

// DefaultTemplateTrustsBuildFiles says whether the key, when set, is the operator's trust statement about build files: every template but `untrusted` reads a project's own
// devcontainer.json, Dockerfile and hooks (ADR-022 A1 section 4). The configuration check warns on it.
func DefaultTemplateTrustsBuildFiles(s Settings) bool {
	return s.DefaultTemplate != "" && !IsUntrusted(s.DefaultTemplate)
}

// The two daemon modes (ADR-038 A17 2.4).
const (
	DockerModeRootless = "rootless"
	DockerModeFiltered = "filtered"
)

var volumeName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)

var dockerSocketPath = regexp.MustCompile(`^/[A-Za-z0-9._/@+-]+$`)

// SettingsFromEnv validates the keys. A key that is set is checked whatever the provider; docker needs the four others; kubernetes is refused until K1
// exists; workspace.docker.host is the unix:// socket of the rootless daemon (never the rootful /var/run/docker.sock), and only with the docker provider.
// The socket's owner is W2's check.
func SettingsFromEnv(env func(string) string) (Settings, error) {
	s := Settings{Provider: env(EnvProvider), TemplatesFile: env(EnvTemplatesFile), StateDir: env(EnvStateDir), ArtifactDir: env(EnvArtifactDir), DockerHost: env(EnvDockerHost), DockerMode: env(EnvDockerMode), DockerStateVolume: env(EnvDockerStateVolume), DockerAppsVolume: env(EnvDockerAppsVolume), AppsDir: env(EnvAppsDir)}
	switch s.Provider {
	case "":
		s.Provider = DefaultKind
	case "host", "docker", "kubernetes":
	default:
		return Settings{}, errors.New("workspace.provider must be host, docker or kubernetes")
	}
	if err := kubernetesSettings(&s, env); err != nil {
		return Settings{}, err
	}
	for _, p := range []struct{ key, v string }{{"workspace.templates_file", s.TemplatesFile}, {"workspace.state_dir", s.StateDir}, {"workspace.artifact_dir", s.ArtifactDir}, {"workspace.apps_dir", s.AppsDir}} {
		if p.v != "" && !cleanAbs(p.v) {
			return Settings{}, errors.New(p.key + " must be an absolute, clean path")
		}
	}
	if v := env(EnvEgressProxyImage); v != "" {
		if s.Provider != "docker" && s.Provider != "kubernetes" {
			return Settings{}, errors.New("workspace.egress_proxy_image is only for workspace.provider docker or kubernetes")
		}
		if !egressImagePattern.MatchString(v) {
			return Settings{}, errors.New("workspace.egress_proxy_image must be an image pinned by digest: name@sha256:<64 hex>")
		}
		s.EgressProxyImage = v
	}
	if v := env(EnvDefaultTemplate); v != "" {
		if s.Provider != "docker" && s.Provider != "kubernetes" {
			return Settings{}, errors.New("workspace.default_template is only for workspace.provider docker or kubernetes")
		}
		if !defaultTemplatePattern.MatchString(v) {
			return Settings{}, errors.New("workspace.default_template must be a template name: a lower-case letter, then at most 31 of a-z 0-9 _ -")
		}
		s.DefaultTemplate = v
	}
	switch env(EnvProfileSecrets) {
	case "", "0":
	case "1":
		if s.Provider != "docker" {
			return Settings{}, errors.New("workspace.profile_secrets is only for workspace.provider docker")
		}
		s.ProfileGate = true
	default:
		return Settings{}, errors.New("workspace.profile_secrets must be 1 or 0")
	}
	switch env(EnvCodeServerExecRelay) {
	case "", "0":
	case "1":
		if s.Provider != "docker" {
			return Settings{}, errors.New("workspace.code_server_exec_relay is only for workspace.provider docker")
		}
		s.CodeServerExecRelay = true
	default:
		return Settings{}, errors.New("workspace.code_server_exec_relay must be 1 or 0")
	}
	switch env(EnvOpenCodeInWorkspaces) {
	case "", "0":
	case "1":
		if s.Provider != "docker" {
			return Settings{}, errors.New("workspace.opencode_in_workspaces is only for workspace.provider docker")
		}
		if env(EnvEgressProxyImage) == "" {
			return Settings{}, errors.New("workspace.opencode_in_workspaces needs workspace.egress_proxy_image: a workspace reaches its model only through the egress proxy (D106)")
		}
		s.OpenCodeInWorkspaces = true
	default:
		return Settings{}, errors.New("workspace.opencode_in_workspaces must be 1 or 0")
	}
	if v := env(EnvHostMemoryMiB); v != "" {
		if s.Provider != "docker" {
			return Settings{}, errors.New("workspace.host_memory_mib is only for workspace.provider docker")
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < MinHostMemoryMiB || n > MaxHostMemoryMiB {
			return Settings{}, errors.New("workspace.host_memory_mib must be a whole number of MiB from " + strconv.Itoa(MinHostMemoryMiB) + " to " + strconv.Itoa(MaxHostMemoryMiB))
		}
		s.HostMemoryMiB = n
	}
	if v := env(EnvHostDiskGiB); v != "" {
		if s.Provider != "docker" {
			return Settings{}, errors.New("workspace.host_disk_gib is only for workspace.provider docker")
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < MinHostDiskGiB || n > MaxHostDiskGiB {
			return Settings{}, errors.New("workspace.host_disk_gib must be a whole number of GiB from " + strconv.Itoa(MinHostDiskGiB) + " to " + strconv.Itoa(MaxHostDiskGiB))
		}
		s.HostDiskGiB = n
	}
	if v := env(EnvStartMinFreeGiB); v != "" {
		if s.Provider != "docker" {
			return Settings{}, errors.New("workspace.start_min_free_gib is only for workspace.provider docker")
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < MinStartMinFreeGiB || n > MaxStartMinFreeGiB {
			return Settings{}, errors.New("workspace.start_min_free_gib must be a whole number of GiB from " + strconv.Itoa(MinStartMinFreeGiB) + " to " + strconv.Itoa(MaxStartMinFreeGiB))
		}
		s.StartMinFreeGiB = n
	}
	var err error
	if s.RegistryAllow, err = parseRegistryAllow(env(EnvRegistryAllow)); err != nil {
		return Settings{}, err
	}
	if s.OwnRegistries, err = parseOwnRegistries(env(EnvOwnRegistries)); err != nil {
		return Settings{}, err
	}
	if err := checkRegistrySettings(s); err != nil {
		return Settings{}, err
	}
	if s.AppsDir != "" && s.Provider != "docker" {
		return Settings{}, errors.New("workspace.apps_dir is only for workspace.provider docker")
	}
	if v := env(EnvDockerDaemonUID); v != "" {
		n, err := strconv.ParseUint(v, 10, 31) // a uid of a Linux user: a plain decimal number below 2^31
		if err != nil || n == 0 || strconv.FormatUint(n, 10) != v {
			return Settings{}, errors.New("workspace.docker.daemon_uid must be a plain decimal uid above 0 (the user the Docker daemon runs as)")
		}
		s.DockerDaemonUID = uint32(n)
	}
	s.DockerUIDMap = env(EnvDockerUIDMap)
	switch s.DockerMode {
	case "":
		s.DockerMode = DockerModeRootless
	case DockerModeRootless, DockerModeFiltered:
		if s.Provider != "docker" {
			return Settings{}, errors.New("workspace.docker.mode is only for workspace.provider docker")
		}
	default:
		return Settings{}, errors.New("workspace.docker.mode must be rootless or filtered")
	}
	if s.DockerStateVolume != "" || s.DockerAppsVolume != "" {
		if s.Provider != "docker" {
			return Settings{}, errors.New("workspace.docker.state_volume and workspace.docker.apps_volume are only for workspace.provider docker")
		}
		for _, p := range []struct{ key, v string }{{"workspace.docker.state_volume", s.DockerStateVolume}, {"workspace.docker.apps_volume", s.DockerAppsVolume}} {
			if p.v != "" && !volumeName.MatchString(p.v) {
				return Settings{}, errors.New(p.key + " must be a Docker volume name: letters, digits, underscore, dot and dash, at most 64, starting with a letter or digit")
			}
		}
		switch {
		case s.DockerMode != DockerModeFiltered:
			return Settings{}, errors.New("workspace.docker.state_volume and workspace.docker.apps_volume are only with workspace.docker.mode filtered (volume mode is the filter's)")
		case s.DockerStateVolume == "":
			return Settings{}, errors.New("workspace.docker.apps_volume needs workspace.docker.state_volume")
		case s.DockerAppsVolume != "" && s.AppsDir == "":
			return Settings{}, errors.New("workspace.docker.apps_volume needs workspace.apps_dir (the path the parts volume is mounted at in the Bridge's container)")
		case s.DockerAppsVolume == "" && s.AppsDir != "":
			return Settings{}, errors.New("workspace.apps_dir needs workspace.docker.apps_volume in volume mode (no path of the host is bound)")
		case s.DockerAppsVolume == s.DockerStateVolume:
			return Settings{}, errors.New("workspace.docker.state_volume and workspace.docker.apps_volume must be two different volumes")
		}
	}
	volume := s.DockerStateVolume != ""
	switch {
	case s.DockerUIDMap != "" && (s.DockerMode != DockerModeFiltered || volume):
		return Settings{}, errors.New("workspace.docker.uid_map is only with workspace.docker.mode filtered in the bind mode (the rootless mode reads the daemon's map from its own process; volume mode has an identity map)")
	case s.DockerDaemonUID != 0 && (s.DockerMode != DockerModeFiltered || volume):
		return Settings{}, errors.New("workspace.docker.daemon_uid is only with workspace.docker.mode filtered in the bind mode (the rootless mode reads the owner of the daemon's own socket; volume mode has a daemon that runs as root, and none to name)")
	case s.DockerMode == DockerModeFiltered && !volume && s.DockerDaemonUID == 0:
		return Settings{}, errors.New("workspace.docker.mode filtered needs workspace.docker.daemon_uid: the uid of the Docker daemon behind the filter (the filter's own word is never taken)")
	}
	if s.DockerHost != "" {
		if s.Provider != "docker" {
			return Settings{}, errors.New("workspace.docker.host is only for workspace.provider docker")
		}
		if err := checkDockerHost(s.DockerHost); err != nil {
			return Settings{}, err
		}
	}
	if s.Provider == "docker" {
		for _, p := range []struct{ key, v string }{{"workspace.templates_file", s.TemplatesFile}, {"workspace.state_dir", s.StateDir}, {"workspace.artifact_dir", s.ArtifactDir}, {"workspace.docker.host", s.DockerHost}} {
			if p.v == "" {
				return Settings{}, errors.New(p.key + " is required with workspace.provider docker")
			}
		}
	}
	return s, nil
}

var (
	kubernetesImage = regexp.MustCompile(`^[a-z0-9][a-z0-9._/:-]*@sha256:[0-9a-f]{64}$`)
	kubernetesClass = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?$`)
)

// kubernetesSettings reads the kubernetes provider's keys (K8S-6): with that provider the parts image and the three directories are required; with another provider none of its keys
// may be set.
func kubernetesSettings(s *Settings, env func(string) string) error {
	s.KubernetesPartsImage, s.KubernetesStorageClass, s.KubernetesRuntimeClass = env(EnvKubernetesPartsImage), env(EnvKubernetesStorageClass), env(EnvKubernetesRuntimeClass)
	copyMode := env(EnvKubernetesPartsCopy)
	if s.Provider != "kubernetes" {
		if s.KubernetesPartsImage != "" || copyMode != "" || s.KubernetesStorageClass != "" || s.KubernetesRuntimeClass != "" {
			return errors.New("the workspace.kubernetes keys are only for workspace.provider kubernetes")
		}
		return nil
	}
	for _, p := range []struct{ key, v string }{{"workspace.templates_file", s.TemplatesFile}, {"workspace.state_dir", s.StateDir}, {"workspace.artifact_dir", s.ArtifactDir},
		{"workspace.kubernetes.parts_image", s.KubernetesPartsImage}} {
		if p.v == "" {
			return errors.New(p.key + " is required with workspace.provider kubernetes")
		}
	}
	if !kubernetesImage.MatchString(s.KubernetesPartsImage) {
		return errors.New("workspace.kubernetes.parts_image must be an image pinned by digest: name@sha256:<64 hex>")
	}
	switch copyMode {
	case "", "0":
	case "1":
		s.KubernetesPartsCopy = true
	default:
		return errors.New("workspace.kubernetes.parts_copy must be 0 or 1")
	}
	for _, p := range []struct{ key, v string }{{"workspace.kubernetes.storage_class", s.KubernetesStorageClass}, {"workspace.kubernetes.runtime_class", s.KubernetesRuntimeClass}} {
		if p.v != "" && !kubernetesClass.MatchString(p.v) {
			return errors.New(p.key + " must be a Kubernetes object name: lower-case letters, digits, '-' and '.'")
		}
	}
	return nil
}

func cleanAbs(p string) bool {
	return filepath.IsAbs(p) && filepath.Clean(p) == p && !strings.ContainsAny(p, "\x00\n\r")
}

func checkDockerHost(h string) error {
	const prefix = "unix://"
	if !strings.HasPrefix(h, prefix) {
		return errors.New("workspace.docker.host must be a unix:// socket path")
	}
	p := strings.TrimPrefix(h, prefix)
	if !dockerSocketPath.MatchString(p) || !cleanAbs(p) || p == "/" {
		return errors.New("workspace.docker.host must be unix:// and an absolute, clean socket path")
	}
	if p == "/var/run/docker.sock" || p == "/run/docker.sock" {
		return errors.New("workspace.docker.host must be the rootless daemon's socket, never the rootful /var/run/docker.sock")
	}
	return nil
}

// RootTemplate is a lifecycle root's path and its template ("" for a host root).
type RootTemplate struct {
	Path     string
	Template string
}

// CheckRootTemplates is the cross-check of a lifecycle root's `template` key (section 6.6): only with a non-host provider, and a name of the templates file.
// A root without a template stays host mode whatever the provider (both run side by side).
func CheckRootTemplates(s Settings, t *Templates, roots []RootTemplate) error {
	for _, r := range roots {
		if r.Template == "" {
			continue
		}
		if s.Provider == DefaultKind {
			return errors.New("lifecycle root " + r.Path + " names a template, which needs a non-host workspace.provider")
		}
		if t == nil {
			return errors.New("lifecycle root " + r.Path + " names a template but no templates file is loaded")
		}
		tpl, ok := t.Lookup(r.Template)
		if !ok {
			return errors.New("lifecycle root " + r.Path + " names a template that is not in the templates file")
		}
		if tpl.Provider != "" && tpl.Provider != s.Provider { // A1 section 2: a template that names another provider is refused (one that names none fits any)
			return errors.New("lifecycle root " + r.Path + " names the template " + r.Template + ", which is for the provider " + tpl.Provider + ", not " + s.Provider)
		}
	}
	return nil
}
