package profiles

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func notRoot(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory modes")
	}
}

func secretFile(s *Store, profile, name string) string {
	return filepath.Join(s.Dir, SecretsDir, profile, name)
}

// Review #1486 P3-1: a read never creates the state directory (nor any parent), whatever page or Chat view asks.
func TestAReadNeverCreatesADirectory(t *testing.T) {
	root := t.TempDir()
	s := &Store{Dir: filepath.Join(root, "state", "profiles"), Now: func() time.Time { return t0 }}
	if ps, err := s.List(); err != nil || len(ps) != 1 {
		t.Fatalf("%v %v", ps, err)
	}
	if _, err := s.Get("default"); err != nil {
		t.Fatal(err)
	}
	if ps, err := s.ListIfExists(); err != nil || ps != nil {
		t.Fatalf("%v %v", ps, err)
	}
	if ents, _ := os.ReadDir(root); len(ents) != 0 {
		t.Errorf("a read created %v", ents)
	}
	// a writer does create it, 0700
	if _, err := s.SetFields("default", 1, Fields{Description: "x"}); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(s.Dir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("the writer's directory: %v %v", fi, err)
	}
}

// Review #1486 P3-2: a replace whose record cannot be saved leaves the old value and the old record together, and no temporary file.
func TestAReplaceThatCannotSaveTheRecordKeepsTheOldValue(t *testing.T) {
	notRoot(t)
	s := newStore(t)
	if _, _, err := s.PutSecret("default", "tok", "old-value-1", false, t0.AddDate(0, 0, 90)); err != nil {
		t.Fatal(err)
	}
	before, _ := s.Get("default")
	if err := os.Chmod(s.Dir, 0o500); err != nil { // profiles.json cannot be rewritten
		t.Fatal(err)
	}
	defer os.Chmod(s.Dir, 0o700)
	if _, _, err := s.PutSecret("default", "tok", "new-value-2", true, t0.AddDate(0, 0, 90)); !errors.Is(err, ErrStore) {
		t.Fatalf("the save failure: %v", err)
	}
	_ = os.Chmod(s.Dir, 0o700)
	if got, _ := os.ReadFile(secretFile(s, "default", "tok")); string(got) != "old-value-1" {
		t.Errorf("the value on disk changed although the record was not saved: %q", got)
	}
	after, _ := s.Get("default")
	if after.Version != before.Version || after.Secrets[0].Fingerprint != before.Secrets[0].Fingerprint {
		t.Errorf("the record changed: %+v -> %+v", before, after)
	}
	ents, _ := os.ReadDir(filepath.Dir(secretFile(s, "default", "tok")))
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("a temporary file is left: %s", e.Name())
		}
	}
}

// Review #1485 P3-1: a delete whose file cannot be removed is an error and the record still lists the secret.
func TestADeleteThatCannotRemoveTheFileIsAnErrorAndKeepsTheRecord(t *testing.T) {
	notRoot(t)
	s := newStore(t)
	if _, _, err := s.PutSecret("default", "tok", "value-1", false, t0.AddDate(0, 0, 90)); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(secretFile(s, "default", "tok"))
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o700)
	if _, err := s.DeleteSecret("default", "tok"); !errors.Is(err, ErrStore) {
		t.Fatalf("the removal failure: %v", err)
	}
	p, _ := s.Get("default")
	if len(p.Secrets) != 1 || p.Version != 2 {
		t.Errorf("the record changed although the value is still on disk: %+v", p)
	}
	_ = os.Chmod(dir, 0o700)
	if _, err := s.DeleteSecret("default", "tok"); err != nil {
		t.Errorf("the retry: %v", err)
	}
	if _, err := os.Lstat(secretFile(s, "default", "tok")); err == nil {
		t.Error("the file is still there")
	}
}

// Review #1486 P3-3: the temporary name is made O_EXCL: a file or a link already there is neither reused, followed nor overwritten.
func TestTheTemporaryFileIsCreatedExclusively(t *testing.T) {
	dir := t.TempDir()
	seq := [][6]byte{{1, 2, 3, 4, 5, 6}, {1, 2, 3, 4, 5, 6}, {1, 2, 3, 4, 5, 6}, {9, 9, 9, 9, 9, 9}, {8, 8, 8, 8, 8, 8}}
	i := 0
	old := randRead
	randRead = func(b []byte) (int, error) { copy(b, seq[i][:]); i++; return len(b), nil }
	defer func() { randRead = old }()
	taken := filepath.Join(dir, ".tok.010203040506.tmp")
	if err := os.WriteFile(taken, []byte("PRE-EXISTING"), 0o600); err != nil {
		t.Fatal(err)
	}
	tmp, err := writeTemp(dir, "tok", []byte("fresh"))
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(taken); string(got) != "PRE-EXISTING" {
		t.Errorf("an existing file was overwritten: %q", got)
	}
	if tmp == taken {
		t.Error("the existing name was reused")
	}
	// a link at the name is not followed either
	target := filepath.Join(dir, "victim")
	_ = os.WriteFile(target, []byte("VICTIM"), 0o600)
	_ = os.Remove(taken)
	if err := os.Symlink(target, taken); err != nil {
		t.Fatal(err)
	}
	i = 0
	if _, err := writeTemp(dir, "tok", []byte("fresh2")); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(target); string(got) != "VICTIM" {
		t.Errorf("a link was followed: %q", got)
	}
}

