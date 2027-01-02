package workspace

import (
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"unicode/utf8"
)

// ADR-038 A1 section 2 (TW1, D84 item 1, D86 item 2 DQ3): template file format 2. `formatVersion` 2 adds the fields of the A1 table to the object of section 5; every one is
// validated strictly (unknown, duplicate, miscased and null are refused, as in format 1) and a format 1 file loads exactly as before (the new keys are unknown to it).
// Nothing here calls a daemon or a registry: it is parsing and state.

var templateKeys2 = []string{"version", "image", "harnesses", "limits", "egress", "egress_sets", "secrets", "provider", "description_for_chat", "hidden_from_chat", "toolchain", "registries", "apps",
	"lifecycle", "ready_pool", "questions", "profile", "rights", "owner"}

const (
	// MaxTemplateVersion bounds a template's own version (an integer the operator raises when any field changes).
	MaxTemplateVersion = 1000000
	maxDescription     = 200
	maxPrompt          = 120
	maxOwnRegistries   = 16
	maxReadyPool       = 8
	maxQuestions       = 8
	maxAnswers         = 8
)

// Toolchain is the rule of section 3: where the image comes from. Preset is set only for the source "preset"; for "image" the template's digest-pinned Image is the image.
type Toolchain struct {
	Source string
	Preset string
}

// Registries are the registries the build and the workspace may pull from (3.5). Own lists "<host>/<repo>" entries of the operator's own registry (an additional trusted source).
type Registries struct {
	Global bool
	Own    []string
}

// Apps are the tools Cirak puts in the workspace (section 4), each from the read-only volume; Volume is the volume's pinned digest (VP1), empty when the template pins none (the
// Docker provider then refuses a template that asks for apps).
type Apps struct {
	CodeServer, Agent, ClaudeCLI bool
	// OpenCode (OC-C1, ADR-038 A19 part 2): the workspace's OpenCode program comes from the volume (bin/opencode), the operator's own copy, like Claude Code.
	OpenCode bool
	Volume   string
	// CodeServerIdleMinutes is how long code-server runs with no open connection before it stops itself (ADR-038 A1 CS2): 5 to 480, 0 is not stated (DefaultCodeServerIdleMinutes).
	CodeServerIdleMinutes int
}

// DefaultCodeServerIdleMinutes is the idle time of code-server when the template states none.
const DefaultCodeServerIdleMinutes = 30

var volumePin = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// Lifecycle is the template's lifecycle (ADR-038 6.6 ranges); 0 means "not stated" (the provider's default, delete off). Hooks is "none" or "repository" ("" is "none").
type Lifecycle struct {
	IdleStopMinutes  int
	DormantAfterDays int
	DeleteAfterDays  int
	Hooks            string
}

// Question is one thing Chat or the operator is asked when a workspace is created from the template: a closed list of answers and a default among them.
type Question struct {
	ID      string
	Prompt  string
	Answers []string
	Default string
}

