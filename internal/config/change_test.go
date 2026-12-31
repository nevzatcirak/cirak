package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// SETTINGS-S4 (D200, D202): the change of one key of the free class.
type chRig struct {
	c     *Changer
	dir   string
	env   map[string]string
	src   map[string]Source
	audit []ChangeAudit
	now   time.Time
}

func newChRig(t *testing.T) *chRig {
	r := &chRig{dir: filepath.Join(t.TempDir(), "settings"), env: map[string]string{}, src: map[string]Source{}, now: time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)}
	r.c = &Changer{Dir: r.dir, UID: uint32(os.Geteuid()), Started: r.now.Add(-time.Hour), Now: func() time.Time { return r.now },
		Eff: func(e string) string { return r.env[e] }, Source: func(p string) Source { return r.src[p] }, Audit: func(a ChangeAudit) { r.audit = append(r.audit, a) }, Locked: func() []string { return nil }}
	return r
}

func (r *chRig) change(key, raw string) error {
	_, err := r.c.Change("ada", key, json.RawMessage(raw))
	return err
}

func code(err error) string {
	var ce *ChangeError
	if errors.As(err, &ce) {
		return ce.Code
	}
	return ""
}

func TestAFreeKeyIsChangedThroughTheOverlayAndTheAuditLineHasOldAndNew(t *testing.T) {
	r := newChRig(t)
	r.env["CIRAK_LIVENESS_NO_PROGRESS_S"] = "120"
	res, err := r.c.Change("ada", "liveness.no_progress_s", json.RawMessage("300"))
	if err != nil || !res.RestartNeeded {
		t.Fatalf("%v %+v", err, res)
	}
	f, err := ReadOverlay(r.dir, uint32(os.Geteuid()))
	if err != nil || f == nil || f.EnvForm("liveness.no_progress_s") != "300" {
		t.Fatalf("overlay: %v %v", f, err)
	}
	if len(r.audit) != 1 || r.audit[0] != (ChangeAudit{Who: "ada", Key: "liveness.no_progress_s", Old: "120", New: "300", Outcome: "applied"}) {
		t.Errorf("audit: %+v", r.audit)
	}
	if p, _ := ReadPending(r.dir); p == nil || p.Who != "ada" {
		t.Errorf("no record: %+v", p)
	}
}

func TestTheClassesAboveFreeTheClosedKeysAndUnknownKeysAreRefusedWithAClosedCode(t *testing.T) {
	r := newChRig(t)
	for key, want := range map[string]string{
		"server.listen": ChangeSecondYes, "acl.roots": ChangeSecondYes, "token.file": ChangeSecondYes,
		"settings.dir": ChangeClosed, "console.locked_keys": ChangeClosed, "console.login_allow_private_issuer": ChangeClosed,
		"no.such.key": ChangeUnknownKey,
	} {
		err := r.change(key, `"x"`)
		if code(err) != want {
			t.Errorf("%s: %v, want %s", key, err, want)
		}
	}
	if _, err := os.Stat(r.dir); err == nil {
		t.Error("the directory was made for refused changes")
	}
	for _, a := range r.audit {
		if a.Outcome != "refused" || a.Old != "" || a.New != "" {
			t.Errorf("a refusal carries a value: %+v", a)
		}
	}
}

func TestAKeyThatTheEnvironmentOrAFlagFixesIsSetWhereCirakIsStarted(t *testing.T) {
	for _, s := range []Source{FromEnv, FromFlag} {
		r := newChRig(t)
		r.src["liveness.tool_long_s"] = s
		if err := r.change("liveness.tool_long_s", "700"); code(err) != ChangePinned {
			t.Errorf("%v: %v", s, err)
		}
	}
	r := newChRig(t)
	r.src["liveness.tool_long_s"] = FromFile
	if err := r.change("liveness.tool_long_s", "700"); err != nil {
		t.Errorf("a key of the operator's file may be changed (the overlay wins): %v", err)
	}
}

func TestALockedKeyIsRefusedAndTheValueMustBeOfTheKeysKind(t *testing.T) {
	r := newChRig(t)
	r.c.Locked = func() []string { return []string{"liveness.tool_long_s"} }
	if err := r.change("liveness.tool_long_s", "700"); code(err) != ChangeLocked {
		t.Errorf("locked: %v", err)
	}
	for _, raw := range []string{`"fast"`, `true`, `[1]`, `{"a":1}`, `null`, `1.5`} {
		if err := r.change("liveness.no_progress_s", raw); code(err) != ChangeInvalid {
			t.Errorf("%s: %v", raw, err)
		}
	}
	if err := r.change("doctor.acknowledge", `"x"`); code(err) != ChangeInvalid {
		t.Errorf("a list given a string: %v", err)
	}
}

