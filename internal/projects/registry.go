package projects

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/nevzatcirak/cirak/internal/owner"
	"io"
	"os"
	"sort"
	"sync"
	"syscall"
	"time"
)

// FileName is the registry file inside the registry directory.
const FileName = "projects.json"

const (
	fileBound = 256 << 10
	tmpPrefix = ".projects.tmp-"
	timeForm  = "2006-01-02T15:04:05Z"
	fileV     = 1
)

// The states of a project (ADR-033 section 3). S1 only ever writes "registered"; the other states belong to later slices and are accepted when read.
const (
	StateRegistered   = "registered"
	StateCloning      = "cloning"
	StateCloned       = "cloned"
	StateCloneFailed  = "clone_failed"
	StateSessionReady = "session_ready"
	StatePaused       = "paused"
	// StateRemoving is a project whose removal has begun (PROJECT-REMOVE, FIX-2800-2): no workspace, agent, fetch or clone of it starts, and the mark is in projects.json, so it holds after a restart.
	StateRemoving = "removing"
)

var states = map[string]bool{StateRegistered: true, StateCloning: true, StateCloned: true, StateCloneFailed: true, StateSessionReady: true, StatePaused: true, StateRemoving: true}

// Entry is one registered project: {name, remote: "<org>/<repo>", harnesses, trust_instructions, state, created_at}. It carries no path, no URL and no
// credential: the clone directory is <clone_root>/<name> and the URL is built from the remote.
type Entry struct {
	Name              string   `json:"name"`
	Remote            string   `json:"remote"`
	Harnesses         []string `json:"harnesses"`
	TrustInstructions bool     `json:"trust_instructions"`
	State             string   `json:"state"`
	CreatedAt         string   `json:"created_at"`
	// Steps is the state of each harness after the clone (ADR-033 section 6): closed words only.
	Steps map[string]string `json:"steps,omitempty"`
	// Limits are the project's own limits for every workspace of it (LIMITS-1, ADR-022 A2 section 5.1); nil: none set, the template's values apply. Written only by SetLimits.
	Limits *Limits `json:"limits,omitempty"`
	// Owner is the project's owner (ADR-042 M0): absent is owner.Fixed (owner.Read), which is every entry of rc.24 and every entry this release writes; an entry that names a
	// second owner never loads. Held empty in memory, so the file keeps rc.24's bytes.
	Owner string `json:"owner,omitempty"`
}

type fileBody struct {
	V       int     `json:"v"`
	Entries []Entry `json:"entries"`
	// Common (LIMITS-IN-CONSOLE, D228) is how long agents work in every project that has no value of its own; absent in a file that never had it (the old bytes read as before).
	Common *WorkLimits `json:"common,omitempty"`
}

// Registry is the Bridge-owned registry file (ADR-033 section 3): 0600, written atomically (a temp file created with O_EXCL, synced, renamed, the
// directory synced), in a 0700 directory owned by the service user, opened through an os.Root so no path component can be swapped for a symlink. The
// registry WIDENS NOTHING: every entry must satisfy the configuration allowlist at load, and one that does not is ignored with a warning.
type Registry struct {
	cfg     *Config
	enabled map[string]bool
	writer  bool
	now     func() time.Time
	// ownerOK says an owner may be written (FIX-2620): what the loader would refuse is not written. A test replaces it; the day the loader accepts a second owner, both change together.
	ownerOK func(string) error

	mu       sync.RWMutex
	root     *os.Root
	entries  map[string]Entry
	common   WorkLimits // LIMITS-IN-CONSOLE: the common value of how long agents work; the zero value is "the built-in default"
	warnings []string
	// first holds the ADR-033 S4 first-execution flags (instructions.go), in their own file so the registry file keeps its shape; firstOK is false
	// when that file could not be loaded, and then no flag is recorded and no preamble is sent.
	first       map[string]string
	firstOK     bool
	boundLogged bool
}