var (
	presets       = map[string]bool{"go": true, "node": true, "java": true, "rust": true, "python": true, "polyglot": true}
	toolchainSrcs = map[string]bool{"devcontainer": true, "detect": true, "preset": true, "image": true}
	providers     = map[string]bool{"docker": true, "kubernetes": true}
	questionID    = regexp.MustCompile(`^[a-z][a-z0-9_]{0,23}$`)
	answerPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)
	// a registry host (with an optional port) and a repository path of lower-case components separated by one of . _ - (so no "..", no empty component, no tag, no digest)
	ownRegistry = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,61}[a-z0-9])?(:[0-9]{1,5})?/[a-z0-9]+([._-][a-z0-9]+)*(/[a-z0-9]+([._-][a-z0-9]+)*){0,5}$`)
)

func limitsObject(f map[string]json.RawMessage) (map[string]json.RawMessage, error) {
	raw, ok := f["limits"]
	if !ok || isNull(raw) {
		return nil, errors.New("limits is required: cpus, memory_mib, pids and disk_gib")
	}
	m, err := strictObject(raw, []string{"cpus", "memory_mib", "pids", "disk_gib", "max_cpus", "max_memory_mib", "max_pids", "max_disk_gib", "max_runs"}, false)
	if err != nil {
		return nil, errors.New("limits: " + err.Error())
	}
	return m, nil
}

// parseVersion2 reads `version`, `image` and the toolchain, which depend on each other: the image is required (and pinned by digest) when the toolchain is absent or
// the source "image", and refused beside any other source (the image then comes from the build or a preset, section 3).
func parseVersion2(f map[string]json.RawMessage, t *Template) error {
	var v int
	if err := field(f, "version", &v); err != nil || v < 1 || v > MaxTemplateVersion {
		return errors.New("version is required, a whole number from 1 to 1000000")
	}
	t.Version = v
	if raw, ok := f["toolchain"]; ok {
		m, err := strictObject(raw, []string{"source", "preset"}, false)
		if err != nil {
			return errors.New("toolchain: " + err.Error())
		}
		var tc Toolchain
		if err := field(m, "source", &tc.Source); err != nil || !toolchainSrcs[tc.Source] {
			return errors.New("toolchain.source must be devcontainer, detect, preset or image")
		}
		if _, has := m["preset"]; has != (tc.Source == "preset") {
			return errors.New("toolchain.preset is required with the source preset and refused otherwise")
		}
		if has := m["preset"]; has != nil {
			if err := field(m, "preset", &tc.Preset); err != nil || !presets[tc.Preset] {
				return errors.New("toolchain.preset must be go, node, java, rust, python or polyglot")
			}
		}
		t.Toolchain = &tc
	}
	needsImage := t.Toolchain == nil || t.Toolchain.Source == "image"
	_, has := f["image"]
	switch {
	case needsImage && !has:
		return errors.New("image must be pinned by digest: name@sha256:<64 lower-case hex> (required without a toolchain or with the source image)")
	case !needsImage && has:
		return errors.New("image is refused beside a toolchain whose source is not image")
	case has:
		var image string
		if err := field(f, "image", &image); err != nil || !validImage(image) {
			return errors.New("image must be pinned by digest: name@sha256:<64 lower-case hex>")
		}
		t.Image = image
	}
	return nil
}

func parseExtras2(f map[string]json.RawMessage, t *Template) error {
	if _, ok := f["provider"]; ok {
		var p string
		if err := field(f, "provider", &p); err != nil || !providers[p] {
			return errors.New("provider must be docker or kubernetes")
		}
		t.Provider = p
	}
	if _, ok := f["description_for_chat"]; ok {
		var d string
		if err := field(f, "description_for_chat", &d); err != nil || !chatText(d, maxDescription) {
			return errors.New("description_for_chat must be one short sentence of 1 to 200 bytes: printable, no path separator")
		}
		t.DescriptionForChat = d
	}
	if _, ok := f["profile"]; ok {
		var p string
		if err := field(f, "profile", &p); err != nil || !ValidProfileName(p) {
			return errors.New("profile must be the name of a harness profile: lower-case letters, digits and hyphens, 1 to 32 characters")
		}
		t.Profile = p
	}
	if _, ok := f["rights"]; ok {
		var r string
		if err := field(f, "rights", &r); err != nil || (r != RightsRead && r != RightsWork) {
			return errors.New(`rights must be "read" or "work"`)
		}
		t.Rights = r
		// D121 (on #117): a work workspace's shell can read whatever its container holds, and an OpenCode harness holds the provider keys: the two are never one template
		if r == RightsWork {
			for _, h := range t.Harnesses {
				if h == "opencode" {
					return errors.New(`rights "work" is refused with the opencode harness (D121): its provider keys would be readable by the shell`)
				}
			}
		}
	}
	if _, ok := f["hidden_from_chat"]; ok {
		if err := field(f, "hidden_from_chat", &t.HiddenFromChat); err != nil {
			return errors.New("hidden_from_chat must be true or false")
		}
	}
	if raw, ok := f["registries"]; ok {
		m, err := strictObject(raw, []string{"global", "own"}, false)
		if err != nil {
			return errors.New("registries: " + err.Error())
		}
		var r Registries
		if _, ok := m["global"]; ok {
			if err := field(m, "global", &r.Global); err != nil {
				return errors.New("registries.global must be true or false")
			}
		}
		if _, ok := m["own"]; ok {
			var own []string
			if err := field(m, "own", &own); err != nil || len(own) > maxOwnRegistries {
				return errors.New("registries.own must be a list of at most 16 host/repository names")
			}
			seen := map[string]bool{}
			for _, o := range own {
				if len(o) > 200 || !ownRegistry.MatchString(o) || seen[o] {
					return errors.New("registries.own entries must be distinct lower-case host/repository names (no scheme, tag or digest)")
				}
				seen[o] = true
			}
			r.Own = append([]string{}, own...)
		}
		t.Registries = &r
	}
	if raw, ok := f["apps"]; ok {
		m, err := strictObject(raw, []string{"code_server", "code_server_idle_minutes", "agent", "claude_cli", "opencode", "volume"}, false)
		if err != nil {
			return errors.New("apps: " + err.Error())
		}
		if _, ok := m["volume"]; ok { // VP1: the digest of the read-only volume the apps come from
			if err := field(m, "volume", &t.Apps.Volume); err != nil || !volumePin.MatchString(t.Apps.Volume) {
				return errors.New("apps.volume must be a sha256 digest (sha256:<64 lower-case hex digits>)")
			}
		}
		if _, ok := m["code_server_idle_minutes"]; ok {
			if err := field(m, "code_server_idle_minutes", &t.Apps.CodeServerIdleMinutes); err != nil || t.Apps.CodeServerIdleMinutes < 5 || t.Apps.CodeServerIdleMinutes > 480 {
				return errors.New("apps.code_server_idle_minutes must be a whole number of minutes from 5 to 480")
			}
		}
		for k, dst := range map[string]*bool{"code_server": &t.Apps.CodeServer, "agent": &t.Apps.Agent, "claude_cli": &t.Apps.ClaudeCLI, "opencode": &t.Apps.OpenCode} {
			if _, ok := m[k]; ok {
				if err := field(m, k, dst); err != nil {
					return errors.New("apps." + k + " must be true or false")
				}
			}
		}
		if t.Apps.CodeServerIdleMinutes > 0 && !t.Apps.CodeServer {
			return errors.New("apps.code_server_idle_minutes needs apps.code_server to be true")
		}
	}
	if raw, ok := f["lifecycle"]; ok {
		m, err := strictObject(raw, []string{"idle_stop_minutes", "dormant_after_days", "delete_after_days", "hooks"}, false)
		if err != nil {
			return errors.New("lifecycle: " + err.Error())
		}
		for _, r := range []struct {
			key      string
			dst      *int
			min, max int
		}{{"idle_stop_minutes", &t.Lifecycle.IdleStopMinutes, 10, 1440}, {"dormant_after_days", &t.Lifecycle.DormantAfterDays, 1, 365}, {"delete_after_days", &t.Lifecycle.DeleteAfterDays, 7, 365}} {
			if _, ok := m[r.key]; ok {
				if err := field(m, r.key, r.dst); err != nil || *r.dst < r.min || *r.dst > r.max {
					return errors.New("lifecycle." + r.key + " must be a whole number within its range (ADR-038 6.6)")
				}
			}
		}
		if _, ok := m["hooks"]; ok {
			if err := field(m, "hooks", &t.Lifecycle.Hooks); err != nil || (t.Lifecycle.Hooks != "none" && t.Lifecycle.Hooks != "repository") {
				return errors.New("lifecycle.hooks must be none or repository")
			}
		}
	}
	if raw, ok := f["ready_pool"]; ok {
		m, err := strictObject(raw, []string{"size"}, false)
		if err != nil {
			return errors.New("ready_pool: " + err.Error())
		}
		var n int
		if err := field(m, "size", &n); err != nil || n < 0 || n > maxReadyPool {
			return errors.New("ready_pool.size is required, a whole number from 0 to 8")
		}
		t.ReadyPool = n
	}
	if _, ok := f["questions"]; ok {
		var raws []json.RawMessage
		if err := field(f, "questions", &raws); err != nil || len(raws) > maxQuestions {
			return errors.New("questions must be a list of at most 8 questions")
		}
		ids := map[string]bool{}
		for _, raw := range raws {
			q, err := parseQuestion(raw)
			if err != nil {
				return errors.New("questions: " + err.Error())
			}
			if ids[q.ID] {
				return errors.New("questions: duplicate id")
			}
			ids[q.ID] = true
			t.Questions = append(t.Questions, q)
		}
	}
	return nil
}

func parseQuestion(raw json.RawMessage) (Question, error) {
	m, err := strictObject(raw, []string{"id", "prompt", "answers", "default"}, false)
	if err != nil {
		return Question{}, err
	}
	var q Question
	if err := field(m, "id", &q.ID); err != nil || !questionID.MatchString(q.ID) {
		return Question{}, errors.New("id must match [a-z][a-z0-9_]{0,23}")
	}
	if err := field(m, "prompt", &q.Prompt); err != nil || !chatText(q.Prompt, maxPrompt) {
		return Question{}, errors.New("prompt must be 1 to 120 printable bytes with no path separator")
	}
	var answers []string
	if err := field(m, "answers", &answers); err != nil || len(answers) < 2 || len(answers) > maxAnswers {
		return Question{}, errors.New("answers must be a closed list of 2 to 8 answers")
	}
	seen := map[string]bool{}
	for _, a := range answers {
		if !answerPattern.MatchString(a) || seen[a] {
			return Question{}, errors.New("answers must be distinct lower-case words")
		}
		seen[a] = true
	}
	q.Answers = append([]string{}, answers...)
	if err := field(m, "default", &q.Default); err != nil || !seen[q.Default] {
		return Question{}, errors.New("default must be one of the answers")
	}
	return q, nil
}

// chatText accepts text meant for a Chat client: valid UTF-8, 1..max bytes, no control character and no path separator (so it can never be, or hold, a path).
func chatText(s string, max int) bool {
	if s == "" || len(s) > max || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) || r == '/' || r == '\\' {
			return false
		}
	}
	return true
}

// CheckProvider refuses a root whose configured provider differs from the provider a template names (A1 section 2, `provider`). A template that names none, and every
// format 1 template, fits any provider.
func (t *Templates) CheckProvider(provider string) error {
	if t == nil {
		return nil
	}
	for _, n := range t.Names() {
		if p := t.by[n].Provider; p != "" && p != provider {
			return errors.New("template " + n + " is for the provider " + p + ", not " + provider)
		}
	}
	return nil
}

// ChatNames lists the templates Chat may be shown (list_catalog) and may name in create_session: not hidden_from_chat, and with a description_for_chat to show. Sorted.
func (t *Templates) ChatNames() []string {
	var out []string
	for _, n := range t.Names() {
		if x := t.by[n]; !x.HiddenFromChat && x.DescriptionForChat != "" {
			out = append(out, n)
		}
	}
	return out
}

// ChatDescription is the description_for_chat of a template Chat may see.
func (t *Templates) ChatDescription(name string) (string, bool) {
	if t == nil {
		return "", false
	}
	x, ok := t.by[name]
	if !ok || x.HiddenFromChat || x.DescriptionForChat == "" {
		return "", false
	}
	return x.DescriptionForChat, true
}

// Options is the canonical, sorted set of options a template offers a workspace: the toolchain rule, the apps, the registries, the egress hosts and the repository hooks.
// A workspace records the options it chose (workspaces.json); an update compares them with the new template's.
func Options(t Template) []string {
	var out []string
	if t.Toolchain != nil {
		if t.Toolchain.Source == "preset" {
			out = append(out, "toolchain:preset:"+t.Toolchain.Preset)
		} else {
			out = append(out, "toolchain:source:"+t.Toolchain.Source)
		}
	}
	for name, on := range map[string]bool{"app:code_server": t.Apps.CodeServer, "app:agent": t.Apps.Agent, "app:claude_cli": t.Apps.ClaudeCLI, "app:opencode": t.Apps.OpenCode} {
		if on {
			out = append(out, name)
		}
	}
	if t.Registries != nil {
		if t.Registries.Global {
			out = append(out, "registry:global")
		}
		for _, o := range t.Registries.Own {
			out = append(out, "registry:own:"+o)
		}
	}
	for _, h := range t.Egress {
		out = append(out, "egress:"+h)
	}
	if t.Lifecycle.Hooks == "repository" {
		out = append(out, "hooks:repository")
	}
	sort.Strings(out)
	return out
}

// UpdatePlan is what an update of a workspace's template would do. It never changes anything: an update is an explicit operator action.
type UpdatePlan struct {
	// Removed are options the workspace chose that the new template no longer offers; Added are options only the new template offers; Keep are the chosen options that remain.
	Removed, Added, Keep []string
	// AsksAgain is true when Removed is not empty: the update does not proceed on a guess, and Questions are the new template's questions (ids) to put to the operator.
	AsksAgain bool
	Questions []string
	// Proceed is true when nothing the workspace chose was removed. Added options change nothing until the operator picks them.
	Proceed bool
}

// PlanUpdate compares the options a workspace chose with those of the new template. The input slices are not changed.
func PlanUpdate(chosen []string, next Template) UpdatePlan {
	now := map[string]bool{}
	for _, o := range Options(next) {
		now[o] = true
	}
	had := map[string]bool{}
	var p UpdatePlan
	for _, o := range chosen {
		had[o] = true
		if now[o] {
			p.Keep = append(p.Keep, o)
		} else {
			p.Removed = append(p.Removed, o)
		}
	}
	for _, o := range Options(next) {
		if !had[o] {
			p.Added = append(p.Added, o)
		}
	}
	sort.Strings(p.Keep)
	sort.Strings(p.Removed)
	p.AsksAgain = len(p.Removed) > 0
	p.Proceed = !p.AsksAgain
	if p.AsksAgain {
		for _, q := range next.Questions {
			p.Questions = append(p.Questions, q.ID)
		}
	}
	return p
}
