package claudecode

// ADR-021 A1 slice S3 (D41, D44): root admission and discovery for claudecode: sessions in the single-user mode, by the
// names-only resolution of section 3.3. The Bridge lists the NAMES under ~/.claude/projects, resolves each candidate name
// to the real directories that encode to it by walking the filesystem (lstat and directory names only), and admits a
// session only when exactly one real directory resolves, it lies under an allowed root and nothing is ambiguous. No
// transcript is ever opened (TreeFS has no way to open a file), the directory name is never decoded, no symlink is
// followed, nothing is cached across calls, and every call has one total budget.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"
	"time"
)

// NodeInfo is what the resolution learns about one path: type and identity, never content.
type NodeInfo struct {
	Mode  fs.FileMode
	Dev   uint64
	Ino   uint64
	MTime time.Time
}

func (n NodeInfo) isDir() bool     { return n.Mode&fs.ModeDir != 0 }
func (n NodeInfo) isSymlink() bool { return n.Mode&fs.ModeSymlink != 0 }
func (n NodeInfo) isRegular() bool { return n.Mode.IsRegular() }

// DirReader reads the entry names of one directory in chunks, so the call budget bites while reading.
type DirReader interface {
	Next(n int) (names []string, done bool, err error)
	Close() error
}

// TreeFS is the filesystem seam of the resolution (production: OSTree, tests: a fake with a recorded-open sentinel). It has
// no way to open a file: the only reads are lstat and the names of a directory.
type TreeFS interface {
	Lstat(path string) (NodeInfo, error)
	OpenDir(path string) (DirReader, error)
}

// DiscoveryLimits are the per-call bounds of section 3.3 item 9. A zero field takes its default.
type DiscoveryLimits struct {
	Time       time.Duration // one budget for the whole call
	Entries    int           // directory entries read and paths lstat-ed, in total
	PerName    int           // the sub-budget of one candidate name: a name over it is closed, the others go on
	Candidates int           // the cap on candidate names after the prefilter
}

// The defaults of ADR-021 A1 section 3.3.
const (
	DefaultDiscoveryTime       = 10 * time.Second
	DefaultDiscoveryEntries    = 200_000
	DefaultDiscoveryPerName    = 20_000
	DefaultDiscoveryCandidates = 5000
	// maxResolvableName: a name of 200 characters or more (the truncated-plus-hash form) is never resolved.
	maxResolvableName = 199
	readChunk         = 256
)

func (l DiscoveryLimits) withDefaults() DiscoveryLimits {
	if l.Time <= 0 {
		l.Time = DefaultDiscoveryTime
	}
	if l.Entries <= 0 {
		l.Entries = DefaultDiscoveryEntries
	}
	if l.PerName <= 0 {
		l.PerName = DefaultDiscoveryPerName
	}
	if l.Candidates <= 0 {
		l.Candidates = DefaultDiscoveryCandidates
	}
	return l
}

// Discovery resolves the names under <Home>/.claude/projects to admitted sessions. It keeps no state between calls.
type Discovery struct {
	FS    TreeFS
	Home  string   // the caller's real HOME, absolute and clean
	Roots []string // the canonical allowed roots (acl.roots)
	// ConfigRoot is the Claude configuration directory whose projects tree is read: empty means <Home>/.claude. A worker
	// root's discovery reads that worker's CLAUDE_CONFIG_DIR (ADR-035 2.2 "Config root", Q7 a).
	ConfigRoot string
	// Mount is set for a Docker workspace's discovery (WIRE-1e-2, D101 item 3): its CLI runs with its cwd under Mount.Container, so the names under projects/ encode the
	// container path. A name is admitted only in that form and is resolved by walking Mount.Host (the workspace's host work directory), never "/". nil: the host's rule.
	Mount  *DiscoveryMount
	Now    func() time.Time
	Limits DiscoveryLimits
}

// DiscoveryMount is the one bind of a workspace's work directory: Container (`/work`) as the CLI sees it, Host its source on the host. Both are absolute, clean and not "/".
type DiscoveryMount struct {
	Container, Host string
}

func (m *DiscoveryMount) sound() bool {
	for _, p := range []string{m.Container, m.Host} {
		if p == "" || p == "/" || hasNonASCII(p) || !strings.HasPrefix(p, "/") || path.Clean(p) != p {
			return false
		}
	}
	return true
}