// Open opens the registry directory and loads the file. An absent file is the empty registry; an unreadable, unsafe or malformed file is an error (the
// state is unknown, never guessed). enabled names the harnesses this process runs; writer allows Add.
func Open(cfg *Config, enabled map[string]bool, writer bool) (*Registry, error) {
	if cfg == nil || cfg.RegistryDir == "" {
		return nil, errors.New("projects registry: no registry directory configured")
	}
	li, err := os.Lstat(cfg.RegistryDir)
	if err != nil {
		return nil, fmt.Errorf("projects registry directory: %w", err)
	}
	if li.Mode()&os.ModeSymlink != 0 || !li.IsDir() {
		return nil, errors.New("projects registry directory must be a real directory (no symlink in the final component)")
	}
	root, err := os.OpenRoot(cfg.RegistryDir)
	if err != nil {
		return nil, fmt.Errorf("projects registry directory: %w", err)
	}
	st, err := root.Stat(".")
	if err != nil || !os.SameFile(st, li) {
		root.Close()
		return nil, errors.New("projects registry directory changed while opening")
	}
	if st.Mode().Perm() != 0o700 || !ownedByUs(st) {
		root.Close()
		return nil, errors.New("projects registry directory must be owned by the service user with mode 0700")
	}
	r := &Registry{cfg: cfg, enabled: enabled, writer: writer, now: time.Now, ownerOK: owner.Check, root: root, entries: map[string]Entry{}}
	if err := r.load(); err != nil {
		root.Close()
		return nil, err
	}
	r.loadFirst()
	return r, nil
}

func ownedByUs(fi os.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Geteuid()
}

func nlink(fi os.FileInfo) uint64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Nlink)
	}
	return 0
}

// Close releases the directory handle.
func (r *Registry) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.root != nil {
		r.root.Close()
	}
}

func (r *Registry) load() error {
	li, err := r.root.Lstat(FileName)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("projects registry file: %w", err)
	}
	if li.Mode()&os.ModeSymlink != 0 || !li.Mode().IsRegular() {
		return errors.New("projects registry file is not a regular file")
	}
	if li.Mode().Perm() != 0o600 || !ownedByUs(li) || nlink(li) != 1 {
		return errors.New("projects registry file must be owned by the service user, mode 0600, single link")
	}
	if li.Size() > fileBound {
		return errors.New("projects registry file is over the size bound")
	}
	f, err := r.root.Open(FileName)
	if err != nil {
		return fmt.Errorf("projects registry file: %w", err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !os.SameFile(fi, li) {
		return errors.New("projects registry file replaced while opening")
	}
	data, err := io.ReadAll(io.LimitReader(f, fileBound+1))
	if err != nil || len(data) > fileBound {
		return errors.New("projects registry file unreadable or over the size bound")
	}
	var body fileBody
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		return errors.New("projects registry file is not valid JSON of the registry shape")
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("projects registry file has trailing data")
	}
	if body.V != fileV {
		return fmt.Errorf("projects registry file has version %d, want %d", body.V, fileV)
	}
	if body.Common != nil {
		if err := body.Common.Check(); err != nil { // a value the code would not store is not taken either: the built-in default stays
			r.warnings = append(r.warnings, "the common value of how long agents work is ignored: "+err.Error())
		} else {
			r.common = *body.Common
		}
	}
	for i, e := range body.Entries {
		if err := r.check(e); err != nil {
			r.warnings = append(r.warnings, fmt.Sprintf("registry entry %d ignored: %v", i, err))
			continue
		}
		if _, dup := r.entries[e.Name]; dup {
			r.warnings = append(r.warnings, fmt.Sprintf("registry entry %d ignored: the name is listed twice", i))
			continue
		}
		e.Owner = owner.Stored(e.Owner)
		r.entries[e.Name] = e
	}
	if len(r.entries) > r.cfg.MaxProjects {
		r.warnings = append(r.warnings, fmt.Sprintf("the registry holds %d projects, over projects.max_projects (%d): none can be added", len(r.entries), r.cfg.MaxProjects))
	}
	return nil
}

