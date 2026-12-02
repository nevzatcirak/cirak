package runner

import (
	"encoding/json"
	"io/fs"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// ADR-021 A1 slice S2 at the runner: direct exec of the command with the caller's real HOME, the single-user argv,
// settings and environment, the overlap refusal, the command and transcript checks, and the unchanged post-init check.

const suHome = "/home/u"

func suTranscript(s claudecode.Session) (string, error) {
	return suHome + "/.claude/projects/-enc-" + filepath.Base(s.Root) + "/" + s.UUID() + ".jsonl", nil
}

func suRuntime() *claudecode.SingleUserRuntime {
	return &claudecode.SingleUserRuntime{Home: suHome, UID: 1000, Transcript: suTranscript,
		Deny: []string{"/home/u/.config/cirak", "/home/u/.local/share/opencode", "/data/ocdata"}}
}

// singleUser is the harness modification: the wrapper path is the claude binary, owned by root in the fake FS.
func singleUser(c *Config, sc *claudecode.StoreConfig) {
	s3(c, sc) // short interrupt waits, as the two-user init-violation tests
	c.SingleUser = suRuntime()
	c.Env = claudecode.EnvConfig{Home: suHome, Lang: "C.UTF-8"}
	c.Model = ""
}

func TestSingleUserSpawnIsDirectWithTheSingleUserShape(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-poison-0123456789")
	t.Setenv("CIRAK_TOKEN", "poison-token-value")
	t.Setenv("OPENCODE_SERVER_PASSWORD", "poison-password-value")
	h := newHarness(t, singleUser)
	x := h.mustSend(1, "do the thing", "key-su-0000001")
	c := h.next(1)
	c.emit(h.initLine(1))
	c.emit(h.assistantLine(1, "done"))
	c.emit(h.resultLine(1, nil))
	c.finish(Exit{Code: 0})
	if y := h.wait(x.ID); y.State != "completed" {
		t.Fatalf("final view = %+v", y)
	}
	if h.sp.count() != 1 {
		t.Fatalf("%d children", h.sp.count())
	}
	h.sp.mu.Lock()
	spec := h.sp.specs[0]
	h.sp.mu.Unlock()
	if spec.Path != wrapperPath || spec.Dir != h.root(1) {
		t.Fatalf("spec path/dir = %q %q", spec.Path, spec.Dir)
	}
	if err := claudecode.CheckArgvSingleUser(spec.Argv, suHome, suRuntime().Deny); err != nil {
		t.Fatalf("argv: %v\n%q", err, spec.Argv)
	}
	if err := claudecode.CheckArgv(spec.Argv); err == nil {
		t.Error("the two-user check accepted the single-user argv")
	}
	// R755 P2-1: the configured deny list reaches the spawned --settings: every entry (and the core set) and its subtree
	// twin, for the four path tools and the inert Bash belt.
	var settings string
	for i, a := range spec.Argv {
		if a == "--settings" {
			settings = spec.Argv[i+1]
		}
	}
	var doc struct {
		Permissions struct {
			Deny []string `json:"deny"`
		} `json:"permissions"`
	}
	if err := json.Unmarshal([]byte(settings), &doc); err != nil {
		t.Fatalf("settings: %v", err)
	}
	rules := map[string]bool{}
	for _, r := range doc.Permissions.Deny {
		rules[r] = true
	}
	for _, p := range append([]string{suHome + "/.claude", suHome + "/.config/anthropic", "/proc", "/sys"}, suRuntime().Deny...) {
		for _, tool := range []string{"Read", "Glob", "Grep", "Edit", "Bash"} {
			for _, suffix := range []string{"", "/**"} {
				if rule := tool + "(/" + p + suffix + ")"; !rules[rule] {
					t.Errorf("the spawned --settings lacks %s", rule)
				}
			}
		}
	}
	wantResume, _ := suTranscript(h.sessions[0])
	var resume string
	for i, a := range spec.Argv {
		if a == "--resume" {
			resume = spec.Argv[i+1]
		}
		if a == "--model" || a == "--safe-mode" || strings.Contains(a, "do the thing") {
			t.Errorf("unexpected argument %q", a)
		}
	}
	if resume != wantResume || resume == h.uuid(1) {
		t.Fatalf("--resume = %q, want the admitted transcript %q", resume, wantResume)
	}
	wantEnv := []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=" + suHome, "LANG=C.UTF-8", "TERM=dumb",
		"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_AUTOUPDATER=1", "DISABLE_UPDATES=1",
		"CLAUDE_CODE_DISABLE_AUTO_MEMORY=1", "CLAUDE_CODE_DISABLE_FILE_CHECKPOINTING=1"}
	got := append([]string(nil), spec.Env...)
	sort.Strings(got)
	sort.Strings(wantEnv)
	if !reflect.DeepEqual(got, wantEnv) {
		t.Fatalf("env = %q, want %q", got, wantEnv)
	}
	if !strings.Contains(c.stdinString(), "do the thing") {
		t.Errorf("the prompt must travel over stdin: %q", c.stdinString())
	}
}