// Errors of the resolution.
var (
	// ErrNotAdmitted is matched (errors.Is) by every plain refusal; the Reason of the Refusal is for the operator, never
	// a path or a name.
	ErrNotAdmitted = errors.New("claudecode: session is not admitted by root")
	// ErrBudget is the explicit failure of a call that exceeded its budget: nothing is admitted from a partial result.
	ErrBudget = errors.New("claudecode: discovery budget exceeded")
)

// Refusal is a plain "not admitted" with a fixed reason.
type Refusal struct{ Reason string }

func (r *Refusal) Error() string {
	return "claudecode: session is not admitted by root (" + r.Reason + ")"
}
func (r *Refusal) Is(target error) bool { return target == ErrNotAdmitted }

func refuse(reason string) error { return &Refusal{Reason: reason} }

var (
	errNameBudget = errors.New("per-name budget exceeded")
	errAmbiguous  = errors.New("ambiguous name")
)

// link is one component of the admitted chain: its type bits and identity at admission.
type link struct {
	Path     string
	Kind     fs.FileMode // fs.ModeDir, fs.ModeSymlink or 0 (regular)
	Dev, Ino uint64
}

// Admitted is one session admitted by root.
type Admitted struct {
	ID         string // claudecode:<uuid>
	UUID       string
	Dir        string // the one resolved project directory: the child's cwd
	Name       string // the encoded directory name under ~/.claude/projects
	Transcript string // <home>/.claude/projects/<N>/<uuid>.jsonl, the --resume value
	MTime      time.Time
	chain      []link
}

func kindOf(m fs.FileMode) fs.FileMode { return m & (fs.ModeDir | fs.ModeSymlink | fs.ModeType) }

// ErrChainChanged is returned by Recheck when a component, device or inode differs from the admission.
var ErrChainChanged = errors.New("claudecode: the admitted path chain changed")

// Recheck lstat-s the whole recorded chain (from "/" down to the project directory and the transcript path) and refuses
// when any component, its type, its device or its inode differs from what admission recorded (ADR-021 A1 section 3.3
// item 8). It is the pre-exec recheck of the runner.
func (a Admitted) Recheck(fsys TreeFS) error {
	if len(a.chain) == 0 || fsys == nil {
		return fmt.Errorf("%w: no recorded chain", ErrChainChanged)
	}
	for _, l := range a.chain {
		info, err := fsys.Lstat(l.Path)
		if err != nil || kindOf(info.Mode) != l.Kind || info.Dev != l.Dev || info.Ino != l.Ino {
			return ErrChainChanged
		}
	}
	return nil
}

// TranscriptIdentity is the device and inode the admission recorded for the transcript itself (the last link of the chain, when its path is the transcript's).
func (a Admitted) TranscriptIdentity() (dev, ino uint64, ok bool) {
	if n := len(a.chain); n > 0 && a.chain[n-1].Path == a.Transcript && a.Transcript != "" {
		return a.chain[n-1].Dev, a.chain[n-1].Ino, true
	}
	return 0, 0, false
}

// ---- one call ------------------------------------------------------------------------------------------------

type dirRead struct {
	names    []string
	nonASCII bool
}

type call struct {
	d        *Discovery
	ctx      context.Context
	lim      DiscoveryLimits
	deadline time.Time
	total    int
	nameUsed int
	inName   bool
	cache    map[string]*dirRead // per call only: a directory is read once and nothing outlives the call
	found    []string
}

func (d *Discovery) newCall(ctx context.Context) *call {
	now := d.Now
	if now == nil {
		now = time.Now
	}
	lim := d.Limits.withDefaults()
	return &call{d: d, ctx: ctx, lim: lim, deadline: now().Add(lim.Time), cache: map[string]*dirRead{}}
}

func (c *call) now() time.Time {
	if c.d.Now != nil {
		return c.d.Now()
	}
	return time.Now()
}

// charge accounts n units (entries read or paths lstat-ed) against the one call budget and, inside a name, against that
// name's sub-budget. The total budget fails the whole call; the sub-budget closes only the name.
func (c *call) charge(n int) error {
	c.total += n
	if c.total > c.lim.Entries || c.ctx.Err() != nil || c.now().After(c.deadline) {
		return ErrBudget
	}
	if c.inName {
		c.nameUsed += n
		if c.nameUsed > c.lim.PerName {
			return errNameBudget
		}
	}
	return nil
}

