package main

import (
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// `cirak doctor --from-unit` as the unit's service user and through LoadCredential (H6-FIX-2, #599): fake `systemctl
// show` text, a fake account database and a credentials layout of temp files. Nothing here needs root or systemd.

const svcUnit = "harness-bridge-private.service"

type unitScn struct {
	h                       *dh
	srcDir                  string // where the LoadCredential= sources live
	svcUID, svcGID, selfUID uint32 // the unit's account; the "doctor" runs as selfUID
	active                  string
	pid                     int
	procListen              func(pid, port int) (bool, error)
}

func newUnitScn(t *testing.T) *unitScn {
	t.Helper()
	h := newDH(t)
	h.f.write(t, `{"token":{"expires":"2099-01-01T00:00:00Z"},"acl":{"roots":["@WS@"],"sessions":["ses_abc"]},"writer":{"lock_dir":"@LOCKS@"}}`)
	src := filepath.Join(h.f.dir, "creds")
	if err := os.Mkdir(src, 0o700); err != nil {
		t.Fatal(err)
	}
	s := &unitScn{h: h, srcDir: src, svcUID: uint32(os.Geteuid()), svcGID: uint32(os.Getegid()), active: "active", pid: 4242}
	s.selfUID = s.svcUID + 4242 // the doctor's own uid is not the unit's
	writeFile(t, filepath.Join(src, "token"), h.f.tokenValue+"\n", 0o600)
	return s
}

// show is the fake `systemctl show` of the unit.
func (s *unitScn) show(extra ...string) {
	lines := []string{
		"User=harness-bridge", "Group=harness-bridge", "ActiveState=" + s.active, "MainPID=" + strconv.Itoa(s.pid),
		"Environment=CIRAK_CONFIG=" + s.h.f.cfg + " CIRAK_TOKEN_FILE=/run/credentials/" + svcUnit + "/token CIRAK_LISTEN=127.0.0.1:8443",
		"LoadCredential=token:" + filepath.Join(s.srcDir, "token"),
	}
	s.h.show = strings.Join(append(lines, extra...), "\n") + "\n"
}

func (s *unitScn) run(args ...string) int {
	d := s.h.deps()
	d.uid = int(s.selfUID)
	d.lookupUser = func(name string) (uint32, uint32, error) {
		if name != "harness-bridge" {
			return 0, 0, errors.New("no such user")
		}
		return s.svcUID, s.svcGID, nil
	}
	d.lookupGroup = func(string) (uint32, error) { return s.svcGID, nil }
	d.procListen = s.procListen
	return runDoctor(append([]string{"--from-unit", svcUnit}, args...), d)
}

func hasRefused(out string) bool { return strings.Contains(out, "REFUSED") }

func TestFromUnitChecksOwnershipAsTheUnitUserNotTheProcessUID(t *testing.T) {
	s := newUnitScn(t)
	s.show()
	code := s.run()
	out := s.h.all()
	if hasRefused(out) || code == 2 {
		t.Fatalf("a directory owned by the unit's user was refused, exit %d:\n%s", code, out)
	}
	if !strings.Contains(out, "service user: harness-bridge (uid ") || !strings.Contains(out, "from the unit") {
		t.Errorf("the run does not say whom the checks are made as:\n%s", out)
	}
	// the other way: a unit whose account is NOT the owner is refused, whatever the doctor's uid is
	s2 := newUnitScn(t)
	s2.svcUID++ // the account is somebody else; the fixture directories keep their real owner
	s2.selfUID = uint32(os.Geteuid())
	s2.show()
	s2.run()
	if o := s2.h.all(); !strings.Contains(o, "must be owned by") {
		t.Errorf("a directory owned by another account was accepted:\n%s", o)
	}
}

func TestFromUnitUnknownAccountIsRefusedNotGuessed(t *testing.T) {
	s := newUnitScn(t)
	s.show()
	s.h.show = strings.Replace(s.h.show, "User=harness-bridge", "User=nobody-here", 1)
	if code := s.run(); code != 2 || !strings.Contains(s.h.all(), "User=nobody-here cannot be resolved on this host") {
		t.Fatalf("exit %d:\n%s", code, s.h.all())
	}
}

func TestFromUnitResolvesLoadCredentialPaths(t *testing.T) {
	for name, c := range map[string]struct {
		mode   os.FileMode
		path   string // the CIRAK_TOKEN_FILE value
		cred   string // an extra property replacing the default declaration
		refuse string
		unver  string
	}{
		"run credentials path, 0600": {mode: 0o600, path: "/run/credentials/" + svcUnit + "/token"},
		"run credentials path, 0640": {mode: 0o640, path: "/run/credentials/" + svcUnit + "/token"},
		"credentials directory form": {mode: 0o600, path: "${CREDENTIALS_DIRECTORY}/token"},
		"too open source":            {mode: 0o644, path: "/run/credentials/" + svcUnit + "/token", refuse: "is too open (mode 0644)"},
		"undeclared credential":      {mode: 0o600, path: "/run/credentials/" + svcUnit + "/other", refuse: `credential "other", which no LoadCredential=`},
		"managed by systemd":         {mode: 0o600, path: "/run/credentials/" + svcUnit + "/token", cred: "SetCredential=token:SET-CRED-DATA-CANARY", unver: "is supplied by systemd itself: not checked here"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newUnitScn(t)
			if err := os.Chmod(filepath.Join(s.srcDir, "token"), c.mode); err != nil {
				t.Fatal(err)
			}
			s.show()
			s.h.show = strings.Replace(s.h.show, "CIRAK_TOKEN_FILE=/run/credentials/"+svcUnit+"/token", "CIRAK_TOKEN_FILE="+c.path, 1)
			if c.cred != "" {
				s.h.show = strings.Replace(s.h.show, "LoadCredential=token:"+filepath.Join(s.srcDir, "token"), c.cred, 1)
			}
			code := s.run()
			out := s.h.all()
			switch {
			case c.refuse != "":
				if code != 2 || !strings.Contains(out, c.refuse) {
					t.Errorf("want a refusal with %q, exit %d:\n%s", c.refuse, code, out)
				}
			case c.unver != "":
				if !strings.Contains(out, c.unver) || strings.Contains(out, "REFUSED") {
					t.Errorf("want %q and no refusal, exit %d:\n%s", c.unver, code, out)
				}
			default:
				if hasRefused(out) || !strings.Contains(out, `via LoadCredential "token" from `+filepath.Join(s.srcDir, "token")) {
					t.Errorf("a LoadCredential token was not resolved, exit %d:\n%s", code, out)
				}
			}
			if strings.Contains(out, s.h.f.tokenValue) || strings.Contains(out, "SET-CRED-DATA-CANARY") {
				t.Error("a credential value reached the output")
			}
		})
	}
}

