// Package ocrender is the OpenCode half of the harness profile (ADR-038 A2 section 2.1 (b), slice HP4): the closed schema of the profile's `opencode` body, the
// secret references it may carry, and the render of the per-workspace `opencode.json` as a private file.
//
// What the package does not do, and a test pins: it has no route, no logger, no process and no reader of files (a secret is handed in by the caller's resolver, and
// the one reader of secret files is the HP2 slice's), and no package that serves a route imports it.
package ocrender

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"syscall"
	"unicode"
	"unicode/utf8"
)

// randRead is crypto/rand.Read; a test replaces it to make the temporary name predictable.
var randRead = rand.Read

// FileName is the name of the rendered file.
const FileName = "opencode.json"

// Bounds of the body (the whole file is a secret-class file, so it is kept small).
const (
	MaxBodyBytes   = 16 << 10
	MaxProviders   = 8
	MaxModels      = 32
	MaxAgents      = 16
	maxText        = 200
	maxPrompt      = 4096
	maxValue       = 4096
	maxDepth       = 8
	maxURL         = 200
	maxTemperature = 2.0
)

// The closed words of an error: nothing of the input, and never a value, is in any of them.
var (
	ErrKey           = errors.New("key_not_allowed")  // a key outside the closed list (a widening key is one)
	ErrSchema        = errors.New("body_invalid")     // not the closed shape, a duplicate key, too big, a bad value
	ErrLiteral       = errors.New("literal_key")      // a key given as a value instead of a reference
	ErrMissingSecret = errors.New("secret_missing")   // a reference to a secret the profile does not hold, or one that could not be read
	ErrValue         = errors.New("secret_unusable")  // a resolved value that cannot be a key
	ErrReserved      = errors.New("secret_reserved")  // a reference to a name reserved for another use (a harness login), never a provider key
	ErrDir           = errors.New("directory_unsafe") // the target directory is not a private directory of this user
	ErrWrite         = errors.New("write_failed")
)

// ReservedSecretNames are the profile secret names that a body must never refer to (review #1520 P2-4, task #1525): they hold a Claude Code login (ADR-038 A2 HP3,
// PR #1515), and a body reference is inlined into opencode.json, a file every process of the container can read, which would defeat "the login is never bound
// where a process can read it". PR #1515 (HP3) must use these same names and this list when it merges; there is one list, here, and the refusal is made at Decode
// (so the gate, the Bridge, the store and the render all refuse it) and again at Render.
var ReservedSecretNames = []string{"claude_oauth_token", "claude_credentials"}

// IsReservedSecret reports whether name is one of ReservedSecretNames.
func IsReservedSecret(name string) bool {
	for _, r := range ReservedSecretNames {
		if name == r {
			return true
		}
	}
	return false
}

var (
	providerRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)
	modelIDRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/+-]{0,95}$`)
	modelRefRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}/[A-Za-z0-9][A-Za-z0-9._:/+-]{0,95}$`)
	agentRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
	secretRe   = regexp.MustCompile(`^[a-z0-9_]{1,32}$`) // the secret names of the profile store
)

// Body is the decoded, validated body of a profile's OpenCode section: references, never values.
type Body struct {
	Model, SmallModel string
	Providers         map[string]Provider
	Agents            map[string]Agent
}

// Provider is one provider entry. KeyRef is the name of a secret of the profile (empty: none).
type Provider struct {
	Name, KeyRef, BaseURL string
	Models                map[string]Model
}

// Model is one model entry.
type Model struct{ Name string }

// Agent is one agent entry. It has no permission, tool or mode key: those are what could widen the workspace's pinned posture (ADR-038 7.3).
type Agent struct {
	Description, Model, Prompt string
	Temperature                *float64
}