func (c *call) beginName() { c.inName, c.nameUsed = true, 0 }
func (c *call) endName()   { c.inName = false }

func (c *call) lstat(p string) (NodeInfo, error) {
	if err := c.charge(1); err != nil {
		return NodeInfo{}, err
	}
	return c.d.FS.Lstat(p)
}

// readDir reads the names of a directory once per call. A read cut short by the per-name budget is not cached.
func (c *call) readDir(p string) (*dirRead, error) {
	if r, ok := c.cache[p]; ok {
		return r, nil
	}
	if err := c.charge(1); err != nil {
		return nil, err
	}
	rd, err := c.d.FS.OpenDir(p)
	if err != nil {
		return nil, refuse("a directory of the store cannot be read")
	}
	defer rd.Close()
	r := &dirRead{}
	for {
		names, done, err := rd.Next(readChunk)
		if err != nil {
			return nil, refuse("a directory of the store cannot be read")
		}
		if err := c.charge(len(names)); err != nil {
			return nil, err
		}
		for _, n := range names {
			if hasNonASCII(n) {
				r.nonASCII = true
			}
			r.names = append(r.names, n)
		}
		if done {
			break
		}
	}
	c.cache[p] = r
	return r, nil
}

func hasNonASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return true
		}
	}
	return false
}

// encode is the CLI's documented rule for an ASCII path: every byte outside [A-Za-z0-9] becomes '-'.
func encode(s string) string {
	b := []byte(s)
	for i, c := range b {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
			b[i] = '-'
		}
	}
	return string(b)
}

// rootPrefixes are the encoded allowed roots. A root with a non-ASCII byte, and "/", are not admitted by root.
func (d *Discovery) rootPrefixes() []string {
	if d.Mount != nil { // a workspace's names are the container's: only the encoded container directory is a prefix, and only of a mount of the fixed shape
		if !d.Mount.sound() {
			return nil
		}
		return []string{encode(d.Mount.Container)}
	}
	var out []string
	for _, r := range d.Roots {
		if r == "" || r == "/" || hasNonASCII(r) || path.Clean(r) != r || !strings.HasPrefix(r, "/") {
			continue
		}
		out = append(out, encode(r))
	}
	return out
}

// candidate is the cheap prefilter of item 2: a name of at most 199 characters equal to an encoded root or starting with it
// followed by '-'. A lookalike outside the root shares the prefix; the resolution decides.
func candidate(name string, prefixes []string) bool {
	if len(name) > maxResolvableName {
		return false
	}
	for _, p := range prefixes {
		if name == p || strings.HasPrefix(name, p+"-") {
			return true
		}
	}
	return false
}

func (d *Discovery) underRoot(dir string) bool {
	for _, r := range d.Roots {
		if r != "/" && (dir == r || strings.HasPrefix(dir, strings.TrimSuffix(r, "/")+"/")) {
			return true
		}
	}
	return false
}

// configRoot is the configuration directory of this discovery: ConfigRoot, or <Home>/.claude.
func (d *Discovery) configRoot() (string, error) {
	home := d.Home
	if home == "" || !path.IsAbs(home) || path.Clean(home) != home || home == "/" {
		return "", refuse("the home directory is not usable")
	}
	if d.ConfigRoot == "" {
		return home + "/.claude", nil
	}
	if !validSettingsPath(d.ConfigRoot) {
		return "", refuse("the configuration directory is not usable")
	}
	return d.ConfigRoot, nil
}

// store checks the layout of item 6: ~/.claude (or the configuration directory) and its projects directory are real
// directories (never symlinks).
func (c *call) store() (string, error) {
	root, err := c.d.configRoot()
	if err != nil {
		return "", err
	}
	for _, p := range []string{root, root + "/projects"} {
		info, err := c.lstat(p)
		if err != nil {
			if errors.Is(err, ErrBudget) {
				return "", err
			}
			return "", refuse("the session store was not found")
		}
		if info.isSymlink() || !info.isDir() {
			return "", refuse("the session store is not a real directory")
		}
	}
	return root + "/projects", nil
}