// check validates one entry against the configuration: the remote through ParseRemote with the allowlist (an entry outside it never loads), the name, the
// harnesses against the enabled set, the state against the closed set and the time.
func (r *Registry) check(e Entry) error {
	if err := ValidName(e.Name); err != nil {
		return err
	}
	if _, err := ParseRemote(e.Remote, r.cfg.RemoteAllow); err != nil {
		return err
	}
	if e.Remote != "" && len(e.Remote) > MaxRemoteInput {
		return errors.New("remote too long")
	}
	if len(e.Harnesses) == 0 {
		return errors.New("a project needs at least one harness")
	}
	if _, err := ParseHarnesses(e.Harnesses, r.enabled); err != nil {
		return err
	}
	if !states[e.State] {
		return fmt.Errorf("state %q is not a project state", e.State)
	}
	if err := owner.Check(e.Owner); err != nil {
		return err // ADR-042 M0: a second owner's project
	}
	if _, err := time.Parse(timeForm, e.CreatedAt); err != nil {
		return errors.New("created_at is not an RFC 3339 UTC time")
	}
	if e.Limits != nil && (e.Limits.IsZero() || e.Limits.Check() != nil) {
		return errors.New("limits are not within the bounds")
	}
	return checkSteps(e.Harnesses, e.Steps)
}

// Warnings returns what load ignored.
func (r *Registry) Warnings() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]string(nil), r.warnings...)
}

// List returns the registered projects sorted by name, as copies.
func (r *Registry) List() []Entry {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Entry, 0, len(r.entries))
	for _, e := range r.entries {
		e.Harnesses = append([]string(nil), e.Harnesses...)
		e.Steps = copySteps(e.Steps)
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// OwnerOf is the owner of the project by name as the record states it ("" is the fixed owner), and false when no such project is held. It is the one lookup the Bridge's Owners asks for a
// project (ADR-044 P2); it does not filter by the fixed owner as Get does.
func (r *Registry) OwnerOf(name string) (string, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	e, ok := r.entries[name]
	return e.Owner, ok
}

// Get returns one project by name, as a copy.
func (r *Registry) Get(name string) (Entry, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	e, ok := r.entries[name]
	ok = ok && owner.Read(e.Owner) == owner.OwnerOf(name) // ADR-042 M0: by name and owner
	if ok {
		e.Harnesses = append([]string(nil), e.Harnesses...)
		e.Steps = copySteps(e.Steps)
		if e.Limits != nil {
			l := *e.Limits
			e.Limits = &l
		}
	}
	return e, ok
}

// Writable reports whether this process holds the registry's writer role.
func (r *Registry) Writable() bool { return r.writer }

// SetState moves one project from state `from` to state `to` (compare-and-set: a project that is not in `from` is refused) and writes the file
// atomically; on any failure nothing changes in memory or on disk. The project's steps are kept. It is the write the clone makes besides Add (ADR-033 S2).
func (r *Registry) SetState(name, from, to string) error { return r.Update(name, from, to, nil) }

// Len is the number of registered projects.
func (r *Registry) Len() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.entries)
}

// Add validates and registers a project with state "registered" and writes the file atomically; on any failure nothing changes in memory or on disk.
// remote is the typed form (<org>/<repo> or github.com/<org>/<repo>); an empty harness list means the configured defaults. It never clones and never
// touches the network (ADR-033 S1); the S2 clone runner is the only code that does.
func (r *Registry) Add(name, remote string, harnesses []string, trustInstructions bool) (Entry, error) {
	return r.AddOwned(owner.Fixed, name, remote, harnesses, trustInstructions)
}