func TestSingleUserKeepsTheTwoUserShapeAndRulesApart(t *testing.T) {
	h := newHarness(t, nil)
	h.mustSend(1, "p", "key-two-0000001")
	h.next(1)
	h.sp.mu.Lock()
	spec := h.sp.specs[0]
	h.sp.mu.Unlock()
	if err := claudecode.CheckArgv(spec.Argv); err != nil {
		t.Fatalf("two-user argv: %v", err)
	}
	for _, e := range spec.Env {
		if strings.HasPrefix(e, "CLAUDE_CODE_DISABLE_AUTO_MEMORY") || strings.HasPrefix(e, "CLAUDE_CODE_DISABLE_FILE_CHECKPOINTING") {
			t.Errorf("the two-user environment carries %s", e)
		}
	}
}

// the post-init check of ADR-021 A1 section 2.5 item 6 holds in the single-user mode: every deviation ends the run
// unknown / IDENTITY_MISMATCH and keeps the guard.
func TestSingleUserEachInitViolationEndsTheRunUnknown(t *testing.T) {
	for _, tc := range initViolations {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, singleUser)
			x := h.mustSend(1, "p", "key-su-init-00001")
			c := h.next(1)
			c.emit(h.initWith(1, tc.mods))
			x = h.wait(x.ID)
			v := h.verdict(x.ID)
			if x.State != "unknown" || v.Reason != "IDENTITY_MISMATCH" || v.GuardReleased || !h.guardHeld(1) {
				t.Fatalf("state %s verdict %+v", x.State, v)
			}
		})
	}
}

func TestSingleUserRefusesARootOverlappingTheDenyList(t *testing.T) {
	for name, deny := range map[string]func(root string) string{
		"a deny entry that contains the root": func(root string) string { return filepath.Dir(root) },
		"a deny entry inside the root":        func(root string) string { return filepath.Join(root, "secrets") },
		"a deny entry equal to the root":      func(root string) string { return root },
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, func(c *Config, sc *claudecode.StoreConfig) {
				singleUser(c, sc)
				c.SingleUser = &claudecode.SingleUserRuntime{Home: suHome, UID: 1000, Transcript: suTranscript, Deny: []string{deny(c.Sessions[0].Root)}}
			})
			_, _, err := h.send(1, "p", "key-su-overlap-001")
			if errCode(err) != "FORBIDDEN" || h.sp.count() != 0 {
				t.Fatalf("err %v, %d children", err, h.sp.count())
			}
		})
	}
	// a disjoint deny list is accepted
	h := newHarness(t, singleUser)
	if _, _, err := h.send(1, "p", "key-su-ok-0000001"); err != nil {
		t.Fatalf("a disjoint list must be accepted: %v", err)
	}
}