func TestFromUnitCredentialSourceOwnedBySomebodyElseIsRefused(t *testing.T) {
	s := newUnitScn(t)
	s.show()
	old := fileOwnerFn
	defer func() { fileOwnerFn = old }()
	src := filepath.Join(s.srcDir, "token")
	fileOwnerFn = func(info fs.FileInfo) (uint32, bool) {
		if os.SameFile(info, mustStat(t, src)) {
			return s.svcUID + 777, true // neither root nor the unit's user
		}
		return old(info)
	}
	if s.svcUID+777 == 0 {
		t.Skip("uid wrap")
	}
	if code := s.run(); code != 2 || !strings.Contains(s.h.all(), "must be owned by root or the service user") {
		t.Fatalf("exit %d:\n%s", code, s.h.all())
	}
}

func mustStat(t *testing.T, p string) fs.FileInfo {
	t.Helper()
	i, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return i
}

func TestFromUnitTokenCredentialNameResolvesThroughTheUnit(t *testing.T) {
	// token.credential names the credential; the daemon reads $CREDENTIALS_DIRECTORY/<name>; the doctor maps it
	// through LoadCredential= instead of reporting "cannot resolve"
	s := newUnitScn(t)
	s.show()
	s.h.show = strings.Replace(s.h.show, "CIRAK_TOKEN_FILE=/run/credentials/"+svcUnit+"/token", "CIRAK_TOKEN_CREDENTIAL=token", 1)
	code := s.run()
	out := s.h.all()
	if hasRefused(out) || strings.Contains(out, "cannot resolve it") || code == 2 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if !strings.Contains(out, "via LoadCredential") {
		t.Errorf("the credential name was not resolved:\n%s", out)
	}
}

