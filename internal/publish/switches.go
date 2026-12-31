package publish

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"github.com/nevzatcirak/cirak/internal/projects"
)

// PUB-3 (ADR-022 A3 section 14, task #2169): what the console sets. Two switches, both OFF until a person turns them on (D151, PUB-DQ-2): the operator's, and one per project. The file
// `publish_switches.json` is the Bridge's own, in the registry directory (outside every root a container sees), 0600, written atomically and read strictly; a file that cannot be read is
// "off" everywhere (fail closed). The token form's store is `publish.credential_file` itself (D151): the form writes the value there, and nothing but that file holds it; the state below
// holds only WHEN it was set and when it expires.

const switchesFile = "publish_switches.json"

// Visibility is what the Bridge knows of a repository's visibility. Unknown is treated as public (fail closed): the call that reads it is PUB-2's GitHub client, not built in this slice.
type Visibility int

const (
	VisibilityUnknown Visibility = iota
	VisibilityPrivate
	VisibilityPublic
)

// Private reports whether the repository is known to be private; unknown and public are both "not private".
func (v Visibility) Private() bool { return v == VisibilityPrivate }

// SwitchView is what one publication reads: the operator's switch, the project's, and whether the project's switch says yes to a public (or unknown) repository.
type SwitchView struct {
	OperatorOn bool
	ProjectOn  bool
	PublicOK   bool
	// OwnKey is the project's choice of its own key (PROJECT-KEY, #2717); false is the common key.
	OwnKey bool
}

// SwitchReader is what the publisher reads at every call.
type SwitchReader interface {
	View(project string) (SwitchView, error)
}

// Statement is what the operator says when he switches publishing on where a harness with a shell runs as the Bridge's own user (D155, D156): BOTH of these, which the Bridge cannot verify.
type Statement struct {
	OneRepository bool // the token is a fine-grained token scoped to ONE repository
	MainRuleset   bool // `main` of that repository is protected by a ruleset
}

// Both reports whether both conditions were stated.
func (s Statement) Both() bool { return s.OneRepository && s.MainRuleset }

type opSwitch struct {
	On             bool   `json:"on"`
	By             string `json:"by,omitempty"`
	At             string `json:"at,omitempty"`
	SameUserStated bool   `json:"same_user_stated,omitempty"`
}

type projSwitch struct {
	On       bool   `json:"on"`
	PublicOK bool   `json:"public_ok,omitempty"`
	By       string `json:"by,omitempty"`
	At       string `json:"at,omitempty"`
	// MRG-2 (ADR-022 A4 section 2): merging from Chat. "" is off; "ask" is "ask me each time". The setting is bound to the repository and to the token it was made with: another remote, or a token
	// set again (a different token can be a different account, G8), and it reads as off.
	Merge        string `json:"merge,omitempty"`
	MergeMethod  string `json:"merge_method,omitempty"`
	MergeRemote  string `json:"merge_remote,omitempty"`
	MergeTokenAt string `json:"merge_token_at,omitempty"`
	// Key is "own" when the project publishes with a key of its own (PROJECT-KEY, #2717, D211); "" is the common key. Nothing else is written or read.
	Key string `json:"key,omitempty"`
}

type tokenState struct {
	Set     bool   `json:"set"`
	Expires string `json:"expires,omitempty"` // YYYY-MM-DD, the day the token stops working (the person's own statement)
	By      string `json:"by,omitempty"`
	At      string `json:"at,omitempty"`
}

type switchState struct {
	V        int                   `json:"v"`
	Operator opSwitch              `json:"operator"`
	Token    tokenState            `json:"token"`
	Projects map[string]projSwitch `json:"projects"`
}

// Switches is the store of the console's switches and of the token form's metadata.
type Switches struct {
	dir  string
	cred string
	// SameUser is true where a harness with a shell may run as the Bridge's own user (D155): switching the operator key on then needs the Statement.
	SameUser bool
	// AcceptSameUser is publish.accept_same_user: the operator accepted that an agent running as the Bridge's user may read the keys (D155, D156). Without it a key of a project's own is refused where SameUser.
	AcceptSameUser bool
	mu             sync.Mutex
	now            func() time.Time
}

// NewSwitches builds the store in the registry directory; credentialFile is publish.credential_file, the form's store.
func NewSwitches(registryDir, credentialFile string, sameUser bool) *Switches {
	return &Switches{dir: registryDir, cred: credentialFile, SameUser: sameUser, now: time.Now}
}

