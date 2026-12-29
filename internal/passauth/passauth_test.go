package passauth

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

type rig struct {
	s     *Service
	dir   string
	now   time.Time
	slept []time.Duration
	logs  []string
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{dir: filepath.Join(t.TempDir(), "state"), now: time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)}
	if err := os.Mkdir(r.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	s, err := Open(Options{Dir: r.dir, Now: func() time.Time { return r.now }, Sleep: func(d time.Duration) { r.slept = append(r.slept, d) }, Log: func(m string) { r.logs = append(r.logs, m) }, Iterations: 1000})
	if err != nil {
		t.Fatal(err)
	}
	r.s = s
	return r
}

func plain(c string) string { return strings.ReplaceAll(c, " ", "") }

func TestACodeIs100BitsOfBase32InGroupsOfFourAndIsPrintedOnceInTheLog(t *testing.T) {
	r := newRig(t)
	code := r.s.StartCode()
	if !regexp.MustCompile(`^([A-Z2-7]{4} ){4}[A-Z2-7]{4}$`).MatchString(code) {
		t.Fatalf("code %q is not 5 groups of 4 base32", code)
	}
	if len(r.logs) != 1 || !strings.Contains(r.logs[0], code) {
		t.Errorf("the code was not printed once in the log: %v", r.logs)
	}
	if again := r.s.StartCode(); again != code || len(r.logs) != 1 {
		t.Error("asking again must not make a new code or print again while one is good")
	}
	fi, err := os.Stat(filepath.Join(r.dir, codeFile))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("the code file: %v %v", fi, err)
	}
	if got, err := r.s.Code(); err != nil || got != code {
		t.Errorf("the local command reads %q %v", got, err)
	}
}

