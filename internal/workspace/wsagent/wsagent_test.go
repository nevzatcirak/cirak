package wsagent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// proc is one fake process of the workspace's /proc. An empty field reads as fs.ErrPermission (unreadable), "-" as fs.ErrNotExist (vanished).
type proc struct {
	uid            uint32
	exe, cwd, comm string
	cmdline        []string
}

type fakeFS struct {
	pids    []int
	p       map[int]proc
	environ int // environ is never read: ProcFS has no method for it; this counts nothing and stays 0
}

func read(v string) (string, error) {
	switch v {
	case "":
		return "", fs.ErrPermission
	case "-":
		return "", fs.ErrNotExist
	}
	return v, nil
}

func (f *fakeFS) PIDs() ([]int, error)              { return f.pids, nil }
func (f *fakeFS) Owner(pid int) (uint32, error)     { return f.p[pid].uid, nil }
func (f *fakeFS) Exe(pid int) (string, error)       { return read(f.p[pid].exe) }
func (f *fakeFS) Cwd(pid int) (string, error)       { return read(f.p[pid].cwd) }
func (f *fakeFS) Comm(pid int) (string, error)      { return read(f.p[pid].comm) }
func (f *fakeFS) Cmdline(pid int) ([]string, error) { return f.p[pid].cmdline, nil }
func (f *fakeFS) PPid(int) (int, error)             { return 1, nil }

const (
	uid    = 1000
	family = "/opt/cirak/bin"
	nonce  = "0123456789abcdef0123456789abcdef"
)

var t0 = time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)

func newFS(ps map[int]proc) *fakeFS {
	f := &fakeFS{p: ps}
	for pid := range ps {
		f.pids = append(f.pids, pid)
	}
	return f
}

func agent(f *fakeFS) Agent {
	return Agent{Scan: claudecode.HolderScan{FS: f, UID: uid, Families: []string{family}}, Self: 1, Now: func() time.Time { return t0 }}
}

func TestTheAgentAnswersNoneFoundOrUnknown(t *testing.T) {
	ctx := context.Background()
	quiet := newFS(map[int]proc{7: {uid: uid, exe: "/usr/bin/bash", cwd: "/work", comm: "bash"}})
	if a := agent(quiet).Answer(ctx, "/work", nonce); a.Verdict != VerdictNone || a.Holders != 0 || a.V != Version || a.Dir != "/work" || a.Nonce != nonce || a.At != t0.Format(time.RFC3339Nano) {
		t.Fatalf("quiet workspace: %+v", a)
	}
	held := newFS(map[int]proc{7: {uid: uid, exe: family + "/claude", cwd: "/work/sub", comm: "claude"}, 8: {uid: uid, exe: family + "/claude", cwd: "/", comm: "claude"}})
	if a := agent(held).Answer(ctx, "/work", nonce); a.Verdict != VerdictFound || a.Holders != 2 {
		t.Fatalf("a claude below and one at an ancestor of the session's directory: %+v", a)
	}
	// Another uid (a root process of the image) is not a candidate: the same-uid rule is kept.
	other := newFS(map[int]proc{7: {uid: 0, exe: family + "/claude", cwd: "/work", comm: "claude"}})
	if a := agent(other).Answer(ctx, "/work", nonce); a.Verdict != VerdictNone {
		t.Fatalf("another uid: %+v", a)
	}
	// A scan over its pid bound cannot say none: unknown.
	big := agent(newFS(map[int]proc{7: {uid: uid, exe: "/usr/bin/bash", cwd: "/", comm: "bash"}, 9: {uid: uid, exe: "/usr/bin/bash", cwd: "/", comm: "bash"}}))
	big.Scan.MaxPIDs = 1
	if a := big.Answer(ctx, "/work", nonce); a.Verdict != VerdictUnknown || a.Holders != 0 {
		t.Fatalf("an incomplete scan: %+v", a)
	}
	// No process list at all: unknown.
	if a := (Agent{Now: func() time.Time { return t0 }}).Answer(ctx, "/work", nonce); a.Verdict != VerdictUnknown {
		t.Fatalf("no /proc: %+v", a)
	}
}