func TestAChangeToTheValueInForceChangesNothingAndASecondWaitsForTheRestart(t *testing.T) {
	r := newChRig(t)
	r.env["CIRAK_LIVENESS_NO_PROGRESS_S"] = "120"
	if err := r.change("liveness.no_progress_s", "120"); code(err) != ChangeUnchanged {
		t.Errorf("unchanged: %v", err)
	}
	if err := r.change("liveness.no_progress_s", "130"); err != nil {
		t.Fatal(err)
	}
	if err := r.change("liveness.tool_long_s", "700"); code(err) != ChangeRestartDue {
		t.Errorf("a second change before the restart: %v", err)
	}
	// after a restart (this process started later than the change) the record is settled and the next change is taken, the first one kept
	r.c.Started = r.now.Add(time.Minute)
	if err := r.change("liveness.tool_long_s", "700"); err != nil {
		t.Fatalf("after the restart: %v", err)
	}
	f, _ := ReadOverlay(r.dir, uint32(os.Geteuid()))
	if f.EnvForm("liveness.no_progress_s") != "130" || f.EnvForm("liveness.tool_long_s") != "700" {
		t.Errorf("the overlay lost a key: %+v", f)
	}
}

// A change that makes a free key wider is the second yes, not built here: it is refused with its closed code and nothing is written.
func TestAFreeKeyMadeWiderIsTheSecondYes(t *testing.T) {
	for _, c := range []struct{ key, old, raw string }{
		{"server.read_only", "1", "false"}, {"workspace.start_min_free_gib", "8", "4"}, {"workspace.start_min_free_gib", "", "1"}, {"limits.claude_worker_min_free", "8589934592", "1"},
		{"harness.claude.deny_paths", "/a:/b", `["/a"]`}, {"harness.claude.worker_mcp_deny", "Indeed,Remesh", `["Indeed"]`}, {"harness.claude.worker_mcp_deny", "", `["Indeed"]`},
	} {
		r := newChRig(t)
		k, _ := Lookup(c.key)
		r.env[k.Env] = c.old
		if err := r.change(c.key, c.raw); code(err) != ChangeSecondYes {
			t.Errorf("%s %s -> %s: %v", c.key, c.old, c.raw, err)
		}
		if _, err := os.Stat(r.dir); err == nil {
			t.Errorf("%s: something was written", c.key)
		}
	}
	// the narrowing direction is free
	for _, c := range []struct{ key, old, raw string }{
		{"server.read_only", "", "true"}, {"workspace.start_min_free_gib", "2", "8"}, {"limits.claude_worker_min_free", "", "8589934592"},
		{"harness.claude.deny_paths", "/a", `["/a","/b"]`}, {"harness.claude.worker_mcp_deny", "Indeed", `["Indeed","Remesh"]`},
	} {
		r := newChRig(t)
		k, _ := Lookup(c.key)
		r.env[k.Env] = c.old
		if err := r.change(c.key, c.raw); err != nil {
			t.Errorf("%s %s -> %s: %v", c.key, c.old, c.raw, err)
		}
	}
}

// Every key of the free class is either a taste key or has a direction that is checked: a new free key cannot arrive without one of the two.
func TestEveryFreeKeyIsTasteOrHasADirection(t *testing.T) {
	dir := map[string]bool{}
	for _, k := range FreeKeysWithADirection {
		dir[k] = true
	}
	for p, c := range classes {
		if c.Class != ClassFree {
			continue
		}
		if dir[p] == tasteKeys[p] {
			t.Errorf("%s is free and is %s: it must be exactly one of the two lists", p, map[bool]string{true: "in both", false: "in neither"}[dir[p]])
		}
	}
	for p := range tasteKeys {
		if c, ok := ClassOf(p); !ok || c.Class != ClassFree {
			t.Errorf("%s is in the taste list and is not free", p)
		}
	}
	for _, p := range FreeKeysWithADirection {
		if c, ok := ClassOf(p); !ok || c.Class != ClassFree {
			t.Errorf("%s is in the direction list and is not free", p)
		}
	}
}