// resolveName is item 3: the real directories d with encode(d) == name, by walking names from "/" (lstat only, no symlink
// followed). More than one member stops the walk (a collision); an entry with a non-ASCII byte in a directory of the walk
// makes the name ambiguous (ADR-021 A1 section 7 S3 row, as written).
func (c *call) resolveName(name string) ([]string, error) {
	c.found = nil
	if name == "" || name[0] != '-' {
		return nil, nil
	}
	if m := c.d.Mount; m != nil {
		return c.resolveMounted(m, name)
	}
	if err := c.walk("/", name[1:]); err != nil {
		return nil, err
	}
	return c.found, nil
}

// resolveMounted is resolveName for a workspace (D101 item 3): the name is the encoded container directory, or it followed by '-' and the rest, which is walked below
// the host work directory exactly as the host's walk goes below "/". The host directory itself must be a real directory (never a link).
func (c *call) resolveMounted(m *DiscoveryMount, name string) ([]string, error) {
	if !m.sound() {
		return nil, nil
	}
	prefix := encode(m.Container)
	rest, ok := strings.CutPrefix(name, prefix)
	if !ok || rest != "" && rest[0] != '-' {
		return nil, nil
	}
	info, err := c.lstat(m.Host)
	if err != nil {
		if errors.Is(err, ErrBudget) || errors.Is(err, errNameBudget) {
			return nil, err
		}
		return nil, nil
	}
	if info.isSymlink() || !info.isDir() {
		return nil, nil
	}
	if rest == "" {
		return []string{m.Host}, nil
	}
	if err := c.walk(m.Host, rest[1:]); err != nil {
		return nil, err
	}
	return c.found, nil
}

var errCollision = errors.New("collision")

func (c *call) walk(cur, rem string) error {
	r, err := c.readDir(cur)
	if err != nil {
		return err
	}
	if r.nonASCII {
		return errAmbiguous
	}
	for _, e := range r.names {
		enc := encode(e)
		if enc == "" {
			continue
		}
		full := rem == enc
		if !full && !strings.HasPrefix(rem, enc+"-") {
			continue
		}
		child := path.Join(cur, e)
		info, err := c.lstat(child)
		if err != nil {
			if errors.Is(err, ErrBudget) || errors.Is(err, errNameBudget) {
				return err
			}
			continue
		}
		if info.isSymlink() || !info.isDir() {
			continue
		}
		if full {
			c.found = append(c.found, child)
			if len(c.found) > 1 {
				return errCollision
			}
			continue
		}
		if err := c.walk(child, rem[len(enc)+1:]); err != nil {
			return err
		}
	}
	return nil
}

// admit finishes one admission after the name resolved to one directory: the real-file checks of item 6, the root check
// and the recorded chain of item 8.
func (c *call) admit(projects, name, uuid, dir string) (Admitted, error) {
	if !c.d.underRoot(dir) {
		return Admitted{}, refuse("the project directory is outside every allowed root")
	}
	nameDir := projects + "/" + name
	transcript := nameDir + "/" + uuid + ".jsonl"
	ninfo, err := c.lstat(nameDir)
	if err != nil {
		return Admitted{}, c.layoutErr(err)
	}
	if ninfo.isSymlink() || !ninfo.isDir() {
		return Admitted{}, refuse("a store directory is not a real directory")
	}
	tinfo, err := c.lstat(transcript)
	if err != nil {
		return Admitted{}, c.layoutErr(err)
	}
	if tinfo.isSymlink() || !tinfo.isRegular() {
		return Admitted{}, refuse("the transcript is not a regular file")
	}
	a := Admitted{ID: SessionPrefix + uuid, UUID: uuid, Dir: dir, Name: name, Transcript: transcript, MTime: tinfo.MTime}
	// the whole chain: every prefix of the project directory and of the transcript path, from "/"
	seen := map[string]bool{}
	for _, p := range append(prefixesOf(dir), prefixesOf(transcript)...) {
		if seen[p] {
			continue
		}
		seen[p] = true
		info, err := c.lstat(p)
		if err != nil {
			return Admitted{}, c.layoutErr(err)
		}
		a.chain = append(a.chain, link{Path: p, Kind: kindOf(info.Mode), Dev: info.Dev, Ino: info.Ino})
	}
	return a, nil
}

func (c *call) layoutErr(err error) error {
	if errors.Is(err, ErrBudget) || errors.Is(err, errNameBudget) {
		return err
	}
	return refuse("a component of the store changed or vanished")
}

