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
	ErrDevcontainerShape = errors.New("workspace: devcontainer.json has a shape this resolver does not support")
)

// RepoFile is one entry of the repository listing: a slash-separated path relative to the repository root. The caller passes REGULAR FILES only, with bytes read without
// following links (as the clone step does): the resolver sees a path and bytes, not a file type, so a symlink in the listing cannot be told from a file. Data is read ONLY for
// the devcontainer.json and the Dockerfile it names (and only for a trusted workspace) and is REQUIRED for both: a named Dockerfile with no bytes is refused (ErrDockerfile),
// because the cache key covers its contents. For every other entry Data is ignored, so a caller may leave it nil.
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

// ResolveToolchain applies the order of ADR-038 A1 3.1 to the listing.
func ResolveToolchain(in ResolveInput) (Resolution, error) {
	var res Resolution
	if in.ForcePreset != "" && !presets[in.ForcePreset] {
		return res, ErrBadPreset
	}
	files, err := indexListing(in.Files)
	if err != nil {
		return res, err
	}
	res.Detected = detect(files)
	dcPath := ""
	for _, p := range devcontainerLocations {
		if _, ok := files[p]; ok {
			dcPath = p
			break
		}
	}

	// A forced preset ignores the repository altogether: nothing in it can change the result, so nothing in it is parsed or hashed.
	if in.ForcePreset != "" {
		res.Source, res.Preset, res.Detected = SourcePreset, in.ForcePreset, nil
		if dcPath != "" {
			res.Ignored = append(res.Ignored, "devcontainer")
		}
		if hasDockerfile(files) {
			res.Ignored = append(res.Ignored, "dockerfile")
		}
		sort.Strings(res.Ignored)
		res.InputHash = hashInputs(hashFields{kind: "preset", preset: in.ForcePreset, version: in.TemplateVersion})
		return res, nil
	}

	// Untrusted: the repository's build files are named as ignored and never read.
	if in.Untrusted {
		if dcPath != "" {
			res.Ignored = append(res.Ignored, "devcontainer")
		}
		if hasDockerfile(files) {
			res.Ignored = append(res.Ignored, "dockerfile")
		}
		sort.Strings(res.Ignored)
		res.Source, res.Preset = presetFromDetected(res.Detected)
		res.InputHash = hashInputs(hashFields{kind: "untrusted", preset: res.Preset, version: in.TemplateVersion})
		return res, nil
	}

	if dcPath != "" {
		return resolveDevcontainer(in, files, dcPath, res)
	}
	res.Source, res.Preset = presetFromDetected(res.Detected)
	res.InputHash = hashInputs(hashFields{kind: "detect", preset: res.Preset, version: in.TemplateVersion})
	return res, nil
}