func TestEveryFreeKeyRoundTripsThroughTheOverlayFile(t *testing.T) {
	for p, c := range classes {
		if c.Class != ClassFree {
			continue
		}
		k, _ := Lookup(p)
		var raw string
		switch k.Kind {
		case Bool:
			raw = "true"
		case Int:
			raw = "7"
		case List:
			raw = `["/x"]`
			if k.List != PathList {
				raw = `["x"]`
			}
		default:
			raw = `"x"`
		}
		nf, err := Parse(valueDoc(p, json.RawMessage(raw)))
		if err != nil {
			t.Logf("%s: the sample %s does not parse (%v); skipped", p, raw, err)
			continue
		}
		back, err := Parse((&File{Values: nf.Values}).JSON())
		if err != nil || back.EnvForm(p) != nf.EnvForm(p) {
			t.Errorf("%s: %v %q vs %q", p, err, back.EnvForm(p), nf.EnvForm(p))
		}
	}
}

func TestTheAuditValueHidesSecretsAndTheUserinfoAndQueryOfAURL(t *testing.T) {
	if got := AuditValue("token.file", "/etc/x"); got != "set" {
		t.Errorf("secret: %q", got)
	}
	if got := AuditValue("token.file", ""); got != "unset" {
		t.Errorf("secret unset: %q", got)
	}
	if got := AuditValue("server.public_origin", "https://bob:pw@example.com/a?token=abc#f"); got != "https://example.com/a" {
		t.Errorf("url: %q", got)
	}
	if got := AuditValue("server.public_origin", "::not a url"); got != "(not shown)" {
		t.Errorf("bad url: %q", got)
	}
	if got := AuditValue("harness.claude.model", strings.Repeat("é", 300)); len([]rune(got)) != maxChangeValueText+3 {
		t.Errorf("long: %d", len([]rune(got)))
	}
	if AuditValue("no.such", "x") != "" {
		t.Error("unknown key")
	}
}

func TestTheListShowsTheFreeKeysWithTheirStateAndNoSecret(t *testing.T) {
	r := newChRig(t)
	r.src["liveness.tool_long_s"] = FromEnv
	r.c.Locked = func() []string { return []string{"liveness.monitor_max_s"} }
	r.env["CIRAK_LIVENESS_TOOL_LONG_S"] = "600"
	rows := r.c.List()
	if len(rows) != 15 {
		t.Fatalf("%d rows", len(rows))
	}
	by := map[string]Row{}
	for i, w := range rows {
		by[w.Key] = w
		if i > 0 && rows[i-1].Key >= w.Key {
			t.Error("not sorted")
		}
	}
	if by["liveness.tool_long_s"].State != StateSetAtStart || by["liveness.monitor_max_s"].State != StateLocked || by["liveness.no_progress_s"].State != StateChangeable {
		t.Errorf("states: %+v", by)
	}
	if by["liveness.tool_long_s"].Value != "600" {
		t.Errorf("value: %+v", by["liveness.tool_long_s"])
	}
	if err := r.change("liveness.no_progress_s", "130"); err != nil {
		t.Fatal(err)
	}
	for _, w := range r.c.List() {
		if w.Key == "liveness.no_progress_s" && w.State != StateRestartDue {
			t.Errorf("after a change: %+v", w)
		}
	}
	r.c.Dir = ""
	for _, w := range r.c.List() {
		if w.State != StateNoSettingsOn && w.State != StateSetAtStart {
			t.Errorf("without a settings dir: %+v", w)
		}
	}
}

func TestWidensDirectly(t *testing.T) {
	for _, c := range []struct {
		key, old, new string
		want          bool
	}{
		{"server.read_only", "1", "1", false}, {"server.read_only", "1", "0", true}, {"server.read_only", "0", "1", false}, {"server.read_only", "", "0", false},
		{"workspace.start_min_free_gib", "8", "8", false}, {"workspace.start_min_free_gib", "8", "7", true}, {"workspace.start_min_free_gib", "2", "abc", true}, {"workspace.start_min_free_gib", "abc", "9", true},
		{"harness.claude.deny_paths", "/a:/b", "/b:/a:/c", false}, {"harness.claude.deny_paths", "/a:/b", "/a", true},
		{"liveness.tool_long_s", "600", "1", false}, {"no.such.key", "a", "b", true},
	} {
		if got := Widens(c.key, c.old, c.new); got != c.want {
			t.Errorf("Widens(%s, %q, %q) = %v, want %v", c.key, c.old, c.new, got, c.want)
		}
	}
}

func TestTheAuditLineBoundsALongValue(t *testing.T) {
	r := newChRig(t)
	long := strings.Repeat("x", 500)
	if err := r.change("harness.claude.model", `"`+long+`"`); err != nil {
		t.Fatal(err)
	}
	if got := r.audit[0].New; len(got) != maxChangeValueText+3 || !strings.HasSuffix(got, "...") {
		t.Errorf("new value not bounded: %d", len(got))
	}
}