func TestFromUnitTLSKeyAndCertThroughLoadCredential(t *testing.T) {
	s := newUnitScn(t)
	cert, key := filepath.Join(s.srcDir, "tls-cert"), filepath.Join(s.srcDir, "tls-key")
	writeFile(t, cert, string(selfSignedPEM(t, s.h.now.Add(90*24*3600*1e9))), 0o640)
	writeFile(t, key, "KEY-CONTENT-CANARY\n", 0o640)
	s.h.f.write(t, `{"token":{"expires":"`+s.h.now.Add(3600*1e9).UTC().Format("2006-01-02T15:04:05Z")+`"},"acl":{"roots":["@WS@"],"sessions":["ses_abc"]},"writer":{"lock_dir":"@LOCKS@"}}`)
	s.show("LoadCredential=tls-cert:"+cert, "LoadCredential=tls-key:"+key)
	s.h.show = strings.Replace(s.h.show, "CIRAK_LISTEN=127.0.0.1:8443", "CIRAK_LISTEN=127.0.0.1:8443 CIRAK_PUBLIC_ORIGIN=https://bridge.example CIRAK_PRINCIPAL=operator CIRAK_TLS_CERT=/run/credentials/"+svcUnit+"/tls-cert CIRAK_TLS_KEY=/run/credentials/"+svcUnit+"/tls-key", 1)
	code := s.run()
	out := s.h.all()
	if hasRefused(out) || code == 2 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if !strings.Contains(out, "tls certificate valid until") || !strings.Contains(out, "tls key present and private") {
		t.Errorf("the TLS pair was not checked through its sources:\n%s", out)
	}
	if strings.Contains(out, "KEY-CONTENT-CANARY") || strings.Contains(out, "BEGIN CERTIFICATE") {
		t.Error("key or certificate content printed")
	}
	// an open source key is still refused
	if err := os.Chmod(key, 0o644); err != nil {
		t.Fatal(err)
	}
	s.h.out.Reset()
	s.h.err.Reset()
	if code := s.run(); code != 2 || !strings.Contains(s.h.all(), "tls.key_file") {
		t.Errorf("an open TLS key source passed, exit %d:\n%s", code, s.h.all())
	}
}

func TestFromUnitListenProbeAsksTheUnit(t *testing.T) {
	cases := []struct {
		name    string
		active  string
		listen  bool
		proc    func(pid, port int) (bool, error)
		want    []string
		notWant []string
	}{
		{"active and answering", "active", true, nil, []string{"listening on 127.0.0.1:8443 (unit active, MainPID 4242)"}, []string{"not running"}},
		{"active but the connect fails, the unit's own namespace listens", "active", false, func(pid, port int) (bool, error) { return pid == 4242 && port == 8443, nil },
			[]string{"unit is active (MainPID 4242) but a TCP connect to 127.0.0.1:8443 failed", "MainPID 4242 does listen on port 8443"}, []string{"not running", "nothing is listening"}},
		{"active, no listener in the unit either", "active", false, func(pid, port int) (bool, error) { return false, nil },
			[]string{"unit is active (MainPID 4242) but a TCP connect to 127.0.0.1:8443 failed", "no listener on port 8443"}, []string{"not running"}},
		{"active, cannot look", "active", false, func(pid, port int) (bool, error) { return false, os.ErrPermission },
			[]string{"unit is active (MainPID 4242) but a TCP connect to 127.0.0.1:8443 failed", "could not be inspected"}, []string{"not running"}},
		{"inactive", "inactive", false, nil, []string{"the unit is inactive: nothing is listening on 127.0.0.1:8443"}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := newUnitScn(t)
			s.active, s.h.listen, s.procListen = c.active, c.listen, c.proc
			s.show()
			code := s.run()
			out := s.h.all()
			for _, w := range c.want {
				if !strings.Contains(out, w) {
					t.Errorf("missing %q (exit %d):\n%s", w, code, out)
				}
			}
			for _, w := range c.notWant {
				if strings.Contains(out, w) {
					t.Errorf("unexpected %q:\n%s", w, out)
				}
			}
		})
	}
}