func resolveDevcontainer(in ResolveInput, files map[string][]byte, dcPath string, res Resolution) (Resolution, error) {
	raw := files[dcPath]
	if len(raw) == 0 || len(raw) > maxDevcontainerSize {
		return res, ErrDevcontainerBytes
	}
	var dc struct {
		Image    string                     `json:"image"`
		Build    map[string]json.RawMessage `json:"build"`
		Features map[string]json.RawMessage `json:"features"`
	}
	clean, err := stripJSONC(raw)
	if err != nil {
		return res, fmt.Errorf("%w: %v", ErrDevcontainerJSON, err)
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(clean, &all); err != nil {
		return res, fmt.Errorf("%w: %v", ErrDevcontainerJSON, err)
	}
	// The devcontainer spec reads exact keys, while json.Unmarshal into a struct matches them ignoring case: decode the struct from the exact keys only, so
	// {"IMAGE": ...} is no image here, as it is none for the real tooling (review #1346 N1).
	exact := map[string]json.RawMessage{}
	for _, k := range []string{"image", "build", "features"} {
		if v, ok := all[k]; ok {
			exact[k] = v
		}
	}
	exactJSON, err := json.Marshal(exact)
	if err != nil {
		return res, fmt.Errorf("%w: %v", ErrDevcontainerJSON, err)
	}
	if err := json.Unmarshal(exactJSON, &dc); err != nil {
		return res, fmt.Errorf("%w: %v", ErrDevcontainerJSON, err)
	}
	var buildDockerfile string // build.dockerfile, the exact key (the nested object is decoded as a map for the same reason)
	if v, ok := dc.Build["dockerfile"]; ok {
		if err := json.Unmarshal(v, &buildDockerfile); err != nil {
			return res, fmt.Errorf("%w: %v", ErrDevcontainerJSON, err)
		}
	}
	// Fail closed on a shape the resolver does not interpret: compose, the legacy dockerFile, or neither an image nor a build.dockerfile. Never "devcontainer, empty".
	for _, k := range []string{"dockerComposeFile", "dockerFile"} {
		if _, ok := all[k]; ok {
			return res, fmt.Errorf("%w: %s is not supported", ErrDevcontainerShape, k)
		}
	}
	if dc.Image == "" && buildDockerfile == "" {
		return res, fmt.Errorf("%w: neither image nor build.dockerfile", ErrDevcontainerShape)
	}
	for _, k := range lifecycleKeys {
		if v, ok := all[k]; ok && string(bytes.TrimSpace(v)) != "null" {
			res.Hooks = append(res.Hooks, k)
		}
	}
	sort.Strings(res.Hooks)

	res.Source, res.DevcontainerPath, res.Image = SourceDevcontainer, dcPath, dc.Image
	for id := range dc.Features {
		res.Features = append(res.Features, id)
	}
	sort.Strings(res.Features)

	var dockerfile []byte
	if buildDockerfile != "" {
		// Relative to the devcontainer.json's directory; it must stay inside the repository and be in the listing.
		p := path.Clean(path.Join(path.Dir(dcPath), buildDockerfile))
		if path.IsAbs(buildDockerfile) || p == ".." || strings.HasPrefix(p, "../") || p == "." {
			return res, fmt.Errorf("%w: path leaves the repository", ErrDockerfile)
		}
		data, ok := files[p]
		if !ok || len(data) == 0 || len(data) > maxDockerfileSize {
			return res, fmt.Errorf("%w: %q not in the listing, has no bytes or is too large", ErrDockerfile, p)
		}
		res.DockerfilePath, dockerfile = p, data
	}
	for _, d := range res.Detected {
		res.Ignored = append(res.Ignored, "detect:"+d)
	}
	for _, p := range devcontainerLocations {
		if _, ok := files[p]; ok && p != dcPath {
			res.Ignored = append(res.Ignored, "devcontainer:"+p)
		}
	}
	sort.Strings(res.Ignored)
	digests := append([]string(nil), in.BaseDigests...)
	sort.Strings(digests)
	res.InputHash = hashInputs(hashFields{kind: "devcontainer", devcontainer: raw, dockerfile: dockerfile, hasDockerfile: res.DockerfilePath != "",
		features: res.Features, digests: digests, version: in.TemplateVersion})
	return res, nil
}

// presetFromDetected maps the families found to a source and preset: one family is that preset, none or several is the polyglot image (3.4).
func presetFromDetected(d []string) (source, preset string) {
	if len(d) == 1 {
		return SourceDetect, d[0]
	}
	return SourcePolyglot, "polyglot"
}

// indexListing validates the listing and returns path to bytes. A path must be relative, clean, slash-separated and unique.
func indexListing(files []RepoFile) (map[string][]byte, error) {
	if len(files) > maxListingEntries {
		return nil, fmt.Errorf("%w: too many entries", ErrBadListing)
	}
	m := make(map[string][]byte, len(files))
	for _, f := range files {
		p := f.Path
		if p == "" || len(p) > maxListingPathBytes || strings.ContainsAny(p, "\\\x00") || path.IsAbs(p) || path.Clean(p) != p || p == ".." || strings.HasPrefix(p, "../") {
			return nil, fmt.Errorf("%w: %q", ErrBadListing, p)
		}
		if _, dup := m[p]; dup {
			return nil, fmt.Errorf("%w: duplicate %q", ErrBadListing, p)
		}
		m[p] = f.Data
	}
	return m, nil
}

// detect looks at ROOT-level file names only (never contents) and returns the matching presets, sorted.
func detect(files map[string][]byte) []string {
	var out []string
	for _, fam := range detectFamilies {
		for _, n := range fam.files {
			if _, ok := files[n]; ok {
				out = append(out, fam.preset)
				break
			}
		}
	}
	sort.Strings(out)
	return out
}

func hasDockerfile(files map[string][]byte) bool {
	for p := range files {
		b := path.Base(p)
		if b == "Dockerfile" || strings.HasPrefix(b, "Dockerfile.") || strings.HasSuffix(b, ".Dockerfile") {
			return true
		}
	}
	return false
}

type hashFields struct {
	kind          string
	devcontainer  []byte
	dockerfile    []byte
	hasDockerfile bool
	features      []string
	digests       []string
	preset        string
	version       int
}

// hashInputs is the 3.2 cache key: a domain-separated, length-prefixed SHA-256 over exactly the fields that change the result. Field order is fixed here, never taken from the caller.
func hashInputs(h hashFields) string {
	s := sha256.New()
	put := func(b []byte) {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(b)))
		s.Write(n[:])
		s.Write(b)
	}
	putList := func(l []string) {
		put([]byte(fmt.Sprint(len(l))))
		for _, x := range l {
			put([]byte(x))
		}
	}
	put([]byte("cirak-toolchain-input-v1"))
	put([]byte(h.kind))
	put(h.devcontainer)
	if h.hasDockerfile {
		put([]byte("dockerfile"))
	} else {
		put([]byte("no-dockerfile"))
	}
	put(h.dockerfile)
	putList(h.features)
	putList(h.digests)
	put([]byte(h.preset))
	put([]byte(fmt.Sprint(h.version)))
	return hex.EncodeToString(s.Sum(nil))
}