// prefixesOf lists "/", then every prefix of an absolute clean path, ending with the path itself.
func prefixesOf(p string) []string {
	out := []string{"/"}
	cur := ""
	for _, part := range strings.Split(strings.TrimPrefix(p, "/"), "/") {
		if part == "" {
			continue
		}
		cur += "/" + part
		out = append(out, cur)
	}
	return out
}

// Resolve admits one session by uuid, or refuses (a Refusal, matching ErrNotAdmitted) or fails closed (ErrBudget). It is
// the per-call admission: it runs on every list, get, find and send_prompt, and keeps nothing for the next call.
func (d *Discovery) Resolve(ctx context.Context, uuid string) (Admitted, error) {
	if !ValidUUID(uuid) {
		return Admitted{}, refuse("invalid session id")
	}
	c := d.newCall(ctx)
	projects, err := c.store()
	if err != nil {
		return Admitted{}, err
	}
	all, err := c.readDir(projects)
	if err != nil {
		return Admitted{}, c.mapName(err)
	}
	// item 5: the uuid must exist under exactly one project name (an lstat of projects/*/<uuid>.jsonl)
	var hits []string
	for _, n := range all.names {
		_, err := c.lstat(projects + "/" + n + "/" + uuid + ".jsonl")
		if err == nil {
			hits = append(hits, n)
		} else if errors.Is(err, ErrBudget) {
			return Admitted{}, err
		}
	}
	switch {
	case len(hits) == 0:
		return Admitted{}, refuse("no transcript carries this session id")
	case len(hits) > 1:
		return Admitted{}, refuse("the session id is present under more than one project name")
	}
	name := hits[0]
	if !candidate(name, d.rootPrefixes()) {
		return Admitted{}, refuse("the project name is not under an allowed root")
	}
	c.beginName()
	defer c.endName()
	dirs, err := c.resolveName(name)
	if err != nil {
		return Admitted{}, c.mapName(err)
	}
	if len(dirs) != 1 {
		return Admitted{}, refuse("the project name does not resolve to exactly one directory")
	}
	return c.admit(projects, name, uuid, dirs[0])
}

// Exists reports whether a transcript of uuid exists under ANY project name (an lstat of projects/*/<uuid>.jsonl, the one
// listing A1 allows), whatever its root: the collision check of ADR-035 2.2 item 2. A missing store is "no" (nothing was ever
// created); a store that is not a real directory, or a call over its budget, is an error (fail closed: nothing starts).
func (d *Discovery) Exists(ctx context.Context, uuid string) (bool, error) {
	if !ValidUUID(uuid) {
		return false, errors.New("claudecode: invalid session id")
	}
	c := d.newCall(ctx)
	root, err := d.configRoot()
	if err != nil {
		return false, err
	}
	projects := root + "/projects"
	for _, p := range []string{root, projects} {
		info, err := c.lstat(p)
		if errors.Is(err, ErrBudget) {
			return false, err
		}
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return false, nil
			}
			return false, refuse("the session store could not be read")
		}
		if info.isSymlink() || !info.isDir() {
			return false, refuse("the session store is not a real directory")
		}
	}
	all, err := c.readDir(projects)
	if err != nil {
		return false, c.mapName(err)
	}
	for _, n := range all.names {
		_, err := c.lstat(projects + "/" + n + "/" + uuid + ".jsonl")
		if err == nil {
			return true, nil
		}
		if errors.Is(err, ErrBudget) {
			return false, err
		}
	}
	return false, nil
}

// mapName turns a name-level failure into a plain refusal and leaves the budget error as it is.
func (c *call) mapName(err error) error {
	switch {
	case errors.Is(err, ErrBudget):
		return err
	case errors.Is(err, errNameBudget):
		return refuse("the name exceeded its sub-budget")
	case errors.Is(err, errCollision):
		return refuse("the project name resolves to more than one directory")
	case errors.Is(err, errAmbiguous):
		return refuse("a directory of the walk holds an entry with a non-ASCII byte")
	}
	var rf *Refusal
	if errors.As(err, &rf) {
		return err
	}
	return refuse("the project name could not be resolved")
}