// SetClock replaces the clock (a test's).
func (s *Switches) SetClock(now func() time.Time) { s.now = now }

func (s *Switches) load() (switchState, error) {
	st := switchState{V: 1, Projects: map[string]projSwitch{}}
	b, err := readRegular(s.dir, switchesFile)
	if errors.Is(err, fs.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var got switchState
	if err := dec.Decode(&got); err != nil || got.V != 1 || dec.More() {
		return st, errors.New("the switches file is not the shape the Bridge writes")
	}
	if got.Projects == nil {
		got.Projects = map[string]projSwitch{}
	}
	for name := range got.Projects {
		if projects.ValidName(name) != nil {
			return st, errors.New("the switches file holds a name the Bridge does not write")
		}
	}
	return got, nil
}

func (s *Switches) save(st switchState) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return writeAtomic(s.dir, switchesFile, append(b, '\n'))
}

// writeAtomic writes dir/name through a temporary file of the Bridge's own (0600) renamed over, so a reader sees the old file or the new one.
func writeAtomic(dir, name string, data []byte) error {
	tmp, err := os.CreateTemp(dir, name+".tmp-")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(data)
	if werr == nil {
		werr = tmp.Sync()
	}
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Chmod(tmp.Name(), 0o600)
	}
	if werr != nil {
		_ = os.Remove(tmp.Name())
		return werr
	}
	if err := os.Rename(tmp.Name(), filepath.Join(dir, name)); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return nil
}

// View is the SwitchReader: a file that cannot be read answers an error, and the publisher then refuses as "off".
func (s *Switches) View(project string) (SwitchView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.load()
	if err != nil {
		return SwitchView{}, err
	}
	p := st.Projects[project]
	return SwitchView{OperatorOn: st.Operator.On, ProjectOn: p.On, PublicOK: p.PublicOK, OwnKey: p.Key == keyOwn}, nil
}

// Reasons of a refusal, closed words (they travel as the answer's `reason`).
const (
	ReasonStatement  = "same_user_unstated" // the same-user case and not both conditions stated
	ReasonKeyExposed = "key_exposed"        // a key of its own is not taken where the agent may read it (same user, exposure not accepted)
	ReasonUnknownPrj = "project_unknown"
	ReasonStore      = "store"
	ReasonBadToken   = "bad_token"
	ReasonClassic    = "classic_token"
	ReasonBadExpiry  = "bad_expiry"
	ReasonNoStore    = "no_store"
	ReasonProjectOff = "project_off"       // merging cannot be set where publishing is off
	ReasonBadMerge   = "bad_merge"         // a level or a method the Bridge does not know
	ReasonAllowLater = "merge_allow_later" // "Chat may merge" is MRG-3 and a second yes of the maintainer's after one live merge (D182)
	ReasonNoRemote   = "no_remote"
)

// Refusal is a refusal with a closed reason.
type Refusal struct{ Reason string }

func (r *Refusal) Error() string { return r.Reason }

// ClosedReason is the word the console's answer carries.
func (r *Refusal) ClosedReason() string { return r.Reason }

// SetOperator switches the operator's key. Switching ON where a harness with a shell may run as the Bridge's user needs the Statement with BOTH conditions (D155, D156): the Bridge cannot
// verify either, and says so on the page; without both the switch stays off. Switching off needs nothing and clears the statement.
func (s *Switches) SetOperator(on bool, st Statement, operator string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.load()
	if err != nil {
		return &Refusal{ReasonStore}
	}
	if on && s.SameUser && !st.Both() {
		return &Refusal{ReasonStatement}
	}
	state.Operator = opSwitch{On: on, By: operator, At: s.now().UTC().Format(time.RFC3339), SameUserStated: on && s.SameUser && st.Both()}
	if err := s.save(state); err != nil {
		return &Refusal{ReasonStore}
	}
	return nil
}