// SecretRefs is the sorted set of the secret names the body refers to.
func (b *Body) SecretRefs() []string {
	set := map[string]bool{}
	for _, p := range b.Providers {
		if p.KeyRef != "" {
			set[p.KeyRef] = true
		}
	}
	out := make([]string, 0, len(set))
	for n := range set {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Validate refuses a body that refers to a secret the caller does not report as held.
func (b *Body) Validate(has func(name string) bool) error {
	if has == nil {
		return ErrMissingSecret
	}
	for _, n := range b.SecretRefs() {
		if !has(n) {
			return ErrMissingSecret
		}
	}
	return nil
}

// ---- decoding ----

// parse reads exactly one JSON value: no duplicate key anywhere (byte for byte), nothing after it, bounded depth.
func parse(raw []byte) (any, error) {
	if len(raw) == 0 || len(raw) > MaxBodyBytes {
		return nil, ErrSchema
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var walk func(depth int) (any, error)
	walk = func(depth int) (any, error) {
		if depth > maxDepth {
			return nil, ErrSchema
		}
		t, err := dec.Token()
		if err != nil {
			return nil, ErrSchema
		}
		d, ok := t.(json.Delim)
		if !ok {
			return t, nil
		}
		if d == '{' {
			m := map[string]any{}
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return nil, ErrSchema
				}
				k, _ := kt.(string)
				if _, dup := m[k]; dup {
					return nil, ErrSchema
				}
				v, err := walk(depth + 1)
				if err != nil {
					return nil, err
				}
				m[k] = v
			}
			if _, err := dec.Token(); err != nil {
				return nil, ErrSchema
			}
			return m, nil
		}
		var a []any
		for dec.More() {
			v, err := walk(depth + 1)
			if err != nil {
				return nil, err
			}
			a = append(a, v)
		}
		if _, err := dec.Token(); err != nil {
			return nil, ErrSchema
		}
		if a == nil {
			a = []any{}
		}
		return a, nil
	}
	v, err := walk(0)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, ErrSchema
	}
	return v, nil
}

// object returns v as an object whose keys are all in allowed (byte for byte: "Permission" is not "permission").
func object(v any, allowed ...string) (map[string]any, error) {
	m, ok := v.(map[string]any)
	if !ok {
		return nil, ErrSchema
	}
	for k := range m {
		found := false
		for _, a := range allowed {
			if k == a {
				found = true
			}
		}
		if !found {
			return nil, ErrKey
		}
	}
	return m, nil
}

func text(v any, max int, re *regexp.Regexp) (string, error) {
	s, ok := v.(string)
	if !ok || s == "" || len(s) > max || !utf8.ValidString(s) {
		return "", ErrSchema
	}
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' {
			return "", ErrSchema
		}
	}
	if re != nil && !re.MatchString(s) {
		return "", ErrSchema
	}
	return s, nil
}

func baseURL(v any) (string, error) {
	s, err := text(v, maxURL, nil)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" {
		return "", ErrSchema
	}
	return s, nil
}

// Decode reads a body and validates it against the closed schema. A key that is not in the list is ErrKey whatever it is called (the list is closed, so no
// key that widens the posture needs naming); an apiKey that is not a reference is ErrLiteral.
func Decode(raw []byte) (*Body, error) {
	v, err := parse(raw)
	if err != nil {
		return nil, err
	}
	top, err := object(v, "model", "small_model", "provider", "agent")
	if err != nil {
		return nil, err
	}
	b := &Body{Providers: map[string]Provider{}, Agents: map[string]Agent{}}
	if x, ok := top["model"]; ok {
		if b.Model, err = text(x, 130, modelRefRe); err != nil {
			return nil, err
		}
	}
	if x, ok := top["small_model"]; ok {
		if b.SmallModel, err = text(x, 130, modelRefRe); err != nil {
			return nil, err
		}
	}
	if x, ok := top["provider"]; ok {
		pm, err := object(x, orderedKeys(x)...)
		if err != nil || len(pm) > MaxProviders {
			return nil, firstErr(err, ErrSchema)
		}
		for id, pv := range pm {
			if !providerRe.MatchString(id) {
				return nil, ErrSchema
			}
			p, err := decodeProvider(pv)
			if err != nil {
				return nil, err
			}
			b.Providers[id] = p
		}
	}
	if x, ok := top["agent"]; ok {
		am, err := object(x, orderedKeys(x)...)
		if err != nil || len(am) > MaxAgents {
			return nil, firstErr(err, ErrSchema)
		}
		for name, av := range am {
			if !agentRe.MatchString(name) {
				return nil, ErrSchema
			}
			a, err := decodeAgent(av)
			if err != nil {
				return nil, err
			}
			b.Agents[name] = a
		}
	}
	return b, nil
}

