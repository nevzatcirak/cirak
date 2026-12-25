package ports

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	wsA = "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"
	wsB = "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb"
	tok = "cccccccccccccccccccccccccc"
	tk2 = "dddddddddddddddddddddddddd"
)

var t0 = time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)

func newStore(t *testing.T, ids ...string) Store {
	t.Helper()
	d := t.TempDir()
	for _, id := range ids {
		if err := os.Mkdir(filepath.Join(d, id), 0o710); err != nil {
			t.Fatal(err)
		}
	}
	return Store{StateDir: d}
}

func recPath(s Store, id string) string { return filepath.Join(s.StateDir, id, FileName) }

func noTemp(t *testing.T, dir string) {
	t.Helper()
	es, _ := os.ReadDir(dir)
	for _, e := range es {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("a temporary file stayed: %s", e.Name())
		}
	}
}

func TestAWorkspaceWithNoRecordHasNoPortAndAnIDOutsideItsShapeIsRefused(t *testing.T) {
	s := newStore(t, wsA)
	if r, err := s.Read(wsA); err != nil || len(r.Ports) != 0 {
		t.Errorf("%v %v", r, err)
	}
	if r, err := s.Read(wsB); err != nil || len(r.Ports) != 0 {
		t.Errorf("no directory: %v %v", r, err)
	}
	for _, id := range []string{"", "ws_", "ws_AAAAAAAAAAAAAAAAAAAAAAAAAA", "../" + wsA, wsA + "/..", "public", "ws_aaaaaaaaaaaaaaaaaaaaaaaaa1"} {
		if _, err := s.Read(id); err != ErrWorkspace {
			t.Errorf("Read(%q): %v", id, err)
		}
		if _, err := s.Open(id, 3000, "x", t0); err != ErrWorkspace {
			t.Errorf("Open(%q): %v", id, err)
		}
	}
	if _, err := s.Open(wsB, 3000, "x", t0); err != ErrWorkspace {
		t.Errorf("Open without a directory: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.StateDir, wsB)); !os.IsNotExist(err) {
		t.Error("a write made a workspace directory")
	}
}

func TestOpenWritesAPrivateRecordAtomicallyAndASecondOpenIsANoOp(t *testing.T) {
	s := newStore(t, wsA)
	already, err := s.Open(wsA, 3000, "mcp:claude.ai", t0.Add(500*time.Millisecond))
	if err != nil || already {
		t.Fatalf("%v %v", already, err)
	}
	fi, err := os.Lstat(recPath(s, wsA))
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", fi, err)
	}
	r, err := s.Read(wsA)
	if err != nil || len(r.Ports) != 1 || r.Ports[0].By != "mcp:claude.ai" || !r.Ports[0].Opened.Equal(t0) || r.Ports[0].HostHeader != HostOriginal || r.Ports[0].Siblings {
		t.Fatalf("%+v %v", r, err)
	}
	if err := s.Confirm(wsA, 3000, t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(recPath(s, wsA))
	// the console opens the port Chat opened: nothing changes, the interstitial's confirmation and the author stay
	already, err = s.Open(wsA, 3000, "nevzat", t0.Add(time.Hour))
	after, _ := os.ReadFile(recPath(s, wsA))
	if err != nil || !already || !bytes.Equal(before, after) {
		t.Errorf("second open: %v %v\n%s\n%s", already, err, before, after)
	}
	noTemp(t, filepath.Join(s.StateDir, wsA))
}

func TestOpenRefusesARuledOutPortABadAuthorAndANinthPort(t *testing.T) {
	s := newStore(t, wsA)
	for _, p := range []int{4096, 8080, 1023, 0, 65536, -1} {
		if _, err := s.Open(wsA, p, "x", t0); err != ErrPort {
			t.Errorf("Open(%d): %v", p, err)
		}
	}
	for _, by := range []string{"", "a b", strings.Repeat("a", 65), "a/b"} {
		if _, err := s.Open(wsA, 3000, by, t0); err != ErrBy {
			t.Errorf("by %q: %v", by, err)
		}
	}
	for i := 0; i < MaxPorts; i++ {
		if _, err := s.Open(wsA, 3000+i, "x", t0); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Open(wsA, 4000, "x", t0); err != ErrFull {
		t.Errorf("ninth: %v", err)
	}
	if already, err := s.Open(wsA, 3000, "x", t0); err != nil || !already {
		t.Errorf("an open port at the cap is still a no-op: %v %v", already, err)
	}
	if r, _ := s.Read(wsA); len(r.Ports) != MaxPorts {
		t.Errorf("%d ports", len(r.Ports))
	}
}

func TestCloseRemovesTheEntrySoChatIsAskedAgainAndClosingAClosedPortChangesNothing(t *testing.T) {
	s := newStore(t, wsA)
	_, _ = s.Open(wsA, 3000, "mcp:x", t0)
	_ = s.Confirm(wsA, 3000, t0)
	if was, err := s.Close(wsA, 3000); err != nil || !was {
		t.Fatalf("%v %v", was, err)
	}
	if was, err := s.Close(wsA, 3000); err != nil || was {
		t.Errorf("again: %v %v", was, err)
	}
	_, _ = s.Open(wsA, 3000, "mcp:x", t0)
	if r, _ := s.Read(wsA); !r.Ports[0].Confirmed.IsZero() {
		t.Error("a reopened port kept its old confirmation")
	}
	if _, err := s.Close(wsA, 4096); err != ErrPort {
		t.Errorf("close 4096: %v", err)
	}
}

func TestConfirmAndSettingsChangeOnlyAnOpenPort(t *testing.T) {
	s := newStore(t, wsA)
	if err := s.Confirm(wsA, 3000, t0); err != ErrNotOpen {
		t.Errorf("confirm: %v", err)
	}
	on := true
	if err := s.Settings(wsA, 3000, HostLocalhost, &on); err != ErrNotOpen {
		t.Errorf("settings: %v", err)
	}
	_, _ = s.Open(wsA, 3000, "mcp:x", t0)
	_ = s.Confirm(wsA, 3000, t0.Add(time.Minute))
	_ = s.Confirm(wsA, 3000, t0.Add(time.Hour))
	if err := s.Settings(wsA, 3000, HostLocalhost, &on); err != nil {
		t.Fatal(err)
	}
	r, _ := s.Read(wsA)
	if p := r.Ports[0]; !p.Confirmed.Equal(t0.Add(time.Minute)) || p.HostHeader != HostLocalhost || !p.Siblings {
		t.Errorf("%+v", p)
	}
	if err := s.Settings(wsA, 3000, "", nil); err != nil {
		t.Error(err)
	}
	for _, h := range []string{"evil", "Localhost", "localhost:3000"} {
		if err := s.Settings(wsA, 3000, h, nil); err != ErrSetting {
			t.Errorf("%q: %v", h, err)
		}
	}
	off := false
	_ = s.Settings(wsA, 3000, HostOriginal, &off)
	if r, _ := s.Read(wsA); r.Ports[0].HostHeader != HostOriginal || r.Ports[0].Siblings {
		t.Errorf("%+v", r.Ports[0])
	}
}

// Fail closed: a record that is not exactly the Bridge's private regular file is unreadable (every port closed), and a write never replaces it.
func TestARecordThatIsNotThePrivateFileOfTheBridgeIsUnreadableAndNeverOverwritten(t *testing.T) {
	good := []byte(rec(goodEntry))
	for name, setup := range map[string]func(t *testing.T, s Store){
		"a link": func(t *testing.T, s Store) {
			other := filepath.Join(s.StateDir, "other.json")
			_ = os.WriteFile(other, good, 0o600)
			if err := os.Symlink(other, recPath(s, wsA)); err != nil {
				t.Fatal(err)
			}
		},
		"mode 0644": func(t *testing.T, s Store) {
			_ = os.WriteFile(recPath(s, wsA), good, 0o600)
			_ = os.Chmod(recPath(s, wsA), 0o644)
		},
		"mode 0400": func(t *testing.T, s Store) {
			_ = os.WriteFile(recPath(s, wsA), good, 0o600)
			_ = os.Chmod(recPath(s, wsA), 0o400)
		},
		"mode 0660": func(t *testing.T, s Store) {
			_ = os.WriteFile(recPath(s, wsA), good, 0o600)
			_ = os.Chmod(recPath(s, wsA), 0o660)
		},
		"a directory": func(t *testing.T, s Store) { _ = os.Mkdir(recPath(s, wsA), 0o700) },
		"two names": func(t *testing.T, s Store) {
			_ = os.WriteFile(recPath(s, wsA), good, 0o600)
			if err := os.Link(recPath(s, wsA), filepath.Join(s.StateDir, "second")); err != nil {
				t.Fatal(err)
			}
		},
		"a foreign owner": func(t *testing.T, s Store) {
			_ = os.WriteFile(recPath(s, wsA), good, 0o600)
			old := euid
			euid = func() int { return old() + 1 }
			t.Cleanup(func() { euid = old })
		},
		"over 4 KiB": func(t *testing.T, s Store) {
			_ = os.WriteFile(recPath(s, wsA), append(good, bytes.Repeat([]byte(" "), MaxBytes)...), 0o600)
		},
		"a bad shape": func(t *testing.T, s Store) { _ = os.WriteFile(recPath(s, wsA), []byte(rec(entry("8080"))), 0o600) },
	} {
		t.Run(name, func(t *testing.T) {
			s := newStore(t, wsA)
			setup(t, s)
			if _, err := s.Read(wsA); err != ErrUnreadable {
				t.Errorf("read: %v", err)
			}
			before, _ := os.Lstat(recPath(s, wsA))
			if _, err := s.Open(wsA, 5000, "x", t0); err != ErrUnreadable {
				t.Errorf("open: %v", err)
			}
			if _, err := s.Close(wsA, 3000); err != ErrUnreadable {
				t.Errorf("close: %v", err)
			}
			after, _ := os.Lstat(recPath(s, wsA))
			if !os.SameFile(before, after) || before.Mode() != after.Mode() || before.Size() != after.Size() {
				t.Error("the unreadable record was replaced")
			}
		})
	}
}

func TestAWorkspaceDirectoryThatIsALinkIsNeitherReadNorWritten(t *testing.T) {
	s := newStore(t)
	real := filepath.Join(s.StateDir, "elsewhere")
	_ = os.Mkdir(real, 0o700)
	_ = os.WriteFile(filepath.Join(real, FileName), []byte(rec(goodEntry)), 0o600)
	if err := os.Symlink(real, filepath.Join(s.StateDir, wsA)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Read(wsA); err != ErrUnreadable {
		t.Errorf("read: %v", err)
	}
	if _, err := s.Open(wsA, 5000, "x", t0); err != ErrWorkspace {
		t.Errorf("open: %v", err)
	}
	if r, _ := Decode(mustRead(t, filepath.Join(real, FileName))); len(r.Ports) != 1 {
		t.Error("the file behind the link was written")
	}
}

func mustRead(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestAFailedWriteLeavesTheRecordAndNoTemporaryFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into a read-only directory")
	}
	s := newStore(t, wsA)
	_, _ = s.Open(wsA, 3000, "x", t0)
	before := mustRead(t, recPath(s, wsA))
	dir := filepath.Join(s.StateDir, wsA)
	_ = os.Chmod(dir, 0o500)
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if _, err := s.Open(wsA, 3001, "x", t0); err != ErrStore {
		t.Errorf("open in a read-only directory: %v", err)
	}
	_ = os.Chmod(dir, 0o700)
	if !bytes.Equal(before, mustRead(t, recPath(s, wsA))) {
		t.Error("the record changed")
	}
	noTemp(t, dir)
}

func TestConcurrentOpensAllLandThroughTheOneWriter(t *testing.T) {
	s := newStore(t, wsA, wsB)
	var wg sync.WaitGroup
	for i := 0; i < MaxPorts; i++ {
		for _, id := range []string{wsA, wsB} {
			wg.Add(1)
			go func(id string, p int) {
				defer wg.Done()
				if _, err := s.Open(id, p, "x", t0); err != nil {
					t.Error(err)
				}
			}(id, 3000+i)
		}
	}
	wg.Wait()
	for _, id := range []string{wsA, wsB} {
		if r, err := s.Read(id); err != nil || len(r.Ports) != MaxPorts {
			t.Errorf("%s: %d %v", id, len(r.Ports), err)
		}
		noTemp(t, filepath.Join(s.StateDir, id))
	}
}

func TestPublishWritesTheRecordThenAPrivateTokenFileAndOnlyOnePortOfTheBridgeIsPublic(t *testing.T) {
	s := newStore(t, wsA, wsB)
	until := t0.Add(30 * time.Minute)
	if err := s.Publish(wsA, 3000, tok, until, t0); err != ErrNotOpen {
		t.Errorf("publish a closed port: %v", err)
	}
	_, _ = s.Open(wsA, 3000, "nevzat", t0)
	_, _ = s.Open(wsB, 5173, "nevzat", t0)
	for name, err := range map[string]error{
		"bad token":      s.Publish(wsA, 3000, "CCCCCCCCCCCCCCCCCCCCCCCCCC", until, t0),
		"short":          s.Publish(wsA, 3000, "ccc", until, t0),
		"path":           s.Publish(wsA, 3000, "../"+tok[3:], until, t0),
		"past":           s.Publish(wsA, 3000, tok, t0.Add(-time.Second), t0),
		"now":            s.Publish(wsA, 3000, tok, t0, t0),
		"under a second": s.Publish(wsA, 3000, tok, t0.Add(500*time.Millisecond), t0),
	} {
		if err != ErrToken {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := s.Publish(wsA, 4096, tok, until, t0); err != ErrPort {
		t.Errorf("4096: %v", err)
	}
	if err := s.Publish(wsA, 3000, tok, until, t0); err != nil {
		t.Fatal(err)
	}
	pd := filepath.Join(s.StateDir, PublicDir)
	if fi, err := os.Lstat(pd); err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
		t.Fatalf("%v %v", fi, err)
	}
	if fi, err := os.Lstat(filepath.Join(pd, tok)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", fi, err)
	}
	p, err := s.ReadPublic(tok)
	if err != nil || p.ID != wsA || p.Port != 3000 || !p.Until.Equal(until) || !p.Active(t0) {
		t.Fatalf("%+v %v", p, err)
	}
	if r, _ := s.Read(wsA); !r.Ports[0].PublicUntil.Equal(until) {
		t.Errorf("%+v", r.Ports[0])
	}
	// D112: a publication of another workspace's port ends the first: its token file is gone and its record says private
	if err := s.Publish(wsB, 5173, tk2, until, t0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReadPublic(tok); err != ErrNotOpen {
		t.Errorf("the first token still answers: %v", err)
	}
	if r, _ := s.Read(wsA); !r.Ports[0].PublicUntil.IsZero() {
		t.Errorf("the first record still says public: %+v", r.Ports[0])
	}
	if p, err := s.ReadPublic(tk2); err != nil || p.ID != wsB {
		t.Errorf("%+v %v", p, err)
	}
	// publishing again rotates the link
	if err := s.Publish(wsB, 5173, tok, until.Add(time.Minute), t0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReadPublic(tk2); err != ErrNotOpen {
		t.Errorf("the rotated token still answers: %v", err)
	}
	es, _ := os.ReadDir(pd)
	if len(es) != 1 {
		t.Errorf("%d files in public/", len(es))
	}
	for _, bad := range []string{"", "x", "../" + wsA, strings.ToUpper(tok)} {
		if _, err := s.ReadPublic(bad); err != ErrToken {
			t.Errorf("ReadPublic(%q): %v", bad, err)
		}
	}
}

func TestUnpublishCloseAndStopEachEndAPublication(t *testing.T) {
	until := t0.Add(time.Hour)
	for name, end := range map[string]func(s Store) error{
		"unpublish": func(s Store) error { return s.Unpublish(wsA, 3000) },
		"close":     func(s Store) error { _, err := s.Close(wsA, 3000); return err },
		"stop":      func(s Store) error { return s.Stopped(wsA) },
	} {
		t.Run(name, func(t *testing.T) {
			s := newStore(t, wsA)
			_, _ = s.Open(wsA, 3000, "x", t0)
			_, _ = s.Open(wsA, 3001, "x", t0)
			if err := s.Publish(wsA, 3000, tok, until, t0); err != nil {
				t.Fatal(err)
			}
			if err := end(s); err != nil {
				t.Fatal(err)
			}
			if _, err := s.ReadPublic(tok); err != ErrNotOpen {
				t.Errorf("token: %v", err)
			}
			r, err := s.Read(wsA)
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range r.Ports {
				if !p.PublicUntil.IsZero() {
					t.Errorf("%+v", p)
				}
			}
			if name == "stop" && len(r.Ports) != 2 {
				t.Errorf("stop removed opened ports: %+v", r)
			}
		})
	}
	s := newStore(t, wsA)
	if err := s.Unpublish(wsA, 3000); err != ErrNotOpen {
		t.Errorf("unpublish a closed port: %v", err)
	}
	_, _ = s.Open(wsA, 3000, "x", t0)
	if err := s.Unpublish(wsA, 3000); err != nil {
		t.Errorf("unpublish a private port: %v", err)
	}
	if err := s.Stopped(wsA); err != nil {
		t.Error(err)
	}
}

func TestExpireEndsAnEndedPublicationAndRemovesAnUnreadableTokenFile(t *testing.T) {
	s := newStore(t, wsA)
	if err := s.Expire(t0); err != nil {
		t.Errorf("no public directory: %v", err)
	}
	_, _ = s.Open(wsA, 3000, "x", t0)
	until := t0.Add(time.Minute)
	_ = s.Publish(wsA, 3000, tok, until, t0)
	if err := s.Expire(until.Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReadPublic(tok); err != nil {
		t.Errorf("expired early: %v", err)
	}
	if err := s.Expire(until); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReadPublic(tok); err != ErrNotOpen {
		t.Errorf("not expired: %v", err)
	}
	if r, _ := s.Read(wsA); !r.Ports[0].PublicUntil.IsZero() {
		t.Errorf("%+v", r.Ports[0])
	}
	pd := filepath.Join(s.StateDir, PublicDir)
	_ = os.WriteFile(filepath.Join(pd, tk2), []byte(`{"v":1}`), 0o600)
	_ = os.WriteFile(filepath.Join(pd, ".x.tmp"), []byte(`x`), 0o600)
	if _, err := s.ReadPublic(tk2); err != ErrUnreadable {
		t.Errorf("unreadable token: %v", err)
	}
	if err := s.Expire(t0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(pd, tk2)); !os.IsNotExist(err) {
		t.Error("the unreadable token file stayed")
	}
	if _, err := os.Lstat(filepath.Join(pd, ".x.tmp")); err != nil {
		t.Error("a name that is not a token was touched")
	}
}

func TestAPublicDirectoryThatIsNotThePrivateOneOfTheBridgeGetsNoToken(t *testing.T) {
	for name, setup := range map[string]func(pd string){
		"mode 0755": func(pd string) { _ = os.Mkdir(pd, 0o700); _ = os.Chmod(pd, 0o755) },
		"a link": func(pd string) {
			other := pd + ".real"
			_ = os.Mkdir(other, 0o700)
			_ = os.Symlink(other, pd)
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStore(t, wsA)
			_, _ = s.Open(wsA, 3000, "x", t0)
			pd := filepath.Join(s.StateDir, PublicDir)
			setup(pd)
			if err := s.Publish(wsA, 3000, tok, t0.Add(time.Hour), t0); err != ErrStore && err != ErrUnreadable {
				t.Errorf("publish: %v", err)
			}
			if _, err := os.Lstat(filepath.Join(pd, tok)); !os.IsNotExist(err) {
				t.Error("a token file was written")
			}
			if _, err := os.Lstat(pd + ".real/" + tok); err == nil {
				t.Error("a token file was written behind the link")
			}
		})
	}
}

func TestATokenFileOfTheWrongModeOrALinkIsUnreadable(t *testing.T) {
	s := newStore(t, wsA)
	_, _ = s.Open(wsA, 3000, "x", t0)
	_ = s.Publish(wsA, 3000, tok, t0.Add(time.Hour), t0)
	p := filepath.Join(s.StateDir, PublicDir, tok)
	_ = os.Chmod(p, 0o644)
	if _, err := s.ReadPublic(tok); err != ErrUnreadable {
		t.Errorf("0644: %v", err)
	}
	_ = os.Remove(p)
	_ = os.Symlink(recPath(s, wsA), p)
	if _, err := s.ReadPublic(tok); err != ErrUnreadable {
		t.Errorf("link: %v", err)
	}
}

// ADR-038 A5 section 4: one function writes. Every write of a file of the record is in update, clearPublicLocked or writePublic (each under writeMu), every exported change goes
// through update, and no other non-test file of the repository names the record's file.
func TestTheRecordHasOneWriterAndNothingElseWritesIt(t *testing.T) {
	b := string(mustRead(t, "store.go"))
	funcs := regexp.MustCompile(`(?m)^func (?:\([^)]*\) )?(\w+)\(`).FindAllStringSubmatchIndex(b, -1)
	body := map[string]string{}
	for i, m := range funcs {
		end := len(b)
		if i+1 < len(funcs) {
			end = funcs[i+1][0]
		}
		body[b[m[2]:m[3]]] = b[m[0]:end]
	}
	writers := map[string]bool{"update": true, "clearPublicLocked": true, "writePublic": true, "Expire": true, "each": true, "writeAt": true, "unlinkAt": true}
	for name, src := range body {
		if (strings.Contains(src, "writeAt(") || strings.Contains(src, "unlinkAt(")) && !writers[name] {
			t.Errorf("%s writes a file of the record outside the one writer", name)
		}
	}
	for _, name := range []string{"Open", "Close", "Publish", "Unpublish", "Stopped", "change"} {
		if !strings.Contains(body[name], "s.update(") {
			t.Errorf("%s does not go through update", name)
		}
	}
	for _, name := range []string{"update", "Expire"} {
		if !strings.Contains(body[name], "writeMu.Lock()") {
			t.Errorf("%s does not hold the one lock", name)
		}
	}
	root := "../../.."
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "testdata") {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") || strings.Contains(filepath.ToSlash(p), "internal/workspace/ports/") {
			return nil
		}
		if bytes.Contains(mustRead(t, p), []byte(`"ports.json"`)) {
			t.Errorf("%s names the record's file: only internal/workspace/ports reads or writes it", p)
		}
		return nil
	})
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

// FIX-1818 (#1830 P3-1, #1829 P3-3): the record is written first and the token file last, so a reader never finds a token whose record does not say so. A record write that fails
// leaves no token file.
func TestAPublishWhoseRecordWriteFailsLeavesNoTokenFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into a read-only directory")
	}
	s := newStore(t, wsA)
	if _, err := s.Open(wsA, 3000, "nevzat", t0); err != nil {
		t.Fatal(err)
	}
	before := mustRead(t, recPath(s, wsA))
	dir := filepath.Join(s.StateDir, wsA)
	_ = os.Chmod(dir, 0o500)
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if err := s.Publish(wsA, 3000, tok, t0.Add(30*time.Minute), t0); err != ErrStore {
		t.Errorf("publish with a record that cannot be written: %v", err)
	}
	_ = os.Chmod(dir, 0o700)
	if _, err := os.Lstat(filepath.Join(s.StateDir, PublicDir, tok)); !os.IsNotExist(err) {
		t.Errorf("a token file exists for a record that does not say so: %v", err)
	}
	if !bytes.Equal(before, mustRead(t, recPath(s, wsA))) {
		t.Error("the record changed")
	}
	noTemp(t, dir)
}

// FIX-1818 (#1830 P3-2, #1829 P3-6): the public directory's owner and mode are checked on every path that opens it (ReadPublic, Expire, the removals of a change, the write),
// not only when a token is written.
func TestEveryPathRefusesAPublicDirectoryThatIsNotThePrivateOneOfTheBridge(t *testing.T) {
	for name, spoil := range map[string]func(t *testing.T, pd string){
		"mode 0755": func(t *testing.T, pd string) { _ = os.Chmod(pd, 0o755) },
		"mode 0710": func(t *testing.T, pd string) { _ = os.Chmod(pd, 0o710) },
		"another owner": func(t *testing.T, pd string) {
			old := euid
			euid = func() int { return old() + 1 }
			t.Cleanup(func() { euid = old })
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStore(t, wsA)
			if _, err := s.Open(wsA, 3000, "x", t0); err != nil {
				t.Fatal(err)
			}
			if err := s.Publish(wsA, 3000, tok, t0.Add(time.Hour), t0); err != nil {
				t.Fatal(err)
			}
			pd := filepath.Join(s.StateDir, PublicDir)
			t.Cleanup(func() { _ = os.Chmod(pd, 0o700) })
			spoil(t, pd)
			if _, err := s.ReadPublic(tok); err != ErrUnreadable {
				t.Errorf("ReadPublic: %v", err)
			}
			if err := s.Expire(t0.Add(2 * time.Hour)); err != ErrUnreadable {
				t.Errorf("Expire: %v", err)
			}
			if err := s.Unpublish(wsA, 3000); err != ErrUnreadable {
				t.Errorf("Unpublish (the removal of a change): %v", err)
			}
			if _, err := os.Lstat(filepath.Join(pd, tok)); err != nil {
				t.Errorf("a path removed a token file of a directory it should not trust: %v", err)
			}
		})
	}
}