// D82 in the agent: a same-uid process whose exe cannot be read counts by its comm. (sd-pam), bash or systemd are not candidates; claude, node, a
// version-shaped name or an unreadable comm are.
func TestTheAgentKeepsTheD82CommRule(t *testing.T) {
	for _, c := range []struct {
		comm string
		want string
	}{{"(sd-pam)", VerdictNone}, {"bash", VerdictNone}, {"systemd", VerdictNone}, {"claude", VerdictFound}, {"node", VerdictFound}, {"2.1.3", VerdictFound}, {"", VerdictFound}} {
		f := newFS(map[int]proc{7: {uid: uid, exe: "", cwd: "/work", comm: c.comm}})
		if a := agent(f).Answer(context.Background(), "/work", nonce); a.Verdict != c.want {
			t.Errorf("unreadable exe, comm %q: %+v, want %s", c.comm, a, c.want)
		}
	}
	// node running a family entry point is a claude; node running something else is not.
	f := newFS(map[int]proc{7: {uid: uid, exe: "/usr/bin/node", cwd: "/work", comm: "node", cmdline: []string{"node", family + "/cli.js"}}, 8: {uid: uid, exe: "/usr/bin/node", cwd: "/work", comm: "node", cmdline: []string{"node", "/srv/app.js"}}})
	if a := agent(f).Answer(context.Background(), "/work", nonce); a.Verdict != VerdictFound || a.Holders != 1 {
		t.Fatalf("node: %+v", a)
	}
}

// The agent's own process (the wrapper binary lies in the family directory) never counts.
func TestTheAgentNeverCountsItself(t *testing.T) {
	f := newFS(map[int]proc{1: {uid: uid, exe: family + "/cirak-ws-run", cwd: "/work", comm: "cirak-ws-run"}})
	if a := agent(f).Answer(context.Background(), "/work", nonce); a.Verdict != VerdictNone {
		t.Fatalf("the agent counted itself: %+v", a)
	}
}

func TestServeWritesOneStrictLineAndRefusesABadQuestion(t *testing.T) {
	f := newFS(map[int]proc{7: {uid: uid, exe: family + "/claude", cwd: "/work", comm: "claude"}})
	var out bytes.Buffer
	if code := Serve(context.Background(), agent(f), []string{"/work", nonce}, &out); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if !strings.HasSuffix(out.String(), "\n") || strings.Count(out.String(), "\n") != 1 {
		t.Fatalf("not one line: %q", out.String())
	}
	var a Answer
	if err := json.Unmarshal(out.Bytes(), &a); err != nil || a.Verdict != VerdictFound || a.Holders != 1 || a.Nonce != nonce {
		t.Fatalf("answer %q: %v", out.String(), err)
	}
	for _, argv := range [][]string{nil, {"/work"}, {"work", nonce}, {"/work/../etc", nonce}, {"/work/", nonce}, {"/work", "short"}, {"/work", strings.ToUpper(nonce)}, {"/work", nonce, "x"}, {"/wo\nrk", nonce}} {
		out.Reset()
		if code := Serve(context.Background(), agent(f), argv, &out); code != 125 || out.Len() != 0 {
			t.Errorf("argv %q: exit %d, out %q", argv, code, out.String())
		}
	}
}

// chanFunc is a Channel.
type chanFunc func(ctx context.Context, dir, nonce string) ([]byte, error)

func (f chanFunc) Ask(ctx context.Context, dir, nonce string) ([]byte, error) {
	return f(ctx, dir, nonce)
}

func answer(dir, n, verdict string, holders int, at time.Time) []byte {
	b, _ := json.Marshal(Answer{V: Version, Dir: dir, Nonce: n, Verdict: verdict, Holders: holders, At: at.Format(time.RFC3339Nano)})
	return append(b, '\n')
}

func check(ch Channel) Check {
	return Check{Channel: ch, Now: func() time.Time { return t0 }}
}

// echo answers the question it was asked, as a live agent would.
func echo(verdict string, holders int, at time.Time) chanFunc {
	return func(_ context.Context, dir, n string) ([]byte, error) {
		return answer(dir, n, verdict, holders, at), nil
	}
}

func TestTheBridgeStartsOnlyOnAFreshNone(t *testing.T) {
	ctx := context.Background()
	if n, err := check(echo(VerdictNone, 0, t0.Add(-time.Second))).Holders(ctx, "/work"); err != nil || n != 0 {
		t.Fatalf("fresh none: %d %v", n, err)
	}
	if n, err := check(echo(VerdictFound, 3, t0)).Holders(ctx, "/work"); !errors.Is(err, ErrHeld) || n != 3 {
		t.Fatalf("found: %d %v", n, err)
	}
	if _, err := check(echo(VerdictUnknown, 0, t0)).Holders(ctx, "/work"); !errors.Is(err, ErrUnknown) {
		t.Fatalf("unknown: %v", err)
	}
}