// orderedKeys lists the keys of an object whose keys are free names (provider ids, model ids, agent names); the names are checked by their own pattern.
func orderedKeys(v any) []string {
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	return ks
}

func firstErr(a, b error) error {
	if a != nil {
		return a
	}
	return b
}

func decodeProvider(v any) (Provider, error) {
	var p Provider
	m, err := object(v, "name", "options", "models")
	if err != nil {
		return p, err
	}
	if x, ok := m["name"]; ok {
		if p.Name, err = text(x, maxText, nil); err != nil {
			return p, err
		}
	}
	if x, ok := m["options"]; ok {
		om, err := object(x, "apiKey", "baseURL")
		if err != nil {
			return p, err
		}
		if k, ok := om["apiKey"]; ok {
			km, ok := k.(map[string]any)
			if !ok {
				return p, ErrLiteral
			}
			if _, err := object(km, "secret"); err != nil {
				return p, ErrLiteral
			}
			ref, ok := km["secret"].(string)
			if !ok || !secretRe.MatchString(ref) {
				return p, ErrLiteral
			}
			if IsReservedSecret(ref) {
				return p, ErrReserved
			}
			p.KeyRef = ref
		}
		if u, ok := om["baseURL"]; ok {
			if p.BaseURL, err = baseURL(u); err != nil {
				return p, err
			}
		}
	}
	p.Models = map[string]Model{}
	if x, ok := m["models"]; ok {
		mm, err := object(x, orderedKeys(x)...)
		if err != nil || len(mm) > MaxModels {
			return p, firstErr(err, ErrSchema)
		}
		for id, mv := range mm {
			if !modelIDRe.MatchString(id) {
				return p, ErrSchema
			}
			e, err := object(mv, "name")
			if err != nil {
				return p, err
			}
			var md Model
			if n, ok := e["name"]; ok {
				if md.Name, err = text(n, maxText, nil); err != nil {
					return p, err
				}
			}
			p.Models[id] = md
		}
	}
	return p, nil
}

func decodeAgent(v any) (Agent, error) {
	var a Agent
	m, err := object(v, "description", "model", "prompt", "temperature")
	if err != nil {
		return a, err
	}
	if x, ok := m["description"]; ok {
		if a.Description, err = text(x, maxText, nil); err != nil {
			return a, err
		}
	}
	if x, ok := m["model"]; ok {
		if a.Model, err = text(x, 130, modelRefRe); err != nil {
			return a, err
		}
	}
	if x, ok := m["prompt"]; ok {
		if a.Prompt, err = text(x, maxPrompt, nil); err != nil {
			return a, err
		}
	}
	if x, ok := m["temperature"]; ok {
		n, ok := x.(json.Number)
		if !ok {
			return a, ErrSchema
		}
		f, err := n.Float64()
		if err != nil || f < 0 || f > maxTemperature {
			return a, ErrSchema
		}
		a.Temperature = &f
	}
	return a, nil
}

// ---- output ----

type refOut struct {
	Secret string `json:"secret"`
}
type optsOut struct {
	APIKey  any    `json:"apiKey,omitempty"`
	BaseURL string `json:"baseURL,omitempty"`
}
type modelOut struct {
	Name string `json:"name,omitempty"`
}
type providerOut struct {
	Name    string              `json:"name,omitempty"`
	Options *optsOut            `json:"options,omitempty"`
	Models  map[string]modelOut `json:"models,omitempty"`
}
type agentOut struct {
	Description string   `json:"description,omitempty"`
	Model       string   `json:"model,omitempty"`
	Prompt      string   `json:"prompt,omitempty"`
	Temperature *float64 `json:"temperature,omitempty"`
}
type docOut struct {
	Model      string                 `json:"model,omitempty"`
	SmallModel string                 `json:"small_model,omitempty"`
	Provider   map[string]providerOut `json:"provider,omitempty"`
	Agent      map[string]agentOut    `json:"agent,omitempty"`
}