// stripJSONC removes // and /* */ comments and trailing commas (devcontainer.json is JSON with comments) without touching string contents.
func stripJSONC(in []byte) ([]byte, error) {
	out := make([]byte, 0, len(in))
	for i := 0; i < len(in); i++ {
		c := in[i]
		switch {
		case c == '"':
			j := i + 1
			for ; j < len(in) && in[j] != '"'; j++ {
				if in[j] == '\\' {
					j++
				}
			}
			if j >= len(in) {
				return nil, errors.New("unterminated string")
			}
			out = append(out, in[i:j+1]...)
			i = j
		case c == '/' && i+1 < len(in) && in[i+1] == '/':
			for i < len(in) && in[i] != '\n' {
				i++
			}
			out = append(out, '\n')
		case c == '/' && i+1 < len(in) && in[i+1] == '*':
			end := bytes.Index(in[i+2:], []byte("*/"))
			if end < 0 {
				return nil, errors.New("unterminated comment")
			}
			i += end + 3
			out = append(out, ' ')
		default:
			out = append(out, c)
		}
	}
	// Trailing commas: drop a comma whose next non-space byte closes an object or array (outside strings).
	res := make([]byte, 0, len(out))
	for i := 0; i < len(out); i++ {
		c := out[i]
		if c == '"' {
			j := i + 1
			for ; j < len(out) && out[j] != '"'; j++ {
				if out[j] == '\\' {
					j++
				}
			}
			res = append(res, out[i:j+1]...)
			i = j
			continue
		}
		if c == ',' {
			j := i + 1
			for j < len(out) && (out[j] == ' ' || out[j] == '\t' || out[j] == '\n' || out[j] == '\r') {
				j++
			}
			if j < len(out) && (out[j] == '}' || out[j] == ']') {
				continue
			}
		}
		res = append(res, c)
	}
	return res, nil
}