func TestSingleUserCommandAndConfigurationAreChecked(t *testing.T) {
	h := newHarness(t, singleUser)
	base := h.cfg
	base.History, base.Locks = h.hist, nil
	for name, mod := range map[string]func(*Config){
		"a group-writable command": func(c *Config) { c.FS = &modeFS{wrapper: wrapperPath, mode: 0o775, uid: 0} },
		"a foreign-owned command":  func(c *Config) { c.FS = &modeFS{wrapper: wrapperPath, mode: 0o755, uid: 4242} },
		"no transcript resolver": func(c *Config) {
			c.SingleUser = &claudecode.SingleUserRuntime{Home: suHome, UID: 1000, Deny: []string{"/x/y"}}
		},
		"a relative home": func(c *Config) {
			c.SingleUser = &claudecode.SingleUserRuntime{Home: "home/u", UID: 1000, Transcript: suTranscript}
		},
		"the child HOME differs": func(c *Config) { c.Env.Home = "/home/other" },
		"an invalid deny path": func(c *Config) {
			c.SingleUser = &claudecode.SingleUserRuntime{Home: suHome, UID: 1000, Transcript: suTranscript, Deny: []string{"/x/*"}}
		},
		"the filesystem root": func(c *Config) {
			c.SingleUser = &claudecode.SingleUserRuntime{Home: suHome, UID: 1000, Transcript: suTranscript, Deny: []string{"/"}}
		},
	} {
		c := base
		mod(&c)
		if _, err := New(c); err == nil {
			t.Errorf("%s accepted by New", name)
		}
	}
	// the caller's own file is fine in the single-user mode and wrong for a two-user wrapper
	own := base
	own.FS = &modeFS{wrapper: wrapperPath, mode: 0o755, uid: 1000}
	own.Locks = h.locks
	if e, err := New(own); err != nil {
		t.Fatalf("a caller-owned command must be accepted: %v", err)
	} else {
		e.Close()
	}
	two := h.cfg
	two.SingleUser = nil
	two.Env = claudecode.EnvConfig{Home: "/home/claude", Lang: "C.UTF-8"}
	two.Model = "claude-sonnet-5-5"
	two.FS = &modeFS{wrapper: wrapperPath, mode: 0o755, uid: 1000}
	if _, err := New(two); err == nil {
		t.Error("a caller-owned wrapper must still be refused in the two-user mode")
	}
}

func TestSingleUserTranscriptResolverFailureRefusesTheAdmission(t *testing.T) {
	for name, tr := range map[string]func(claudecode.Session) (string, error){
		"an error": func(claudecode.Session) (string, error) { return "", fs.ErrNotExist },
		"a path of another home": func(s claudecode.Session) (string, error) {
			return "/other/.claude/projects/n/" + s.UUID() + ".jsonl", nil
		},
		"the uuid instead of a path": func(s claudecode.Session) (string, error) { return s.UUID(), nil },
		"another session's file": func(claudecode.Session) (string, error) {
			return suHome + "/.claude/projects/n/" + uuidN(9) + ".jsonl", nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, func(c *Config, sc *claudecode.StoreConfig) {
				singleUser(c, sc)
				c.SingleUser = &claudecode.SingleUserRuntime{Home: suHome, UID: 1000, Transcript: tr}
			})
			_, _, err := h.send(1, "p", "key-su-tr-0000001")
			if errCode(err) != "FORBIDDEN" || h.sp.count() != 0 {
				t.Fatalf("err %v, %d children", err, h.sp.count())
			}
		})
	}
}

// modeFS answers lstat for the command with a chosen owner and mode, and root-owned 0755 directories above it.
type modeFS struct {
	wrapper string
	mode    fs.FileMode
	uid     uint32
}

func (f *modeFS) Lstat(p string) (claudecode.FileInfo, error) {
	if p == f.wrapper {
		return claudecode.FileInfo{Mode: f.mode, UID: f.uid, Nlink: 1}, nil
	}
	if strings.HasPrefix(f.wrapper, strings.TrimSuffix(p, "/")+"/") || p == "/" {
		return claudecode.FileInfo{Mode: fs.ModeDir | 0o755, UID: 0, Nlink: 2}, nil
	}
	return claudecode.FileInfo{}, &fs.PathError{Op: "lstat", Path: p, Err: fs.ErrNotExist}
}