// Review #1486 P3-5: the record's keys are exact: Go's decoder would take "Format" for "format"; the store refuses it.
func TestARecordWithAnOddlyCasedKeyIsRefused(t *testing.T) {
	for name, body := range map[string]string{
		"upper":  `{"Format":1,"profiles":{}}`,
		"both":   `{"format":1,"Format":2,"profiles":{}}`,
		"kelvin": `{"format":1,"profiles":{"default":{"version":1,"secrets":{}}},"\u212Aey":1}`,
		"nested": `{"format":1,"profiles":{"default":{"Version":1}}}`,
	} {
		s := newStore(t)
		if err := os.MkdirAll(s.Dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(s.Dir, FileName), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.List(); !errors.Is(err, ErrStore) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Review #1485 P3-3: a name that holds a long hexadecimal run is a key in the wrong field.
func TestASecretNameThatLooksLikeAKeyIsRefused(t *testing.T) {
	for _, n := range []string{"0123456789abcdef", "tok_0123456789abcdef0123456789abcdef"[:32], "aaaaaaaaaaaaaaaaaaaa"} {
		if ValidSecretName(n) {
			t.Errorf("%q is accepted", n)
		}
		if _, _, err := newStore(t).PutSecret("default", n, "value-1", false, t0.AddDate(0, 0, 9)); !errors.Is(err, ErrSecret) {
			t.Errorf("%q: %v", n, err)
		}
	}
	for _, n := range []string{"github_token", "k", "deploy_key_2", "0123456789abcde"} {
		if !ValidSecretName(n) {
			t.Errorf("%q is refused", n)
		}
	}
}

// Review #1485 P3-4: the directories of the secrets are checked by their own mode and type, and a link at the final path is replaced, not followed.
func TestTheSecretDirectoriesAndTheFinalPathAreChecked(t *testing.T) {
	notRoot(t)
	for name, prep := range map[string]func(s *Store){
		"secrets is a link": func(s *Store) {
			_ = os.MkdirAll(s.Dir, 0o700)
			other := t.TempDir()
			_ = os.Symlink(other, filepath.Join(s.Dir, SecretsDir))
		},
		"secrets is wide": func(s *Store) {
			_ = os.MkdirAll(filepath.Join(s.Dir, SecretsDir), 0o700)
			_ = os.Chmod(filepath.Join(s.Dir, SecretsDir), 0o755)
		},
		"profile dir is a link": func(s *Store) {
			_ = os.MkdirAll(filepath.Join(s.Dir, SecretsDir), 0o700)
			_ = os.Symlink(t.TempDir(), filepath.Join(s.Dir, SecretsDir, "default"))
		},
		"profile dir is wide": func(s *Store) {
			_ = os.MkdirAll(filepath.Join(s.Dir, SecretsDir, "default"), 0o700)
			_ = os.Chmod(filepath.Join(s.Dir, SecretsDir, "default"), 0o770)
		},
	} {
		s := newStore(t)
		prep(s)
		if _, _, err := s.PutSecret("default", "tok", canary, false, t0.AddDate(0, 0, 9)); !errors.Is(err, ErrStore) {
			t.Errorf("%s: %v", name, err)
		}
	}
	s := newStore(t)
	if _, _, err := s.PutSecret("default", "tok", "first-value", false, t0.AddDate(0, 0, 9)); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(t.TempDir(), "victim")
	_ = os.WriteFile(victim, []byte("VICTIM"), 0o600)
	final := secretFile(s, "default", "tok")
	_ = os.Remove(final)
	if err := os.Symlink(victim, final); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.PutSecret("default", "tok", "second-value", true, t0.AddDate(0, 0, 9)); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(victim); !bytes.Equal(got, []byte("VICTIM")) {
		t.Errorf("the link target was written: %q", got)
	}
	if fi, err := os.Lstat(final); err != nil || fi.Mode()&os.ModeSymlink != 0 || fi.Mode().Perm() != 0o600 {
		t.Errorf("the final path: %v %v", fi, err)
	}
}