// List returns every session the names-only resolution admits, sorted by id, or fails closed with ErrBudget (a listing
// is never a partial set). A name over its sub-budget, ambiguous or colliding is closed and the others are admitted.
func (d *Discovery) List(ctx context.Context) ([]Admitted, error) {
	c := d.newCall(ctx)
	projects, err := c.store()
	if err != nil {
		var rf *Refusal
		if errors.As(err, &rf) {
			return nil, nil // layout drift: nothing is admitted, the caller reports it
		}
		return nil, err
	}
	all, err := c.readDir(projects)
	if err != nil {
		var rf *Refusal
		if errors.As(err, &rf) {
			return nil, nil
		}
		return nil, err
	}
	prefixes := d.rootPrefixes()
	var cands []string
	for _, n := range all.names {
		if candidate(n, prefixes) {
			cands = append(cands, n)
		}
	}
	if len(cands) > c.lim.Candidates {
		return nil, fmt.Errorf("%w: more than %d candidate project names", ErrBudget, c.lim.Candidates)
	}
	sort.Strings(cands)
	byUUID := map[string][]Admitted{}
	for _, name := range cands {
		if err := d.listName(c, projects, name, byUUID); err != nil {
			return nil, err
		}
	}
	// item 5, linear and equal to Resolve: Resolve refuses a uuid that has a transcript entry (an lstat of
	// projects/<name>/<uuid>.jsonl succeeds) under more than one project name. So EVERY project name is counted, the admitted
	// ones included (their listing is already read and cached for this call), by the .jsonl entries its directory lists, whether
	// or not that entry was itself admitted (a symlinked transcript is still an entry). A name that cannot be opened as a
	// directory (a symlink or a stray file) is counted the way Resolve does, by an lstat per candidate uuid, never skipped.
	names := map[string]int{}
	// hit counts the name `n` for `uuid` exactly as Resolve does: an lstat of projects/<n>/<uuid>.jsonl succeeds. A listed
	// entry that this lstat cannot confirm (a directory that is readable but not searchable) is not a hit.
	hit := func(n, uuid string) error {
		if _, err := c.lstat(projects + "/" + n + "/" + uuid + ".jsonl"); err == nil {
			names[uuid]++
		} else if errors.Is(err, ErrBudget) {
			return err
		}
		return nil
	}
	for _, n := range all.names {
		nr, err := c.readDir(projects + "/" + n)
		if err == nil {
			seen := map[string]bool{}
			for _, e := range nr.names {
				// Entry names are compared case-insensitively: on a case-insensitive filesystem an upper-case spelling is
				// reached by Resolve's lstat of the lower-case name, and that lstat is what confirms it below.
				if uuid, ok := strings.CutSuffix(strings.ToLower(e), ".jsonl"); ok && byUUID[uuid] != nil && !seen[uuid] {
					seen[uuid] = true
					if err := hit(n, uuid); err != nil {
						return nil, err
					}
				}
			}
			continue
		}
		if errors.Is(err, ErrBudget) {
			return nil, err
		}
		for uuid := range byUUID {
			if err := hit(n, uuid); err != nil {
				return nil, err
			}
		}
	}
	var out []Admitted
	for uuid, list := range byUUID {
		if len(list) != 1 || names[uuid] != 1 {
			continue // the same uuid under two names, in any form Resolve would count
		}
		out = append(out, list[0])
	}
	if len(out) > MaxSessions {
		return nil, fmt.Errorf("%w: more than %d admitted sessions", ErrBudget, MaxSessions)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// listName resolves one candidate name and, when it admits, lists the uuids stored under it.
func (d *Discovery) listName(c *call, projects, name string, byUUID map[string][]Admitted) error {
	c.beginName()
	defer c.endName()
	dirs, err := c.resolveName(name)
	if err != nil {
		if errors.Is(err, ErrBudget) {
			return err
		}
		return nil // this name is closed: over its sub-budget, ambiguous or colliding
	}
	if len(dirs) != 1 || !d.underRoot(dirs[0]) {
		return nil
	}
	nr, err := c.readDir(projects + "/" + name)
	if err != nil {
		if errors.Is(err, ErrBudget) {
			return err
		}
		return nil
	}
	for _, e := range nr.names {
		uuid, ok := strings.CutSuffix(e, ".jsonl")
		if !ok || !ValidUUID(uuid) {
			continue
		}
		a, err := c.admit(projects, name, uuid, dirs[0])
		if err != nil {
			if errors.Is(err, ErrBudget) {
				return err
			}
			continue
		}
		byUUID[uuid] = append(byUUID[uuid], a)
	}
	return nil
}