func TestASilentAgentRefuses(t *testing.T) {
	ctx := context.Background()
	for name, ch := range map[string]Channel{
		"no channel":    nil,
		"empty":         chanFunc(func(context.Context, string, string) ([]byte, error) { return nil, nil }),
		"channel error": chanFunc(func(context.Context, string, string) ([]byte, error) { return nil, errors.New("exec failed") }),
		"answer with an error": chanFunc(func(_ context.Context, d, n string) ([]byte, error) {
			return answer(d, n, VerdictNone, 0, t0), errors.New("exit 1")
		}),
	} {
		if _, err := check(ch).Holders(ctx, "/work"); !errors.Is(err, ErrNoAnswer) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// An agent that never answers is cut at the question's bound, and refuses.
	c := check(chanFunc(func(ctx context.Context, _, _ string) ([]byte, error) { <-ctx.Done(); return nil, ctx.Err() }))
	c.Timeout = 50 * time.Millisecond
	start := time.Now()
	if _, err := c.Holders(ctx, "/work"); !errors.Is(err, ErrNoAnswer) || time.Since(start) > 2*time.Second {
		t.Fatalf("hung agent: %v after %v", err, time.Since(start))
	}
}

func TestAMalformedAnswerRefuses(t *testing.T) {
	at := t0.Format(time.RFC3339Nano)
	for name, raw := range map[string]string{
		"not json":                "none\n",
		"unknown field":           `{"v":1,"dir":"/work","nonce":"N","verdict":"none","holders":0,"at":"` + at + `","extra":1}`,
		"other field for holders": `{"v":1,"dir":"/work","nonce":"N","verdict":"none","count":0,"at":"` + at + `"}`,
		"missing at":              `{"v":1,"dir":"/work","nonce":"N","verdict":"none","holders":0}`,
		"missing verdict":         `{"v":1,"dir":"/work","nonce":"N","holders":0,"at":"` + at + `"}`,
		"two answers":             `{"v":1,"dir":"/work","nonce":"N","verdict":"none","holders":0,"at":"` + at + `"}` + "\n" + `{"v":1,"dir":"/work","nonce":"N","verdict":"none","holders":0,"at":"` + at + `"}`,
		"trailing text":           `{"v":1,"dir":"/work","nonce":"N","verdict":"none","holders":0,"at":"` + at + `"} ok`,
		"version 2":               `{"v":2,"dir":"/work","nonce":"N","verdict":"none","holders":0,"at":"` + at + `"}`,
		"other verdict":           `{"v":1,"dir":"/work","nonce":"N","verdict":"NONE","holders":0,"at":"` + at + `"}`,
		"none with count":         `{"v":1,"dir":"/work","nonce":"N","verdict":"none","holders":1,"at":"` + at + `"}`,
		"found without":           `{"v":1,"dir":"/work","nonce":"N","verdict":"found","holders":0,"at":"` + at + `"}`,
		"unknown w/ count":        `{"v":1,"dir":"/work","nonce":"N","verdict":"unknown","holders":2,"at":"` + at + `"}`,
		"negative count":          `{"v":1,"dir":"/work","nonce":"N","verdict":"found","holders":-1,"at":"` + at + `"}`,
		"huge count":              `{"v":1,"dir":"/work","nonce":"N","verdict":"found","holders":99999999,"at":"` + at + `"}`,
		"other dir":               `{"v":1,"dir":"/","nonce":"N","verdict":"none","holders":0,"at":"` + at + `"}`,
		"bad time":                `{"v":1,"dir":"/work","nonce":"N","verdict":"none","holders":0,"at":"yesterday"}`,
		"duplicate key":           `{"v":1,"dir":"/work","nonce":"N","verdict":"found","verdict":"none","holders":0,"at":"` + at + `"}`,
		"null":                    "null",
		// review #1408 P2-1: encoding/json matches keys case-insensitively; the key set must be exact
		"case twin for holders":   `{"v":1,"dir":"/work","nonce":"N","verdict":"found","Verdict":"none","at":"` + at + `"}`,
		"upper-case verdict key":  `{"v":1,"dir":"/work","nonce":"N","VERDICT":"none","holders":0,"at":"` + at + `"}`,
		"capitalised holders key": `{"v":1,"dir":"/work","nonce":"N","verdict":"none","Holders":0,"at":"` + at + `"}`,
		// review #1408 P3-3: nothing outside the compact object but one final newline
		"leading space":    ` {"v":1,"dir":"/work","nonce":"N","verdict":"none","holders":0,"at":"` + at + `"}` + "\n",
		"trailing space":   `{"v":1,"dir":"/work","nonce":"N","verdict":"none","holders":0,"at":"` + at + `"} ` + "\n",
		"crlf":             `{"v":1,"dir":"/work","nonce":"N","verdict":"none","holders":0,"at":"` + at + `"}` + "\r\n",
		"inner whitespace": `{"v": 1,"dir":"/work","nonce":"N","verdict":"none","holders":0,"at":"` + at + `"}` + "\n",
		"oversized":        `{"v":1,"dir":"/work","nonce":"N","verdict":"none","holders":0,"at":"` + at + `"}` + strings.Repeat(" ", MaxAnswer),
	} {
		raw := raw
		ch := chanFunc(func(_ context.Context, _, n string) ([]byte, error) {
			return []byte(strings.ReplaceAll(raw, `"N"`, `"`+n+`"`)), nil
		})
		if _, err := check(ch).Holders(context.Background(), "/work"); !errors.Is(err, ErrMalformed) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAStaleOrReplayedAnswerRefuses(t *testing.T) {
	ctx := context.Background()
	for name, at := range map[string]time.Time{"old": t0.Add(-DefaultMaxAge - time.Second), "future": t0.Add(DefaultMaxAge + time.Second)} {
		if _, err := check(echo(VerdictNone, 0, at)).Holders(ctx, "/work"); !errors.Is(err, ErrStale) {
			t.Errorf("%s answer: %v", name, err)
		}
	}
	// A recorded "none" replayed to a later question carries the old nonce.
	var recorded []byte
	_, _ = check(chanFunc(func(_ context.Context, d, n string) ([]byte, error) {
		recorded = answer(d, n, VerdictNone, 0, t0)
		return recorded, nil
	})).Holders(ctx, "/work")
	replay := chanFunc(func(context.Context, string, string) ([]byte, error) { return recorded, nil })
	if _, err := check(replay).Holders(ctx, "/work"); !errors.Is(err, ErrStale) {
		t.Fatalf("replayed answer: %v", err)
	}
	// MaxAge is the configured one.
	c := check(echo(VerdictNone, 0, t0.Add(-2*time.Second)))
	c.MaxAge = time.Second
	if _, err := c.Holders(ctx, "/work"); !errors.Is(err, ErrStale) {
		t.Fatalf("over a configured max age: %v", err)
	}
}

func TestEveryQuestionHasAFreshNonceAndACleanDirectory(t *testing.T) {
	seen := map[string]bool{}
	ch := chanFunc(func(_ context.Context, d, n string) ([]byte, error) {
		if !validNonce(n) || seen[n] {
			t.Errorf("nonce %q reused or malformed", n)
		}
		seen[n] = true
		return answer(d, n, VerdictNone, 0, t0), nil
	})
	for i := 0; i < 5; i++ {
		if _, err := check(ch).Holders(context.Background(), "/work"); err != nil {
			t.Fatal(err)
		}
	}
	asked := false
	never := chanFunc(func(context.Context, string, string) ([]byte, error) { asked = true; return nil, nil })
	for _, d := range []string{"", "work", "/work/", "/work/../x", "/wo\x00rk"} {
		if _, err := check(never).Holders(context.Background(), d); err == nil {
			t.Errorf("dir %q accepted", d)
		}
	}
	if asked {
		t.Fatal("a bad directory was sent to the agent")
	}
	// A broken random source refuses rather than sending a predictable nonce.
	c := check(ch)
	c.Rand = bytes.NewReader(nil)
	if _, err := c.Holders(context.Background(), "/work"); err == nil {
		t.Fatal("no randomness: accepted")
	}
}

// The package reads no environment and opens no file: the agent sees processes only through claudecode.ProcFS.
func TestThePackageMakesNoOSCallOfItsOwn(t *testing.T) {
	b, err := os.ReadFile("wsagent.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, banned := range []string{"\t\"os\"\n", `"os/exec"`, `"net"`, `"syscall"`, `"io/ioutil"`} {
		if bytes.Contains(b, []byte(banned)) {
			t.Errorf("wsagent.go mentions %s", banned)
		}
	}
}

// The binary's command line: --version for the start-time probe, holders for the question, nothing else.
func TestMainAnswersVersionAndHoldersOnly(t *testing.T) {
	var out bytes.Buffer
	if code := Main([]string{"--version"}, &out, agent(newFS(nil))); code != 0 || out.String() != VersionLine+"\n" {
		t.Fatalf("--version: %d %q", code, out.String())
	}
	out.Reset()
	if code := Main([]string{"holders", "/work", nonce}, &out, agent(newFS(nil))); code != 0 || !strings.Contains(out.String(), `"verdict":"none"`) {
		t.Fatalf("holders: %d %q", code, out.String())
	}
	for _, argv := range [][]string{nil, {"run"}, {"--version", "x"}, {"holders"}, {"HOLDERS", "/work", nonce}} {
		out.Reset()
		if code := Main(argv, &out, agent(newFS(nil))); code != 125 || out.Len() != 0 {
			t.Errorf("%q: %d %q", argv, code, out.String())
		}
	}
}