// SetProject switches one project's key. publicOK is the project's own explicit yes to a public repository (and to one the Bridge cannot read the visibility of); it is stored only with on.
func (s *Switches) SetProject(name string, on, publicOK bool, operator string) error {
	if projects.ValidName(name) != nil {
		return &Refusal{ReasonUnknownPrj}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.load()
	if err != nil {
		return &Refusal{ReasonStore}
	}
	prev := state.Projects[name]
	next := projSwitch{On: on, PublicOK: on && publicOK, By: operator, At: s.now().UTC().Format(time.RFC3339), Key: prev.Key} // the choice of the key is not the switch's to change
	if on {                                                                                                                   // publishing stays on: the merge setting stays; switching publishing off drops it
		next.Merge, next.MergeMethod, next.MergeRemote, next.MergeTokenAt = prev.Merge, prev.MergeMethod, prev.MergeRemote, prev.MergeTokenAt
	}
	state.Projects[name] = next
	if err := s.save(state); err != nil {
		return &Refusal{ReasonStore}
	}
	return nil
}

// MergeMethods are the ways the setting may name; Chat never chooses one.
var MergeMethods = []string{"squash", "merge", "rebase"}

// SetMerge sets one project's merging from Chat: "off", or "ask" with the method and the repository it is for (the remote the project has now). Only where publishing is on for the project;
// "allow" is not offered yet (a second yes of the maintainer's, after one live merge: D182).
func (s *Switches) SetMerge(name, level, method, remote, operator string) error {
	if projects.ValidName(name) != nil {
		return &Refusal{ReasonUnknownPrj}
	}
	if level == "allow" {
		return &Refusal{ReasonAllowLater}
	}
	if level != "off" && level != "ask" {
		return &Refusal{ReasonBadMerge}
	}
	if method == "" {
		method = "squash"
	}
	okMethod := false
	for _, m := range MergeMethods {
		okMethod = okMethod || m == method
	}
	if level == "ask" && (!okMethod || remote == "") {
		if remote == "" && okMethod {
			return &Refusal{ReasonNoRemote}
		}
		return &Refusal{ReasonBadMerge}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.load()
	if err != nil {
		return &Refusal{ReasonStore}
	}
	p := state.Projects[name]
	if level == "off" {
		p.Merge, p.MergeMethod, p.MergeRemote, p.MergeTokenAt = "", "", "", ""
	} else {
		if !p.On {
			return &Refusal{ReasonProjectOff}
		}
		at, _ := s.tokenAt(state, name, p) // the key this project publishes with: the common one's time, or its own
		p.Merge, p.MergeMethod, p.MergeRemote, p.MergeTokenAt = "ask", method, remote, at
	}
	p.By, p.At = operator, s.now().UTC().Format(time.RFC3339)
	state.Projects[name] = p
	if err := s.save(state); err != nil {
		return &Refusal{ReasonStore}
	}
	return nil
}

// MergeSetting is what a call to merge reads: the level that holds NOW ("" is off) and the method. It holds only while the operator's key and the project's are on, the repository is the one the
// setting was made for, and the token is the one it was made with. A file that cannot be read is off.
func (s *Switches) MergeSetting(project, remote string) (level, method string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.load()
	if err != nil {
		return "", "", err
	}
	p := st.Projects[project]
	at, set := s.tokenAt(st, project, p)
	if !st.Operator.On || !p.On || p.Merge != "ask" || p.MergeRemote != remote || p.MergeTokenAt != at || !set {
		return "", "", nil
	}
	return p.Merge, p.MergeMethod, nil
}

// fineGrained is the shape of a fine-grained personal access token. A classic token (`ghp_`) reaches every repository of its owner and cannot be scoped to one (D156 condition 1): refused.
var fineGrained = regexp.MustCompile(`^github_pat_[A-Za-z0-9_]{20,289}$`) // 300 bytes in all: what PUB-2 reads from the helper

var classicToken = regexp.MustCompile(`^(ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,295}$`)

// MaxTokenLifetime bounds the expiry a person may state (the runbook says 30 to 90 days; a year is the most GitHub allows without a long-lived exception).
const MaxTokenLifetime = 366 * 24 * time.Hour

// ParseExpiry reads YYYY-MM-DD and checks it lies after today and within MaxTokenLifetime.
func ParseExpiry(s string, now time.Time) (time.Time, bool) {
	t, err := time.Parse("2006-01-02", s)
	if err != nil || t.Format("2006-01-02") != s {
		return time.Time{}, false
	}
	today := time.Date(now.UTC().Year(), now.UTC().Month(), now.UTC().Day(), 0, 0, 0, 0, time.UTC)
	if !t.After(today) || t.After(today.Add(MaxTokenLifetime)) {
		return time.Time{}, false
	}
	return t, true
}

// SetToken stores the token in publish.credential_file (0600, atomically) and records WHEN it expires. The value is never returned, logged or audited: the caller's only output is nil or a Refusal.
func (s *Switches) SetToken(token, expires, operator string) error {
	if s.cred == "" {
		return &Refusal{ReasonNoStore}
	}
	if classicToken.MatchString(token) {
		return &Refusal{ReasonClassic}
	}
	if !fineGrained.MatchString(token) {
		return &Refusal{ReasonBadToken}
	}
	exp, ok := ParseExpiry(expires, s.now())
	if !ok {
		return &Refusal{ReasonBadExpiry}
	}
	if fi, err := os.Lstat(s.cred); err == nil && !fi.Mode().IsRegular() {
		return &Refusal{ReasonStore} // a link or a directory where the file should be: never written through
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.load()
	if err != nil {
		return &Refusal{ReasonStore}
	}
	if err := writeAtomic(filepath.Dir(s.cred), filepath.Base(s.cred), []byte(token+"\n")); err != nil {
		return &Refusal{ReasonStore}
	}
	state.Token = tokenState{Set: true, Expires: exp.Format("2006-01-02"), By: operator, At: s.now().UTC().Format(time.RFC3339)}
	if err := s.save(state); err != nil {
		return &Refusal{ReasonStore}
	}
	return nil
}

// ClearToken removes the stored token and its metadata.
func (s *Switches) ClearToken(operator string) error {
	if s.cred == "" {
		return &Refusal{ReasonNoStore}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.load()
	if err != nil {
		return &Refusal{ReasonStore}
	}
	if fi, err := os.Lstat(s.cred); err == nil {
		if !fi.Mode().IsRegular() {
			return &Refusal{ReasonStore}
		}
		if err := os.Remove(s.cred); err != nil {
			return &Refusal{ReasonStore}
		}
	}
	state.Token = tokenState{}
	if err := s.save(state); err != nil {
		return &Refusal{ReasonStore}
	}
	return nil
}

// Status is what the card shows: never a token, never a path.
type Status struct {
	OperatorOn      bool
	SameUserStated  bool
	TokenSet        bool
	TokenExpires    string // YYYY-MM-DD
	TokenExpired    bool
	TokenUnusable   bool // a file is there (empty or not) but the Bridge refuses to use it (owner, mode, links, ancestors)
	TokenNotRegular bool // what is there is a link, a directory or another kind of file: the form never writes through it, it is removed on the host
	ProjectOn       map[string]bool
	ProjectPublicOK map[string]bool
	// ProjectMerge is the level each project has stored ("ask"), and ProjectMergeMethod its method; a setting the token has outlived or another remote reads as off through MergeSetting.
	ProjectMerge       map[string]string
	ProjectMergeMethod map[string]string
	// PROJECT-KEY (#2717): ProjectKeyOwn is true for a project that chose its own key; ProjectKey is the state of a project's own key file where there is one or the project chose it.
	ProjectKeyOwn map[string]bool
	ProjectKey    map[string]OwnKeyStatus
}

// Status reads the whole state for the card.
func (s *Switches) Status() (Status, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.load()
	if err != nil {
		return Status{}, err
	}
	out := Status{OperatorOn: st.Operator.On, SameUserStated: st.Operator.SameUserStated, ProjectOn: map[string]bool{}, ProjectPublicOK: map[string]bool{}, ProjectMerge: map[string]string{}, ProjectMergeMethod: map[string]string{}, ProjectKeyOwn: map[string]bool{}, ProjectKey: map[string]OwnKeyStatus{}}
	// the file is the truth: a token the operator put there by hand is "set" too, with no expiry said
	if fi, statErr := os.Lstat(s.cred); statErr == nil && s.cred != "" {
		out.TokenSet = fi.Mode().IsRegular() && fi.Size() > 0 // an empty file (the operator's placeholder) is no token
		out.TokenNotRegular = !fi.Mode().IsRegular()
		out.TokenUnusable = projects.CheckCredentialFile(s.cred, "publish.credential_file") != nil // present in any state: empty, link, directory, mode
	}
	out.TokenExpires = st.Token.Expires
	if exp, err := time.Parse("2006-01-02", st.Token.Expires); err == nil && !s.now().UTC().Before(exp.Add(24*time.Hour)) {
		out.TokenExpired = true
	}
	for n, p := range st.Projects {
		out.ProjectOn[n], out.ProjectPublicOK[n] = p.On, p.PublicOK
		if at, _ := s.tokenAt(st, n, p); p.Merge != "" && p.MergeTokenAt == at {
			out.ProjectMerge[n], out.ProjectMergeMethod[n] = p.Merge, p.MergeMethod
		}
		if p.Key == keyOwn {
			out.ProjectKeyOwn[n] = true
		}
		if ks := OwnKeyState(s.dir, n, s.now()); ks.Set || ks.Unusable || p.Key == keyOwn {
			out.ProjectKey[n] = ks
		}
	}
	return out, nil
}

// VisibilityFunc reads a repository's visibility. PUB-2 builds the real one (the GitHub client); until then none is set and every repository is "unknown", which is treated as public.
type VisibilityFunc func(ctx context.Context, rem projects.Remote) Visibility

// keyOwn is the one value of the choice besides the default.
const keyOwn = "own"

// tokenAt is when the key this project publishes with was set, and whether it is set: the common token's, or the project's own. A merge setting is bound to it (a key set again can be another account).
func (s *Switches) tokenAt(st switchState, project string, p projSwitch) (at string, set bool) {
	if p.Key == keyOwn {
		ks := OwnKeyState(s.dir, project, s.now())
		return ks.At, ks.Set && ks.At != ""
	}
	return st.Token.At, st.Token.Set
}

// SetKeyChoice sets which key a project publishes with: its own (own true) or the common one. Choosing a key does not change the other: a project that chose its own key and has none is refused at
// publication (publish_no_credential), it never uses the common key (D211). A change drops the project's merge setting, which is bound to the key it was made with.
func (s *Switches) SetKeyChoice(name string, own bool, operator string) error {
	if projects.ValidName(name) != nil {
		return &Refusal{ReasonUnknownPrj}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.load()
	if err != nil {
		return &Refusal{ReasonStore}
	}
	p := state.Projects[name]
	want := ""
	if own {
		want = keyOwn
	}
	if p.Key == want {
		return nil
	}
	p.Key = want
	p.Merge, p.MergeMethod, p.MergeRemote, p.MergeTokenAt = "", "", "", ""
	p.By, p.At = operator, s.now().UTC().Format(time.RFC3339)
	state.Projects[name] = p
	if err := s.save(state); err != nil {
		return &Refusal{ReasonStore}
	}
	return nil
}

// SetProjectKey stores a project's own key, the repository it is for ("<org>/<repo>", the project's remote now) and its expiry (the rules of the common one: fine-grained only, an expiry within a year). It does not choose it. The project's merge setting is dropped (a
// different key can be a different account).
func (s *Switches) SetProjectKey(name, remote, token, expires, operator string) error {
	if s.SameUser && !s.AcceptSameUser { // the deny list cannot cover a file that appears after the start (no glob): where the agent may read it, it is not written
		return &Refusal{ReasonKeyExposed}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.load()
	if err != nil {
		return &Refusal{ReasonStore}
	}
	if err := setOwnKey(s.dir, name, remote, token, expires, operator, s.now()); err != nil {
		return err
	}
	p := state.Projects[name] // a record is made when there is none, so the page lists the key
	p.Merge, p.MergeMethod, p.MergeRemote, p.MergeTokenAt = "", "", "", ""
	state.Projects[name] = p
	if err := s.save(state); err != nil {
		return &Refusal{ReasonStore}
	}
	return nil
}

// ClearProjectKey removes a project's own key and its record. The choice stays as it is: a project that chose its own key is then refused at publication until a key is set or the common one is
// chosen; nothing falls back by itself.
func (s *Switches) ClearProjectKey(name, operator string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.load()
	if err != nil {
		return &Refusal{ReasonStore}
	}
	if err := clearOwnKey(s.dir, name); err != nil {
		return err
	}
	if p, ok := state.Projects[name]; ok && p.Merge != "" && p.Key == keyOwn {
		p.Merge, p.MergeMethod, p.MergeRemote, p.MergeTokenAt = "", "", "", ""
		state.Projects[name] = p
		if err := s.save(state); err != nil {
			return &Refusal{ReasonStore}
		}
	}
	return nil
}

// ForgetProjectKey is what removing a project does to its key (PROJECT-REMOVE, onboarding again): the key and its record go, and the choice with them, and it says whether there was a key (so the
// caller can say so; a key is never left behind silently). It returns whether a key file was there.
func (s *Switches) ForgetProjectKey(name string) (had bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, lerr := s.load()
	if lerr != nil {
		return false, &Refusal{ReasonStore}
	}
	if _, serr := os.Lstat(OwnKeyFile(s.dir, name)); serr == nil {
		had = true
	}
	if err := clearOwnKey(s.dir, name); err != nil {
		return had, err
	}
	if p, ok := state.Projects[name]; ok && p.Key != "" {
		p.Key = ""
		state.Projects[name] = p
		if err := s.save(state); err != nil {
			return had, &Refusal{ReasonStore}
		}
	}
	return had, nil
}
