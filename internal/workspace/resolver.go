package workspace

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
)

// ADR-038 A1 section 3.1, 3.4, 3.6 (slice T1 "RESOLVER", D84 items 2, 3, 5): the toolchain resolver. A PURE function over a file listing: no build, no daemon, no network, no registry
// lookup, no clock, no filesystem. The caller (the create step) supplies the repository's file names and the bytes of the few files that are parsed (the devcontainer.json and the
// Dockerfile it names); this file never opens anything.
//
// Order for a trusted (`dev`) workspace: 1. devcontainer.json, 2. detection of the five file families, 3. the polyglot fallback. A template can force a preset, which wins over all of
// them. For the `untrusted` template every repository build file (devcontainer.json, Dockerfile, features, hooks) is ignored: the bytes are neither parsed nor hashed, and the result
// comes from detection (file names only) and presets.

// Resolution sources (Resolution.Source).
const (
	SourceDevcontainer = "devcontainer" // the repository's devcontainer.json decides (3.1 step 1)
	SourceDetect       = "detect"       // one file family was detected (3.1 step 2)
	SourcePreset       = "preset"       // the template forced the preset
	SourcePolyglot     = "polyglot"     // nothing detected, or several families: the polyglot fallback (3.1 step 3, 3.4)
)

// Bounds on what the resolver accepts from the caller.
const (
	maxListingEntries   = 200000
	maxListingPathBytes = 4096
	maxDevcontainerSize = 256 << 10
	maxDockerfileSize   = 1 << 20
)

// Errors a caller can test with errors.Is.
var (
	ErrBadListing        = errors.New("workspace: resolver file listing is invalid")
	ErrBadPreset         = errors.New("workspace: resolver forced preset is not a preset")
	ErrDevcontainerBytes = errors.New("workspace: devcontainer.json bytes are missing or too large")
	ErrDevcontainerJSON  = errors.New("workspace: devcontainer.json is not valid JSON with comments")
	ErrDockerfile        = errors.New("workspace: the Dockerfile named by devcontainer.json is unusable")
)

// RepoFile is one entry of the repository listing: a slash-separated path relative to the repository root. Data is read ONLY for the devcontainer.json and the Dockerfile it names
// (and only for a trusted workspace); for every other entry it is ignored, so a caller may leave it nil.
type RepoFile struct {
	Path string
	Data []byte
}

// ResolveInput is everything the result depends on.
type ResolveInput struct {
	Files []RepoFile
	// Untrusted is the `untrusted` template: repository build files are ignored (3.6).
	Untrusted bool
	// ForcePreset, when not empty, is the preset a template forces (toolchain.source "preset"). It wins over the repository, trusted or not.
	ForcePreset string
	// TemplateVersion is the template's own version; a changed template rebuilds (3.2 cache key).
	TemplateVersion int
	// BaseDigests are the digests of the base images the build would start from, as the caller pinned them (3.2 cache key). Only used by the devcontainer source.
	BaseDigests []string
}

// Resolution is the decision, recorded in the workspace's record so it is never decided twice differently (3.1).
type Resolution struct {
	Source string // SourceDevcontainer, SourceDetect, SourcePreset or SourcePolyglot
	Preset string // the preset image to use: set for every source but SourceDevcontainer
	// Detected is the families found by file name (sorted preset names), for any source but a forced preset.
	Detected []string
	// Ignored lists what was present but lost to the order or to the untrusted rule, as "detect:<preset>", "devcontainer" or "dockerfile" (sorted).
	Ignored []string
	// The devcontainer source only:
	DevcontainerPath string   // repository-relative path of the devcontainer.json used
	Image            string   // the "image" the file names, if any
	DockerfilePath   string   // repository-relative path of the Dockerfile the file names, if any
	Features         []string // feature ids with their versions (sorted)
	Hooks            []string // lifecycle command names present (sorted); never set for untrusted (3.3, 3.6)
	// InputHash is the cache key of 3.2: lowercase hex SHA-256 over exactly the inputs that change the result.
	InputHash string
}

var detectFamilies = []struct {
	preset string
	files  []string
}{
	{"go", []string{"go.mod"}},
	{"node", []string{"package.json"}},
	{"java", []string{"pom.xml", "build.gradle", "build.gradle.kts"}},
	{"rust", []string{"Cargo.toml"}},
	{"python", []string{"pyproject.toml", "requirements.txt"}},
}

// devcontainer.json locations, in the order of the specification; only these two root locations count.
var devcontainerLocations = []string{".devcontainer/devcontainer.json", ".devcontainer.json"}

var lifecycleKeys = []string{"initializeCommand", "onCreateCommand", "updateContentCommand", "postCreateCommand", "postStartCommand", "postAttachCommand"}

// ResolveToolchain is a RED stub: the implementation follows in the next commit.
func ResolveToolchain(in ResolveInput) (Resolution, error) {
	return Resolution{}, errors.New("not implemented")
}

var _ = []any{bytes.Equal, sha256.New, binary.BigEndian, hex.EncodeToString, json.Unmarshal, fmt.Sprint, path.Clean, sort.Strings, strings.HasPrefix}
