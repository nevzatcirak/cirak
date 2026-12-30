package workspace

import (
	"bytes"
	"encoding/json"
	"errors"
	"github.com/nevzatcirak/cirak/internal/owner"
	"io"
	"regexp"
	"sort"
	"strings"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/config"
)

// ADR-038 section 5 (W1): the strict templates file. The file rules are the config file's (absolute clean path, no symlink, a regular file of the
// process user with mode 0600, at most 1 MiB: config.ReadChecked); the content is strict JSON: no unknown, duplicate or miscased key, no null, and every
// value of its type. An error names a field and a reason, never a value.

const (
	// MaxTemplates bounds the number of templates in one file.
	MaxTemplates = 32
	maxEgress    = 64
	// The upper bounds of section 5 ("in code"): 8 CPUs, 32 GiB, 4096 pids, 200 GiB.
	maxCPUs      = 8
	maxMemoryMiB = 32 << 10
	maxPIDs      = 4096
	maxDiskGiB   = 200
	// SHARE-1 (ADR-022 A2 2.5, D139 DQ-3): the runs of one workspace that may run at the same time. A format 2 template says it in `limits.max_runs`; one that does not gets the default.
	DefaultMaxRuns = 4
	MaxMaxRuns     = 16
)

// Template is one named template of the file. Version and everything after Secrets are format 2 (ADR-038 A1 section 2); a format 1 template has Version 1 and
// every later field at its zero value, which is what it always meant.
type Template struct {
	Version   int
	Image     string
	Harnesses []string
	CPUs      int
	MemoryMiB int
	PIDs      int
	DiskGiB   int
	// MaxRuns is limits.max_runs of a format 2 template (1 to 16); 0 is not set, and RunsLimit gives the default then.
	MaxRuns int
	// MaxMemoryMiB, MaxCPUs, MaxPIDs and MaxDiskGiB are the ceilings of the template's `limits` object (format 2; LIMITS-1, ADR-022 A2 section 5.1): the largest value a project may
	// set. Zero: not stated, and the bound in code is the ceiling (Ceilings).
	MaxMemoryMiB, MaxCPUs, MaxPIDs, MaxDiskGiB int
	Egress                                     []string
	// EgressSets are the named sets (egresssets.go) the template added to Egress, in the order written; Egress holds their hosts already (format 2 only, task #1891).
	EgressSets []string
	Secrets    map[string]string

	Provider           string
	DescriptionForChat string
	HiddenFromChat     bool
	Toolchain          *Toolchain
	Registries         *Registries
	Apps               Apps
	Lifecycle          Lifecycle
	ReadyPool          int
	Questions          []Question
	// Profile is the harness profile the template names (ADR-038 A2 HP2, D92.4); empty means the profile default (ProfileName).
	Profile string
	// Rights is what a Claude session in a workspace made from the template may do (WS-WRITE, D119): RightsRead (also "", the default) reads files, RightsWork also writes files and
	// runs commands in the workspace, with the container as the only boundary. It is opt-in per template and is stated on the workspace when it is created: see Writes.
	Rights string
	// Owner is the template's owner (ADR-042 M0): owner.Fixed, the absent key included. A format 2 template that names a second owner refuses the file (owners_not_supported), at
	// start and by `cirak config check`; format 1's key list stays what it was, so an `owner` there is an unknown key and refuses the file too.
	Owner string
}

// The two rights of a template. A template that states none has RightsRead.
const (
	RightsRead = "read"
	RightsWork = "work"
)

// Writes reports whether a Claude session of a workspace made from the template may write files and run commands (D119). Only the exact word "work" does.
func (t Template) Writes() bool { return t.Rights == RightsWork }

// EffectiveRights is the template's rights as a word: RightsWork for exactly "work", RightsRead for everything else, the absent key included.
func (t Template) EffectiveRights() string {
	if t.Writes() {
		return RightsWork
	}
	return RightsRead
}

// Templates is a parsed templates file.
type Templates struct {
	format int
	by     map[string]Template
}

// FormatVersion is the formatVersion of the file that was loaded: 1 or 2.
func (t *Templates) FormatVersion() int {
	if t == nil {
		return 0
	}
	return t.format
}