// emit builds the document; key maps a reference to what is written for it (the reference itself, or the resolved value).
func (b *Body) emit(key func(ref string) (any, error)) ([]byte, error) {
	d := docOut{Model: b.Model, SmallModel: b.SmallModel}
	if len(b.Providers) > 0 {
		d.Provider = map[string]providerOut{}
	}
	for id, p := range b.Providers {
		po := providerOut{Name: p.Name}
		if p.KeyRef != "" || p.BaseURL != "" {
			po.Options = &optsOut{BaseURL: p.BaseURL}
			if p.KeyRef != "" {
				k, err := key(p.KeyRef)
				if err != nil {
					return nil, err
				}
				po.Options.APIKey = k
			}
		}
		if len(p.Models) > 0 {
			po.Models = map[string]modelOut{}
			for mid, m := range p.Models {
				po.Models[mid] = modelOut{Name: m.Name}
			}
		}
		d.Provider[id] = po
	}
	if len(b.Agents) > 0 {
		d.Agent = map[string]agentOut{}
	}
	for n, a := range b.Agents {
		d.Agent[n] = agentOut{Description: a.Description, Model: a.Model, Prompt: a.Prompt, Temperature: a.Temperature}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if enc.Encode(d) != nil {
		return nil, ErrSchema
	}
	return buf.Bytes(), nil
}

// Canonical decodes raw and returns the one canonical form of the body: references, never values, the same bytes whatever the order and spacing of the input.
// The profile store keeps this form, and the console rebuilds what it forwards from it.
func Canonical(raw []byte) ([]byte, error) {
	b, err := Decode(raw)
	if err != nil {
		return nil, err
	}
	return b.Canonical()
}

// Canonical is the canonical form of an already decoded body.
func (b *Body) Canonical() ([]byte, error) {
	return b.emit(func(ref string) (any, error) { return refOut{Secret: ref}, nil })
}

// validKey reports whether v can be written as a key: printable, no space, no quote or backslash, bounded.
func validKey(v string) bool {
	if v == "" || len(v) > maxValue || !utf8.ValidString(v) {
		return false
	}
	for _, r := range v {
		if unicode.IsControl(r) || unicode.IsSpace(r) || unicode.Is(unicode.Cf, r) || r == '"' || r == '\\' {
			return false
		}
	}
	return true
}

// Render writes the body with every reference replaced by the value resolve gives for it. The output is deterministic (sorted keys, fixed layout) and is the only
// place a key is inlined: treat the returned bytes as a secret. A reference that cannot be resolved, or a value that cannot be a key, fails the whole render.
func Render(b *Body, resolve func(name string) (string, error)) ([]byte, error) {
	if b == nil || resolve == nil {
		return nil, ErrMissingSecret
	}
	for _, n := range b.SecretRefs() {
		if IsReservedSecret(n) {
			return nil, ErrReserved // a Body made by hand, not by Decode, is held to the same rule
		}
	}
	return b.emit(func(ref string) (any, error) {
		v, err := resolve(ref)
		if err != nil {
			return nil, ErrMissingSecret // whatever the resolver said stays with it
		}
		if !validKey(v) {
			return nil, ErrValue
		}
		return v, nil
	})
}

// RenderToDir renders the body and writes it as dir/opencode.json: a regular file of mode 0600, made under an exclusive temporary name and renamed over the target
// (a link at the target is replaced, never followed). dir must be an absolute path of a real directory of this user that no one else can enter. Nothing is
// written when the render fails.
func RenderToDir(dir string, b *Body, resolve func(string) (string, error)) error {
	data, err := Render(b, resolve)
	if err != nil {
		return err
	}
	if !filepath.IsAbs(dir) {
		return ErrDir
	}
	fi, err := os.Lstat(dir)
	if err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 || fi.Mode().Perm()&0o077 != 0 {
		return ErrDir
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != os.Geteuid() {
		return ErrDir
	}
	var rnd [8]byte
	if _, err := randRead(rnd[:]); err != nil {
		return ErrWrite
	}
	tmp := filepath.Join(dir, "."+FileName+"."+hex.EncodeToString(rnd[:])+".tmp")
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return ErrWrite
	}
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmp)
		}
	}()
	if f.Chmod(0o600) != nil {
		_ = f.Close()
		return ErrWrite
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return ErrWrite
	}
	if f.Sync() != nil || f.Close() != nil {
		return ErrWrite
	}
	target := filepath.Join(dir, FileName)
	if os.Rename(tmp, target) != nil {
		return ErrWrite
	}
	ok = true
	if fi, err := os.Lstat(target); err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o600 {
		return ErrWrite
	}
	return nil
}