func TestParseSystemctlShowServiceProperties(t *testing.T) {
	text := "User=harness-bridge\nGroup=harness-bridge\nActiveState=active\nMainPID=4242\n" +
		"LoadCredential=token:/etc/hb/token\nLoadCredential=tls-key:/etc/hb/tls.key\nLoadCredentialEncrypted=enc:/etc/hb/enc\nSetCredential=pw:SET-DATA-CANARY\nEnvironment=A=1\n"
	_, _, _, svc, err := parseSystemctlShow(text)
	if err != nil {
		t.Fatal(err)
	}
	if svc.User != "harness-bridge" || svc.Group != "harness-bridge" || svc.Active != "active" || svc.MainPID != 4242 {
		t.Errorf("%+v", svc)
	}
	if svc.Creds["token"] != "/etc/hb/token" || svc.Creds["tls-key"] != "/etc/hb/tls.key" || len(svc.Creds) != 2 {
		t.Errorf("creds %v", svc.Creds)
	}
	if svc.Managed["enc"] != "LoadCredentialEncrypted" || svc.Managed["pw"] != "SetCredential" {
		t.Errorf("managed %v", svc.Managed)
	}
	if strings.Contains(strings.Join([]string{svc.User, svc.Group}, "")+mapString(svc.Creds)+mapString(svc.Managed), "SET-DATA-CANARY") {
		t.Error("SetCredential data was kept")
	}
	for _, bad := range []string{"MainPID=abc\n", "LoadCredential=token\n", "LoadCredential=bad name:/x\n", "Surprise=1\n"} {
		if _, _, _, _, err := parseSystemctlShow(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func mapString(m map[string]string) string {
	var b strings.Builder
	for k, v := range m {
		b.WriteString(k + "=" + v)
	}
	return b.String()
}

func TestFromUnitPlainProcessSourceIsUnchanged(t *testing.T) {
	h := newDH(t)
	if code := h.run("--config", h.f.cfg); code != 0 || strings.Contains(h.all(), "service user:") || strings.Contains(h.all(), "config discovery") {
		t.Fatalf("a process-source doctor changed, exit %d:\n%s", code, h.all())
	}
}

func TestCredentialRefForms(t *testing.T) {
	u := &unitContext{name: "harness-bridge-private", full: svcUnit, svc: &unitService{Creds: map[string]string{"token": "/etc/hb/token"}, Managed: map[string]string{"pw": "SetCredential"}}}
	for path, want := range map[string]struct {
		name string
		kind credKind
	}{
		"%d/token":                                      {"token", credFile},
		"${CREDENTIALS_DIRECTORY}/token":                {"token", credFile},
		"$CREDENTIALS_DIRECTORY/token":                  {"token", credFile},
		"/run/credentials/" + svcUnit + "/token":        {"token", credFile},
		"/run/credentials/harness-bridge-private/token": {"token", credFile},
		"/run/credentials/" + svcUnit + "/pw":           {"pw", credManaged},
		"/run/credentials/" + svcUnit + "/nope":         {"nope", credUnknown},
		"/run/credentials/other.service/token":          {"", credNone},
		"/run/credentials/" + svcUnit + "/../token":     {"", credInvalid},
		"/run/credentials/" + svcUnit + "/a/b":          {"", credInvalid},
		"/etc/hb/token":                                 {"", credNone},
		"":                                              {"", credNone},
	} {
		name, src, kind := u.credentialSource(path)
		if kind != want.kind || name != want.name {
			t.Errorf("%q resolved to (%q, %q, %v), want (%q, %v)", path, name, src, kind, want.name, want.kind)
		}
	}
	if _, src, _ := u.credentialSource("%d/token"); src != "/etc/hb/token" {
		t.Errorf("the source of %%d/token is %q", src)
	}
}

func TestUnitFullName(t *testing.T) {
	for in, want := range map[string]string{"cirak": "cirak.service", "cirak.service": "cirak.service", "x.socket": "x.socket", "a.b": "a.b.service"} {
		if got := unitFullName(in); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
}

func TestProcNetListens(t *testing.T) {
	text := "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n" +
		"   0: 0100007F:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 11111 1 0 100 0 0 10 0\n" +
		"   1: AC120001:20FB 00000000:0000 0A 00000000:00000000 00:00000000 00000000   999        0 22222 1 0 100 0 0 10 0\n" +
		"   2: AC120001:1111 0A0A0A0A:0050 01 00000000:00000000 00:00000000 00000000   999        0 33333 1 0 100 0 0 10 0\n"
	if !procNetListens(text, 8443) {
		t.Error("a LISTEN socket on 0x20FB (8443) was missed")
	}
	if !procNetListens(text, 8080) {
		t.Error("a LISTEN socket on 0x1F90 (8080) was missed")
	}
	if procNetListens(text, 4369) {
		t.Error("an ESTABLISHED socket on 0x1111 was counted as listening")
	}
	if procNetListens(text, 9999) || procNetListens("", 8443) {
		t.Error("a missing port matched")
	}
}

func TestAccessAsJudgesModeBitsForAnotherAccountWithoutSetuid(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	// the directory belongs to uid 5000 (not root, which passes every bit)
	old := fileOwnerFn
	defer func() { fileOwnerFn = old }()
	st := mustStat(t, dir)
	fileOwnerFn = func(info fs.FileInfo) (uint32, bool) {
		if os.SameFile(info, st) {
			return 5000, true
		}
		return old(info)
	}
	_, group := fileOwnerOf(t, dir)
	stranger := &unitContext{svc: &unitService{}, uid: 7000, gid: group + 4000}
	if ok, leaf := accessAs(stranger, dir, false, func(string) bool { t.Fatal("the kernel was asked for another account"); return false }); ok || !leaf {
		t.Errorf("an account that is neither owner nor group passed a 0750 directory (ok=%v leaf=%v)", ok, leaf)
	}
	owner := &unitContext{svc: &unitService{}, uid: 5000, gid: group + 4000}
	if ok, _ := accessAs(owner, dir, true, canWriteDir); !ok {
		t.Error("the owner was refused rwx on its 0750 directory")
	}
	member := &unitContext{svc: &unitService{}, uid: 7000, gid: group}
	if ok, _ := accessAs(member, dir, false, canReadExec); !ok {
		t.Error("the group was refused r-x on its 0750 directory")
	}
	if ok, _ := accessAs(member, dir, true, canWriteDir); ok {
		t.Error("the group was given write on a 0750 directory")
	}
	if err := os.Chmod(dir, 0o550); err != nil {
		t.Fatal(err)
	}
	if ok, _ := accessAs(owner, dir, true, canWriteDir); ok {
		t.Error("the owner was given write on a 0550 directory")
	}
	if ok, _ := accessAs(&unitContext{svc: &unitService{}, uid: 0}, dir, true, canWriteDir); !ok {
		t.Error("root was refused: it passes every mode bit")
	}
	if ok, leaf := accessAs(nil, dir, false, func(string) bool { return true }); !ok || leaf {
		t.Error("no unit must use the kernel's answer")
	}
}

func fileOwnerOf(t *testing.T, p string) (uint32, uint32) {
	t.Helper()
	i := mustStat(t, p)
	o, _ := fileOwner(i)
	g, _ := fileGroup(i)
	return o, g
}

func TestDialReasonIsAValueFreeClass(t *testing.T) {
	if dialReason(&net.OpError{Err: syscall.ECONNREFUSED}) != "connection refused" || dialReason(errors.New("x")) != "failed" {
		t.Error("dialReason")
	}
}

func TestConfigCheckFromUnitUsesTheUnitsAccountToo(t *testing.T) {
	s := newUnitScn(t)
	s.show()
	d := s.h.deps()
	d.uid = int(s.selfUID)
	d.lookupUser = func(string) (uint32, uint32, error) { return s.svcUID, s.svcGID, nil }
	d.lookupGroup = func(string) (uint32, error) { return s.svcGID, nil }
	var out strings.Builder
	d.stdout = &out
	d.stderr = &out
	code := runConfigDeps([]string{"check", "--from-unit", svcUnit}, d)
	if strings.Contains(out.String(), "REFUSED") || code == 2 {
		t.Fatalf("config check as the unit's account refused, exit %d:\n%s", code, out.String())
	}
}

// ---- R601-FIX-1 (#604): two false-PASS paths, discovery in step with the start path ----

func TestConfigCheckFromUnitRefusesAnUnresolvableAccount(t *testing.T) {
	s := newUnitScn(t)
	s.show()
	s.h.show = strings.Replace(s.h.show, "User=harness-bridge", "User=nobody-here", 1)
	d := s.h.deps()
	d.uid = int(s.selfUID)
	d.lookupUser = func(string) (uint32, uint32, error) { return 0, 0, errors.New("no such user") }
	var out strings.Builder
	d.stdout, d.stderr = &out, &out
	code := runConfigDeps([]string{"check", "--from-unit", svcUnit}, d)
	if code != 2 || strings.Contains(out.String(), "result: clean") || !strings.Contains(out.String(), "User=nobody-here cannot be resolved on this host") {
		t.Fatalf("config check passed an unresolvable account, exit %d:\n%s", code, out.String())
	}
}

func TestAnUnresolvedAccountIsNeverRootAndNeverPasses(t *testing.T) {
	s := newUnitScn(t)
	s.show()
	d := s.h.deps()
	d.lookupUser = func(string) (uint32, uint32, error) { return 0, 0, errors.New("no such user") }
	u, err := d.newUnitContext(svcUnit, &unitService{User: "nobody-here"})
	if err != nil || u.err == nil {
		t.Fatalf("an unresolved account must set err: %v %v", u, err)
	}
	if u.uid == 0 || u.gid == 0 {
		t.Errorf("an unresolved account is root (uid %d gid %d)", u.uid, u.gid)
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o777); err != nil { // even the "others" bits must not let it through
		t.Fatal(err)
	}
	if ok, _ := accessAs(u, dir, false, func(string) bool { return true }); ok {
		t.Error("an unresolved account was given r-x")
	}
	if ok, _ := accessAs(u, dir, true, func(string) bool { return true }); ok {
		t.Error("an unresolved account was given rwx")
	}
	// the same for a Group= that does not resolve
	d.lookupUser = func(string) (uint32, uint32, error) { return 4000, 4000, nil }
	d.lookupGroup = func(string) (uint32, error) { return 0, errors.New("no such group") }
	if u, _ = d.newUnitContext(svcUnit, &unitService{User: "x", Group: "nogroup-here"}); u.err == nil || u.gid == 0 {
		t.Errorf("an unresolved group: err=%v gid=%d", u.err, u.gid)
	}
}

// A system unit (systemctl show without --user) with no User= runs as root: the checks are made as uid 0 whoever
// runs the doctor, and a directory owned by the doctor's own account is not "owned by the service user".
func TestFromUnitWithoutUserIsRootWhoeverRunsTheDoctor(t *testing.T) {
	s := newUnitScn(t)
	s.h.noUser = true
	s.show()
	s.h.show = strings.Replace(strings.Replace(s.h.show, "User=harness-bridge\n", "", 1), "Group=harness-bridge\n", "", 1)
	old := fileOwnerFn
	defer func() { fileOwnerFn = old }()
	fileOwnerFn = func(fs.FileInfo) (uint32, bool) { return s.selfUID, true } // everything is "owned by the doctor's uid"
	s.run()
	out := s.h.all()
	if !strings.Contains(out, "service user: root (uid 0, gid 0): the unit sets no User=, and a system unit with none runs as root") {
		t.Errorf("a unit without User= is not checked as root:\n%s", out)
	}
	if !strings.Contains(out, "must be owned by the service user") && !strings.Contains(out, "must be owned by the process user") {
		t.Errorf("a directory owned by the doctor's uid passed for a root unit:\n%s", out)
	}
}

func TestFromUnitDiscoveryFollowsTheStartPath(t *testing.T) {
	home := func(s *unitScn) (string, string) {
		h := filepath.Join(s.h.f.dir, "home")
		return h, filepath.Join(h, ".config", "cirak", "config.json")
	}
	deny := func(t *testing.T, dir string, e error) {
		old := lstatFn
		lstatFn = func(p string) (os.FileInfo, error) {
			if p == dir || strings.HasPrefix(p, dir+string(filepath.Separator)) {
				return nil, &os.PathError{Op: "lstat", Path: p, Err: e}
			}
			return os.Lstat(p)
		}
		t.Cleanup(func() { lstatFn = old })
	}
	t.Run("a per-user EACCES is #600's skip, printed once", func(t *testing.T) {
		s := newUnitScn(t)
		h, user := home(s)
		s.show()
		s.h.show = strings.Replace(s.h.show, "CIRAK_CONFIG="+s.h.f.cfg+" ", "HOME="+h+" ", 1)
		deny(t, h, syscall.EACCES)
		s.run()
		out := s.h.all()
		if n := strings.Count(out, "skipped candidate "+user); n != 1 {
			t.Errorf("the skipped candidate is printed %d times:\n%s", n, out)
		}
		for _, bad := range []string{"config discovery", "set CIRAK_CONFIG", "candidate " + user + ": skipped"} {
			if strings.Contains(out, bad) {
				t.Errorf("a second discovery block (%q) is printed:\n%s", bad, out)
			}
		}
	})
	t.Run("a system file EACCES is fatal as the start refuses it", func(t *testing.T) {
		s := newUnitScn(t)
		h, _ := home(s)
		s.show()
		s.h.show = strings.Replace(s.h.show, "CIRAK_CONFIG="+s.h.f.cfg+" ", "HOME="+h+" ", 1)
		deny(t, filepath.Dir(systemConfigPath), syscall.EACCES)
		code := s.run()
		out := s.h.all()
		if code != 2 || !strings.Contains(out, "REFUSED") || !strings.Contains(out, systemConfigPath) || !strings.Contains(out, "permission denied") {
			t.Errorf("a system file EACCES is not refused, exit %d:\n%s", code, out)
		}
	})
}

func TestACredentialPathThatIsNotACleanNameIsRefused(t *testing.T) {
	for _, tail := range []string{"../token", "a/b", "./token", ".hidden/../x"} {
		s := newUnitScn(t)
		s.show()
		s.h.show = strings.Replace(s.h.show, "CIRAK_TOKEN_FILE=/run/credentials/"+svcUnit+"/token", "CIRAK_TOKEN_FILE=/run/credentials/"+svcUnit+"/"+tail, 1)
		code := s.run()
		if code != 2 || !strings.Contains(s.h.all(), "is not a clean credential name") {
			t.Errorf("%q: exit %d:\n%s", tail, code, s.h.all())
		}
	}
}

func TestProcNetReadIsCapped(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "tcp")
	big := strings.Repeat("   0: 0100007F:1111 00000000:0000 01 00000000:00000000 00:00000000 00000000  1000        0 1 1 0 100 0 0 10 0\n", 80000) // > 4 MiB
	writeFile(t, p, "  sl  local_address\n"+big+"   9: 0100007F:20FB 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 2 1 0 100 0 0 10 0\n", 0o600)
	data, err := readCapped(p, procNetCap)
	if err != nil || len(data) > procNetCap {
		t.Fatalf("read %d bytes (cap %d): %v", len(data), procNetCap, err)
	}
	if procNetListens(string(data), 8443) {
		t.Error("a line past the cap was read")
	}
}