// Lookup returns a copy of the named template.
func (t *Templates) Lookup(name string) (Template, bool) {
	if t == nil {
		return Template{}, false
	}
	x, ok := t.by[name]
	if !ok {
		return Template{}, false
	}
	return copyTemplate(x), true
}

// Names lists the template names, sorted.
func (t *Templates) Names() []string {
	if t == nil {
		return nil
	}
	out := make([]string, 0, len(t.by))
	for n := range t.by {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func copyTemplate(x Template) Template {
	x.Harnesses = append([]string(nil), x.Harnesses...)
	x.Egress = append([]string(nil), x.Egress...)
	x.EgressSets = append([]string(nil), x.EgressSets...)
	m := make(map[string]string, len(x.Secrets))
	for k, v := range x.Secrets {
		m[k] = v
	}
	x.Secrets = m
	if x.Toolchain != nil {
		c := *x.Toolchain
		x.Toolchain = &c
	}
	if x.Registries != nil {
		c := *x.Registries
		c.Own = append([]string(nil), c.Own...)
		x.Registries = &c
	}
	if x.Questions != nil {
		qs := make([]Question, len(x.Questions))
		for i, q := range x.Questions {
			q.Answers = append([]string(nil), q.Answers...)
			qs[i] = q
		}
		x.Questions = qs
	}
	return x
}

// defaultEgress is ADR-035 Q8's list (D61), the default of a template that states none.
var defaultEgress = []string{"github.com", "api.github.com", "codeload.github.com", "proxy.golang.org", "sum.golang.org"}

var (
	templateName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	imagePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9._:/-]{0,198}[a-z0-9])?@sha256:[0-9a-f]{64}$`)
)

// LoadTemplates applies the file rules and parses the file. uid is the process user.
func LoadTemplates(path string, uid uint32) (*Templates, error) {
	data, err := config.ReadChecked(path, uid)
	if err != nil {
		return nil, err
	}
	t, err := ParseTemplates(data)
	if err != nil {
		return nil, errors.New("templates file " + path + ": " + err.Error())
	}
	return t, nil
}

var templateKeys = []string{"image", "harnesses", "cpus", "memory_mib", "pids", "disk_gib", "egress", "secrets"}

// ParseTemplates parses the content of a templates file.
func ParseTemplates(data []byte) (*Templates, error) {
	top, err := strictObject(data, []string{"formatVersion", "templates"}, false)
	if err != nil {
		return nil, err
	}
	var version int
	if raw, ok := top["formatVersion"]; !ok || json.Unmarshal(raw, &version) != nil || (version != 1 && version != 2) {
		return nil, errors.New("formatVersion must be 1 or 2")
	}
	rawTemplates, ok := top["templates"]
	if !ok || isNull(rawTemplates) {
		return nil, errors.New("templates is required")
	}
	named, err := strictObject(rawTemplates, nil, true)
	if err != nil {
		return nil, errors.New("templates: " + err.Error())
	}
	if len(named) > MaxTemplates {
		return nil, errors.New("too many templates")
	}
	out := &Templates{format: version, by: make(map[string]Template, len(named))}
	for name, body := range named {
		if !templateName.MatchString(name) {
			return nil, errors.New("a template name must match [a-z][a-z0-9_-]{0,31}")
		}
		t, err := parseTemplate(body, version)
		if err != nil {
			return nil, errors.New("template " + name + ": " + err.Error())
		}
		out.by[name] = t
	}
	return out, nil
}

func parseTemplate(body json.RawMessage, format int) (Template, error) {
	keys := templateKeys
	if format == 2 {
		keys = templateKeys2
	}
	f, err := strictObject(body, keys, false)
	if err != nil {
		return Template{}, err
	}
	t := Template{Version: 1}
	if format == 2 {
		if err := parseVersion2(f, &t); err != nil {
			return Template{}, err
		}
	} else {
		var image string
		if err := field(f, "image", &image); err != nil || !validImage(image) {
			return Template{}, errors.New("image must be pinned by digest: name@sha256:<64 lower-case hex>")
		}
		t.Image = image
	}
	var hs []string
	if err := field(f, "harnesses", &hs); err != nil || len(hs) == 0 || len(hs) > 2 {
		return Template{}, errors.New("harnesses must be a non-empty list of claudecode and opencode")
	}
	seen := map[string]bool{}
	for _, h := range hs {
		if (h != "claudecode" && h != "opencode") || seen[h] {
			return Template{}, errors.New("harnesses must be distinct names from claudecode and opencode")
		}
		seen[h] = true
	}
	t.Harnesses = hs
	t.Owner = owner.Fixed
	if _, named := f["owner"]; named {
		var o string
		if err := field(f, "owner", &o); err != nil || o == "" {
			return Template{}, errors.New("owner must be a name")
		}
		if err := owner.Check(o); err != nil {
			return Template{}, err // ADR-042 M0: a second owner
		}
	}
	limits := f
	if format == 2 {
		// format 2 names the four limits in one object (A1 section 2, the `limits` field); the top-level keys of format 1 are not accepted beside it
		var lerr error
		if limits, lerr = limitsObject(f); lerr != nil {
			return Template{}, lerr
		}
	}
	for _, r := range []struct {
		key string
		dst *int
		max int
	}{{"cpus", &t.CPUs, maxCPUs}, {"memory_mib", &t.MemoryMiB, maxMemoryMiB}, {"pids", &t.PIDs, maxPIDs}, {"disk_gib", &t.DiskGiB, maxDiskGiB}} {
		var n int
		if err := field(limits, r.key, &n); err != nil || n < 1 || n > r.max {
			return Template{}, errors.New(r.key + " is required, a whole number from 1 to its upper bound")
		}
		*r.dst = n
	}
	if raw, ok := limits["max_runs"]; ok && format == 2 {
		var n int
		if isNull(raw) || json.Unmarshal(raw, &n) != nil || n < 1 || n > MaxMaxRuns {
			return Template{}, errors.New("limits.max_runs must be a whole number from 1 to 16")
		}
		t.MaxRuns = n
	}
	if format == 2 {
		// LIMITS-1: an optional ceiling per limit, from the template's own value to the bound in code
		for _, c := range []struct {
			key      string
			dst, own *int
			max      int
		}{{"max_cpus", &t.MaxCPUs, &t.CPUs, maxCPUs}, {"max_memory_mib", &t.MaxMemoryMiB, &t.MemoryMiB, maxMemoryMiB}, {"max_pids", &t.MaxPIDs, &t.PIDs, maxPIDs}, {"max_disk_gib", &t.MaxDiskGiB, &t.DiskGiB, maxDiskGiB}} {
			if _, has := limits[c.key]; !has {
				continue
			}
			var n int
			if err := field(limits, c.key, &n); err != nil || n < *c.own || n > c.max {
				return Template{}, errors.New(c.key + " is a whole number from the template's own value to its upper bound")
			}
			*c.dst = n
		}
	}
	if raw, ok := f["egress"]; !ok {
		t.Egress = append([]string(nil), defaultEgress...)
	} else {
		var eg []string
		if isNull(raw) || json.Unmarshal(raw, &eg) != nil || len(eg) > maxEgress {
			return Template{}, errors.New("egress must be a list of at most 64 exact host names")
		}
		seenHost := map[string]bool{}
		for _, h := range eg {
			if !claudecode.ValidEgressHost(h) || seenHost[h] {
				return Template{}, errors.New("egress entries must be distinct exact host names (no scheme, wildcard, port or path)")
			}
			seenHost[h] = true
		}
		t.Egress = append([]string{}, eg...)
	}
	if raw, ok := f["egress_sets"]; ok && format == 2 {
		var sets []string
		if isNull(raw) || json.Unmarshal(raw, &sets) != nil {
			return Template{}, errors.New("egress_sets must be a list of names from the closed registry")
		}
		hosts, err := expandEgressSets(t.Egress, sets)
		if err != nil {
			return Template{}, err
		}
		t.Egress, t.EgressSets = hosts, append([]string(nil), sets...)
	}
	t.Secrets = map[string]string{}
	if raw, ok := f["secrets"]; ok {
		sec, err := strictObject(raw, []string{"gh_dir", "claude_config_dir"}, false)
		if err != nil {
			return Template{}, errors.New("secrets: " + err.Error())
		}
		for k, v := range sec {
			var s string
			if json.Unmarshal(v, &s) != nil || s != "worker" {
				return Template{}, errors.New("secrets." + k + " must be the word worker (the directory ADR-035 assigns to the workspace's worker), never a path")
			}
			t.Secrets[k] = s
		}
	}
	if format == 2 {
		if err := parseExtras2(f, &t); err != nil {
			return Template{}, err
		}
	}
	return t, nil
}

func validImage(s string) bool {
	if !imagePattern.MatchString(s) {
		return false
	}
	name := s[:strings.Index(s, "@")]
	if strings.Contains(name, "..") || strings.Contains(name, "//") {
		return false
	}
	for _, c := range strings.Split(name, "/") {
		if c == "." { // a "." component is no repository name (a registry rejects it); ".." is refused above (review #1347 F3)
			return false
		}
	}
	last := name[strings.LastIndex(name, "/")+1:]
	return !strings.Contains(last, ":") // a tag next to a digest is ambiguous: refused
}

func field(m map[string]json.RawMessage, key string, dst any) error {
	raw, ok := m[key]
	if !ok || isNull(raw) {
		return errors.New("missing")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	return nil
}

func isNull(raw json.RawMessage) bool { return strings.TrimSpace(string(raw)) == "null" }

// strictObject decodes one JSON object into its raw members, refusing trailing data, a duplicate key, a key outside allowed (exact, case-sensitive;
// any key when anyKey) and a value that is not an object. Nested values stay raw for the caller.
func strictObject(data []byte, allowed []string, anyKey bool) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	tok, err := dec.Token()
	if err != nil {
		return nil, errors.New("not a JSON object")
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil, errors.New("not a JSON object")
	}
	ok := map[string]bool{}
	for _, k := range allowed {
		ok[k] = true
	}
	out := map[string]json.RawMessage{}
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return nil, errors.New("malformed JSON")
		}
		k, _ := kt.(string)
		if _, dup := out[k]; dup {
			return nil, errors.New("duplicate key")
		}
		if !anyKey && !ok[k] {
			return nil, errors.New("unknown key")
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, errors.New("malformed JSON")
		}
		out[k] = raw
	}
	if _, err := dec.Token(); err != nil {
		return nil, errors.New("malformed JSON")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("trailing data")
	}
	return out, nil
}

// RunsLimit is the number of runs of one workspace that may run at the same time: max_runs, or, when the template does not say, the default of its own memory (RunsFor).
func (t Template) RunsLimit() int { return t.RunsLimitFor(t.MemoryMiB) }

// RunsLimitFor is RunsLimit for a workspace that has memMiB of memory (a project's own memory under this template): max_runs when the template says it, else RunsFor(memMiB).
func (t Template) RunsLimitFor(memMiB int) int {
	if t.MaxRuns < 1 {
		return RunsFor(memMiB)
	}
	return t.MaxRuns
}

// RunMemoryMiB is the memory one run of an agent is counted with (MEMORY-GATE, D224 (2), task #2774): the default of "agents at once" gives each agent this much of the workspace's
// memory, and a run starts only while the host (and, beside other runs, the workspace) has this much free. A Claude Code run with a test or a build of a middle-sized project needs about
// that; four agents in a 2 GB workspace (the old default of four whatever the memory) filled a 7.7 GB host's memory and swap on 30 December.
const RunMemoryMiB = 1024

// RunsFor is the default of "agents at once" for a workspace with memMiB of memory: one agent per RunMemoryMiB, at least one, at most DefaultMaxRuns (2 GB: two, 4 GB and more: four).
// A memory that is not known (zero or less) keeps DefaultMaxRuns, the default before MEMORY-GATE.
func RunsFor(memMiB int) int {
	if memMiB <= 0 {
		return DefaultMaxRuns
	}
	return min(max(memMiB/RunMemoryMiB, 1), DefaultMaxRuns)
}