// AddOwned is Add for a project that belongs to person (ADR-044 P2: the owner is set when the project is made). The fixed owner is stored as nothing, so its file is byte-identical to
// one of before; a person that is not a plain word is refused before anything is written. A file that names another owner is still refused at load.
func (r *Registry) AddOwned(person, name, remote string, harnesses []string, trustInstructions bool) (Entry, error) {
	if person == "" {
		person = owner.Fixed
	}
	if !owner.ValidPerson(person) {
		return Entry{}, errors.New("the owner of a project is not a plain word")
	}
	if r.ownerOK == nil { // a Registry that Open did not make: closed
		return Entry{}, owner.ErrNotSupported
	}
	if err := r.ownerOK(person); err != nil {
		return Entry{}, err // FIX-2620 (R2620-A P2-1): the loader refuses this owner, so it is not written (a restart would drop the entry and free the name)
	}
	if !r.writer {
		return Entry{}, errors.New("projects registry is read-only in this process")
	}
	if err := ValidName(name); err != nil {
		return Entry{}, err
	}
	rem, err := ParseRemote(remote, r.cfg.RemoteAllow)
	if err != nil {
		return Entry{}, err
	}
	if len(harnesses) == 0 {
		harnesses = r.cfg.DefaultHarnesses
	}
	hs, err := ParseHarnesses(harnesses, r.enabled)
	if err != nil {
		return Entry{}, err
	}
	if len(hs) == 0 {
		return Entry{}, errors.New("a project needs at least one harness")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.entries[name]; dup {
		return Entry{}, errors.New("a project with this name already exists")
	}
	if len(r.entries) >= r.cfg.MaxProjects {
		return Entry{}, fmt.Errorf("projects.max_projects (%d) reached", r.cfg.MaxProjects)
	}
	e := Entry{Name: name, Remote: rem.String(), Harnesses: hs, TrustInstructions: trustInstructions, State: StateRegistered, CreatedAt: r.now().UTC().Format(timeForm), Owner: owner.Stored(person)}
	next := make(map[string]Entry, len(r.entries)+1)
	for k, v := range r.entries {
		next[k] = v
	}
	next[name] = e
	if err := r.write(next); err != nil {
		return Entry{}, err
	}
	r.entries = next
	e.Harnesses = append([]string(nil), e.Harnesses...)
	return e, nil
}

// Errors of Remove.
var (
	ErrProjectUnknown = errors.New("no such project")
	ErrProjectCloning = errors.New("the project is being cloned")
)

// Remove takes a project off the list (PROJECT-REMOVE, D219 (8)): the entry and with it its limits and steps are gone from projects.json, written atomically; on any failure nothing changes in
// memory or on disk. It touches no clone and no workspace: whether either may go is the Remover's to decide first. A project that is being cloned is refused.
func (r *Registry) Remove(name string) error {
	if r.ownerOK == nil {
		return owner.ErrNotSupported
	}
	if !r.writer {
		return errors.New("projects registry is read-only in this process")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[name]
	if !ok {
		return ErrProjectUnknown
	}
	if e.State == StateCloning {
		return ErrProjectCloning
	}
	next := make(map[string]Entry, len(r.entries))
	for k, v := range r.entries {
		if k != name {
			next[k] = v
		}
	}
	if err := r.write(next); err != nil {
		return err
	}
	r.entries = next
	return nil
}

func (r *Registry) write(entries map[string]Entry) error {
	list := make([]Entry, 0, len(entries))
	for _, e := range entries {
		list = append(list, e)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	body := fileBody{V: fileV, Entries: list}
	if !r.common.IsZero() {
		c := r.common
		body.Common = &c
	}
	if err := enc.Encode(body); err != nil {
		return err
	}
	if buf.Len() > fileBound {
		return errors.New("the registry would exceed its size bound")
	}
	return r.writeAtomic(FileName, buf.Bytes())
}

// writeAtomic replaces one file of the registry directory: a temp file created with O_EXCL (0600), synced, renamed over name, the directory synced.
func (r *Registry) writeAtomic(name string, data []byte) error {
	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return err
	}
	tmp := tmpPrefix + hex.EncodeToString(rnd[:])
	f, err := r.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("registry temp file: %w", err)
	}
	cleanup := func() { f.Close(); _ = r.root.Remove(tmp) }
	if _, err := f.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("registry write: %w", err)
	}
	if err := f.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("registry fsync: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = r.root.Remove(tmp)
		return fmt.Errorf("registry close: %w", err)
	}
	if err := r.root.Rename(tmp, name); err != nil {
		_ = r.root.Remove(tmp)
		return fmt.Errorf("registry rename: %w", err)
	}
	d, err := r.root.Open(".")
	if err != nil {
		return fmt.Errorf("registry directory fsync: %w", err)
	}
	defer d.Close()
	if err := d.Sync(); err != nil {
		return fmt.Errorf("registry directory fsync: %w", err)
	}
	return nil
}