func TestTheCodeWorksOnceAndTheFirstPasswordEndsIt(t *testing.T) {
	r := newRig(t)
	code := r.s.StartCode()
	if err := r.s.SetPassword(plain(code), "correct horse battery", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	if !r.s.HasPassword() {
		t.Fatal("no password after the first")
	}
	if err := r.s.SetPassword(plain(code), "another password!!", "another password!!"); !errors.Is(err, ErrAlreadySet) {
		t.Errorf("a second set: %v", err)
	}
	if _, err := r.s.Code(); err == nil {
		t.Error("the code outlives the first password")
	}
	if _, err := os.Stat(filepath.Join(r.dir, codeFile)); !os.IsNotExist(err) {
		t.Error("the code file was not removed")
	}
	if ok, err := r.s.Login("correct horse battery"); !ok || err != nil {
		t.Errorf("login: %v %v", ok, err)
	}
}

func TestACodeWithLowercaseAndSpacesIsTheSameCodeAndAWrongOneIsBadCode(t *testing.T) {
	r := newRig(t)
	code := r.s.StartCode()
	if err := r.s.SetPassword("  "+strings.ToLower(code)+" ", "short", "short"); !errors.Is(err, ErrShort) {
		t.Errorf("a right code with a short password: %v", err)
	}
	if err := r.s.SetPassword("AAAA AAAA AAAA AAAA AAAA", "long enough password", "long enough password"); !errors.Is(err, ErrBadCode) {
		t.Errorf("a wrong code: %v", err)
	}
	if err := r.s.SetPassword(plain(code), "long enough password", "different password!!"); !errors.Is(err, ErrMismatch) {
		t.Errorf("two different passwords: %v", err)
	}
}

// D193: the code is 100 bits and wrong tries do not burn it: an outsider cannot turn it over, and the right code always works.
func TestWrongTriesNeverBurnTheCodeAndNoNewOneIsPrinted(t *testing.T) {
	r := newRig(t)
	code := r.s.StartCode()
	for i := 0; i < 200; i++ {
		if err := r.s.SetPassword("AAAAAAAAAAAAAAAAAAAA", "long enough password", "long enough password"); !errors.Is(err, ErrBadCode) {
			t.Fatalf("try %d: %v", i, err)
		}
	}
	if len(r.logs) != 1 {
		t.Errorf("a wrong try printed a new code: %v", r.logs)
	}
	if got, err := r.s.Code(); err != nil || got != code {
		t.Errorf("the code was replaced by wrong tries: %q %v", got, err)
	}
	if len(r.slept) != 200 || r.slept[0] < time.Second {
		t.Errorf("a wrong try must still wait a second: %d", len(r.slept))
	}
	if err := r.s.SetPassword(plain(code), "long enough password", "long enough password"); err != nil {
		t.Errorf("the right code after 200 wrong tries: %v", err)
	}
}

func TestTheCodeEndsByTimeAndANewOneComesOnlyWhenThePersonAsksOnTheServer(t *testing.T) {
	r := newRig(t)
	code := r.s.StartCode()
	r.now = r.now.Add(CodeTTL - time.Minute)
	if !r.s.CheckCode(code) {
		t.Fatal("the code must work until its time ends")
	}
	r.now = r.now.Add(2 * time.Minute)
	if r.s.CheckCode(code) {
		t.Error("the code worked after its time")
	}
	if err := r.s.SetPassword(plain(code), "long enough password", "long enough password"); !errors.Is(err, ErrBadCode) {
		t.Errorf("an ended code set a password: %v", err)
	}
	if len(r.logs) != 1 {
		t.Errorf("an ended code, or a try with it, printed a new one: %v", r.logs)
	}
	if set, _ := r.s.Status(); set {
		t.Fatal("a password was set with an ended code")
	}
	fresh, err := r.s.Code() // the local command is the person asking on the server
	if err != nil || fresh == code || fresh == "" || len(r.logs) != 2 || !strings.Contains(r.logs[1], fresh) {
		t.Fatalf("asking on the server must make and print a new code: %q %v %v", fresh, err, r.logs)
	}
	if again, _ := r.s.Code(); again != fresh || len(r.logs) != 2 {
		t.Error("asking again while the code is good must not make another")
	}
	if err := r.s.SetPassword(plain(fresh), "long enough password", "long enough password"); err != nil {
		t.Errorf("the new code: %v", err)
	}
}

func TestACodeFileWithNoEndingTimeIsAnEndedCode(t *testing.T) {
	r := newRig(t)
	if err := os.WriteFile(filepath.Join(r.dir, codeFile), []byte("AAAA BBBB CCCC DDDD EEEE\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if r.s.CheckCode("AAAABBBBCCCCDDDDEEEE") {
		t.Error("a code with no time worked")
	}
}

func TestCheckCodeChangesNothingAndWaitsForNothing(t *testing.T) {
	r := newRig(t)
	code := r.s.StartCode()
	for i := 0; i < 20; i++ {
		if r.s.CheckCode("AAAA AAAA AAAA AAAA AAAA") {
			t.Fatal("a wrong code was right")
		}
	}
	if len(r.slept) != 0 || len(r.logs) != 1 {
		t.Errorf("CheckCode slept or printed: %v %v", r.slept, r.logs)
	}
	if !r.s.CheckCode(strings.ToLower(code)) {
		t.Error("the right code, in lower case with its spaces, was refused")
	}
}

func TestAPasswordIsAtLeastTwelveCharactersAndStoredSaltedAndSlow(t *testing.T) {
	r := newRig(t)
	code := r.s.StartCode()
	if err := r.s.SetPassword(plain(code), "elevenchars", "elevenchars"); !errors.Is(err, ErrShort) {
		t.Fatalf("11 characters: %v", err)
	}
	if err := r.s.SetPassword(plain(code), "twelve chars", "twelve chars"); err != nil {
		t.Fatalf("12 characters: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(r.dir, passFile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "twelve chars") {
		t.Error("the password is in the file")
	}
	fi, _ := os.Stat(filepath.Join(r.dir, passFile))
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}
	r2 := newRig(t)
	c2 := r2.s.StartCode()
	_ = r2.s.SetPassword(plain(c2), "twelve chars", "twelve chars")
	b2, _ := os.ReadFile(filepath.Join(r2.dir, passFile))
	if string(b) == string(b2) {
		t.Error("the same password gave the same file: no salt")
	}
	if !strings.Contains(string(b), `"pbkdf2-sha256"`) || !strings.Contains(string(b), `"iterations":1000`) {
		t.Errorf("the file does not say how it was hashed: %s", b)
	}
}

func TestALooseFileOrDirectoryIsRefused(t *testing.T) {
	r := newRig(t)
	code := r.s.StartCode()
	_ = r.s.SetPassword(plain(code), "twelve chars", "twelve chars")
	if err := os.Chmod(filepath.Join(r.dir, passFile), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(Options{Dir: r.dir}); err == nil {
		t.Error("a password file that others can read was accepted")
	}
	_ = os.Chmod(filepath.Join(r.dir, passFile), 0o600)
	if err := os.Chmod(r.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(Options{Dir: r.dir}); err == nil {
		t.Error("a state directory that others can read was accepted")
	}
}

func TestEachWrongPasswordWaitsASecondAndFiveInTenMinutesLockFor15Then30Then60(t *testing.T) {
	r := newRig(t)
	code := r.s.StartCode()
	_ = r.s.SetPassword(plain(code), "twelve chars", "twelve chars")
	r.slept = nil
	for i := 0; i < 5; i++ {
		if ok, err := r.s.Login("wrong password!!"); ok || err != nil {
			t.Fatalf("try %d: %v %v", i, ok, err)
		}
	}
	for _, d := range r.slept {
		if d < time.Second {
			t.Errorf("a wrong try waited %v", d)
		}
	}
	if len(r.slept) != 5 {
		t.Errorf("%d waits for 5 wrong tries", len(r.slept))
	}
	var lk *LockedError
	if ok, err := r.s.Login("twelve chars"); ok || !errors.As(err, &lk) || !lk.Until.Equal(r.now.Add(15*time.Minute)) {
		t.Fatalf("the right password while locked: %v %v", ok, err)
	}
	for step, want := range []time.Duration{30 * time.Minute, 60 * time.Minute, 60 * time.Minute} {
		r.now = r.now.Add(time.Duration([]int{15, 30, 60}[step]) * time.Minute)
		for i := 0; i < 5; i++ {
			_, _ = r.s.Login("wrong password!!")
		}
		if _, err := r.s.Login("x"); !errors.As(err, &lk) || !lk.Until.Equal(r.now.Add(want)) {
			t.Fatalf("lock %d: until %v, want %v (%v)", step+2, lk, r.now.Add(want), err)
		}
	}
}

func TestTheTenMinuteWindowForgetsOldTriesAndARightPasswordResetsTheCount(t *testing.T) {
	r := newRig(t)
	code := r.s.StartCode()
	_ = r.s.SetPassword(plain(code), "twelve chars", "twelve chars")
	for i := 0; i < 4; i++ {
		_, _ = r.s.Login("wrong password!!")
	}
	r.now = r.now.Add(11 * time.Minute)
	for i := 0; i < 4; i++ {
		_, _ = r.s.Login("wrong password!!")
	}
	if _, err := r.s.Login("twelve chars"); err != nil {
		t.Errorf("eight wrong tries in 11 minutes locked: %v", err)
	}
	for i := 0; i < 4; i++ {
		_, _ = r.s.Login("wrong password!!")
	}
	_, _ = r.s.Login("twelve chars") // resets
	for i := 0; i < 4; i++ {
		_, _ = r.s.Login("wrong password!!")
	}
	if _, err := r.s.Login("twelve chars"); err != nil {
		t.Errorf("a right password did not reset the count: %v", err)
	}
}

func TestResetDeletesThePasswordMakesANewCodeAndNeverWaitsForALockout(t *testing.T) {
	r := newRig(t)
	code := r.s.StartCode()
	_ = r.s.SetPassword(plain(code), "twelve chars", "twelve chars")
	for i := 0; i < 5; i++ {
		_, _ = r.s.Login("wrong password!!")
	}
	epoch := r.s.Epoch()
	fresh, err := r.s.Reset()
	if err != nil || r.s.HasPassword() || fresh == "" {
		t.Fatalf("reset: %q %v", fresh, err)
	}
	if r.s.Epoch() == epoch {
		t.Error("a reset must end every session (the epoch changes)")
	}
	if _, err := os.Stat(filepath.Join(r.dir, passFile)); !os.IsNotExist(err) {
		t.Error("the hash file remains")
	}
	if err := r.s.SetPassword(plain(fresh), "a brand new password", "a brand new password"); err != nil {
		t.Fatalf("the new code after a reset: %v", err)
	}
	if ok, err := r.s.Login("a brand new password"); !ok || err != nil {
		t.Errorf("a reset must clear the lockout: %v %v", ok, err)
	}
}

func TestARestartKeepsThePasswordAndAMakesNewCodeOnlyWithoutOne(t *testing.T) {
	r := newRig(t)
	old := r.s.StartCode()
	s2, err := Open(Options{Dir: r.dir, Iterations: 1000, Log: func(m string) { r.logs = append(r.logs, m) }})
	if err != nil {
		t.Fatal(err)
	}
	if c := s2.StartCode(); c == old {
		t.Error("a new start without a password must make a new code")
	}
	code, _ := s2.Code()
	_ = s2.SetPassword(plain(code), "twelve chars", "twelve chars")
	s3, err := Open(Options{Dir: r.dir, Iterations: 1000})
	if err != nil || !s3.HasPassword() || s3.StartCode() != "" {
		t.Errorf("a restart with a password: %v %v", err, s3)
	}
	if ok, _ := s3.Login("twelve chars"); !ok {
		t.Error("the password does not survive a restart")
	}
}

func TestARightPasswordStartsTheLockSteps15MinutesAgain(t *testing.T) {
	r := newRig(t)
	code := r.s.StartCode()
	_ = r.s.SetPassword(plain(code), "twelve chars", "twelve chars")
	for i := 0; i < 5; i++ {
		_, _ = r.s.Login("wrong password!!")
	}
	r.now = r.now.Add(15 * time.Minute)
	if ok, err := r.s.Login("twelve chars"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	for i := 0; i < 5; i++ {
		_, _ = r.s.Login("wrong password!!")
	}
	var lk *LockedError
	if _, err := r.s.Login("x"); !errors.As(err, &lk) || !lk.Until.Equal(r.now.Add(15*time.Minute)) {
		t.Errorf("after a right password the next lock is %v, want 15 minutes", lk)
	}
}

// R2511-B P2-1: a wrong code waits a second, as a wrong password does; a right code does not wait.
func TestAWrongCodeWaitsASecondAndARightOneDoesNot(t *testing.T) {
	var slept []time.Duration
	d := t.TempDir()
	if err := os.Chmod(d, 0o700); err != nil {
		t.Fatal(err)
	}
	s, err := Open(Options{Dir: d, Iterations: 1000, Sleep: func(x time.Duration) { slept = append(slept, x) }})
	if err != nil {
		t.Fatal(err)
	}
	s.StartCode()
	if err := s.SetPassword("AAAA AAAA AAAA AAAA AAAA", "a long enough password", "a long enough password"); !errors.Is(err, ErrBadCode) || len(slept) != 1 || slept[0] != time.Second {
		t.Fatalf("a wrong code: %v %v", err, slept)
	}
	code, _ := s.Code()
	if err := s.SetPassword(code, "a long enough password", "a long enough password"); err != nil || len(slept) != 1 {
		t.Errorf("the right code: %v %v", err, slept)
	}
}

// R2511-B P3-4: a directory the group can read is refused (the mutant that tested only the world bits lived).
func TestADirectoryTheGroupCanReadIsRefused(t *testing.T) {
	for _, m := range []os.FileMode{0o750, 0o710, 0o705, 0o755} {
		d := t.TempDir()
		if err := os.Chmod(d, m); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(Options{Dir: d}); err == nil {
			t.Errorf("mode %04o was accepted", m)
		}
	}
}

// D191: a stored iteration count below 600000 is refused (a file written by hand, or by an older or weaker writer, is not trusted at the number it names).
func TestAStoredCountBelowTheDefaultIsRefusedWhenNoWeakerCountWasAskedFor(t *testing.T) {
	d := t.TempDir()
	if err := os.Chmod(d, 0o700); err != nil {
		t.Fatal(err)
	}
	weak, err := Open(Options{Dir: d, Iterations: 1000})
	if err != nil {
		t.Fatal(err)
	}
	weak.StartCode()
	code, _ := weak.Code()
	if err := weak.SetPassword(code, "a long enough password", "a long enough password"); err != nil {
		t.Fatal(err)
	}
	for _, o := range []Options{{Dir: d}, {Dir: d, Iterations: DefaultIterations}, {Dir: d, Iterations: 599_999 + 1}} {
		if _, err := Open(o); err == nil || !strings.Contains(err.Error(), "fewer than") {
			t.Errorf("a stored 1000 was accepted with %+v: %v", o, err)
		}
	}
	if _, err := Open(Options{Dir: d, Iterations: 1000}); err != nil {
		t.Errorf("the test's own count: %v", err)
	}
}

func TestTheFloorIsExactly600000(t *testing.T) {
	for _, c := range []struct {
		n  int
		ok bool
	}{{599_999, false}, {600_000, true}, {600_001, true}, {10_000_001, false}} {
		d := t.TempDir()
		_ = os.Chmod(d, 0o700)
		b := []byte(fmt.Sprintf(`{"v":1,"alg":"pbkdf2-sha256","iterations":%d,"salt":"AAAAAAAAAAAAAAAAAAAAAA==","hash":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="}`, c.n))
		if err := os.WriteFile(filepath.Join(d, "password.json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(Options{Dir: d}); (err == nil) != c.ok {
			t.Errorf("%d rounds: ok=%v err=%v", c.n, c.ok, err)
		}
	}
}