// FIX-1818 (#1829 P3-5): the temporary files a crashed write leaves in the public directory are not counted toward the bound of its tokens, and Expire, which runs under the one
// lock (so no write of this Bridge is in flight), removes them.
func TestLeftoverTemporaryFilesNeitherFillTheBoundNorStay(t *testing.T) {
	s := newStore(t, wsA)
	if _, err := s.Open(wsA, 3000, "x", t0); err != nil {
		t.Fatal(err)
	}
	if err := s.Publish(wsA, 3000, tok, t0.Add(time.Hour), t0); err != nil {
		t.Fatal(err)
	}
	pd := filepath.Join(s.StateDir, PublicDir)
	for i := 0; i < maxPublicEntries+6; i++ {
		name := fmt.Sprintf(".%s.%012x.tmp", tok, i)
		if err := os.WriteFile(filepath.Join(pd, name), []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.ReadPublic(tok); err != nil {
		t.Errorf("ReadPublic: %v", err)
	}
	if err := s.Expire(t0); err != nil {
		t.Fatalf("Expire with leftovers: %v", err)
	}
	ents, _ := os.ReadDir(pd)
	if len(ents) != 1 || ents[0].Name() != tok {
		t.Errorf("after Expire the public directory holds %d names, want only the token", len(ents))
	}
	if err := s.Unpublish(wsA, 3000); err != nil {
		t.Errorf("Unpublish: %v", err)
	}
	// another name that is neither a token nor a temporary file of a write is not removed and not counted as a token
	if err := os.WriteFile(filepath.Join(pd, "README"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.Expire(t0); err != nil {
		t.Errorf("Expire: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(pd, "README")); err != nil {
		t.Errorf("a name that is not a leftover was removed: %v", err)
	}
}
