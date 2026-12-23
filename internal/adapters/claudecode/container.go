package claudecode

// WIRE-1e-2 (task #1621, D101 item 2 = DQ-13 of #1587, #1584 DQ-10): the argv of a run in a Docker workspace's container. It is the single-user shape (resume) and the create
// shape (bootstrap), rendered from the CONTAINER's own paths: the resume value is the admitted transcript under the container's Claude configuration directory, the settings
// document's root is the run's directory under /work, and its deny list is the core set of the container's home (its Claude configuration, /proc, /sys). The host's deny
// paths are host paths and mean nothing in the container, which sees only its own image, /work and the binds of ADR-038. The pre-exec checks accept exactly these shapes; the
// host checks never accept a container argv, and these never accept a host argv.

import (
	"encoding/json"
	"errors"
	"path"
	"strings"
)

const (
	// ContainerHome is the HOME of the CLI in a workspace's container (docker.containerHome), ContainerClaude its Claude configuration directory (the bind of the workspace's
	// claude directory, U3), ContainerWork the bind of the workspace's work directory: the CLI's cwd is there or below.
	ContainerHome   = "/home/ws"
	ContainerClaude = ContainerHome + "/.claude"
	ContainerWork   = "/work"
)

// ContainerWorkDir reports whether p is the container's work directory or a clean path below it.
func ContainerWorkDir(p string) bool {
	return validSettingsPath(p) && (p == ContainerWork || strings.HasPrefix(p, ContainerWork+"/"))
}

// ContainerTranscript maps an admitted transcript in a workspace's host claude directory (`<hostClaude>/projects/<N>/<uuid>.jsonl`) to the path the container sees it at
// (`/home/ws/.claude/projects/<N>/<uuid>.jsonl`). Anything else (another directory, an unclean path, another depth) is not mapped.
func ContainerTranscript(hostClaude, transcript string) (string, bool) {
	if !ValidTranscriptPathIn(transcript, hostClaude) {
		return "", false
	}
	c := ContainerClaude + strings.TrimPrefix(transcript, hostClaude)
	if !ValidTranscriptPathIn(c, ContainerClaude) {
		return "", false
	}
	return c, true
}

// ContainerArgvConfig is everything the resume argv of a container run depends on: as ArgvConfig's single-user shape, with the container's paths.
type ContainerArgvConfig struct {
	UUID, Model  string
	MaxTurns     int
	MaxBudgetUSD string
	Root         string // the run's directory in the container: /work or below
	Tools        []string
	Transcript   string // the admitted transcript as the container sees it (ContainerTranscript)
}

// BuildContainerArgv is BuildArgv's single-user shape for a container run: the container's home, no host deny path, a root under /work.
func BuildContainerArgv(c ContainerArgvConfig) ([]string, error) {
	if !ContainerWorkDir(c.Root) {
		return nil, errors.New("claudecode: the root of a container run is not under /work")
	}
	return BuildArgv(ArgvConfig{UUID: c.UUID, Model: c.Model, MaxTurns: c.MaxTurns, MaxBudgetUSD: c.MaxBudgetUSD, Root: c.Root, Tools: c.Tools,
		SingleUser: &SingleUser{Home: ContainerHome, Transcript: c.Transcript}})
}

// CheckArgvContainer is the pre-exec allow-pattern of a container run: exactly BuildContainerArgv's shape (the single-user check for the container's home and the core deny set
// only), with the settings' root under /work.
func CheckArgvContainer(argv []string) error {
	if err := CheckArgvSingleUser(argv, ContainerHome, nil); err != nil {
		return err
	}
	return containerSettingsRoot(argv)
}

// BuildContainerCreateArgv is BuildCreateArgv for a create in a workspace: the container's home and no host deny path, whatever c.Home and c.Deny say; a root under /work.
func BuildContainerCreateArgv(c CreateArgvConfig) ([]string, error) {
	if !ContainerWorkDir(c.Root) {
		return nil, errors.New("claudecode: the root of a container create is not under /work")
	}
	c.Home, c.Deny = ContainerHome, nil
	return BuildCreateArgv(c)
}

// CheckArgvContainerCreate is the pre-exec allow-pattern of a create in a workspace: CheckArgvCreate for the container's home and the core deny set, the root under /work.
func CheckArgvContainerCreate(argv []string) error {
	if err := CheckArgvCreate(argv, ContainerHome, nil); err != nil {
		return err
	}
	return containerSettingsRoot(argv)
}

// containerSettingsRoot reads the root of the (already checked) settings document and refuses one outside /work.
func containerSettingsRoot(argv []string) error {
	bad := errors.New("claudecode: the settings root of a container run is not under /work")
	for i, a := range argv {
		if a != "--settings" || i+1 >= len(argv) {
			continue
		}
		var d singleSettingsDoc
		if err := json.Unmarshal([]byte(argv[i+1]), &d); err != nil || len(d.ClaudeMdExcludes) == 0 {
			return bad
		}
		root, ok := strings.CutSuffix(d.ClaudeMdExcludes[0], "/"+claudeMdNames[0])
		if !ok || path.Clean(root) != root || !ContainerWorkDir(root) {
			return bad
		}
		return nil
	}
	return bad
}
