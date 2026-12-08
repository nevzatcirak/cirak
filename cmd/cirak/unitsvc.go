package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/nevzatcirak/cirak/internal/admin"
)

// The service identity and the credentials of a unit (H6-FIX-2, #599; ADR-027 "As built"). `doctor --from-unit`
// is run by an operator, usually as root, to answer "would this unit start": every ownership rule is therefore
// evaluated against the unit's own User=/Group= (read with `systemctl show`, resolved with the account database
// and compared by stat only; nothing here calls setuid), a LoadCredential= path is resolved to the file systemd
// copies it from, and "is it listening" asks the unit before it concludes anything. No value of a credential is
// ever printed; only names, paths, modes and ids are.

// unitService is what `systemctl show` says about the unit beyond its environment.
type unitService struct {
	User, Group string            // "" means the property is unset: the unit runs as root
	Active      string            // ActiveState=, "" when not printed
	MainPID     int               // MainPID=, 0 when none
	Creds       map[string]string // LoadCredential= name -> the absolute file it is loaded from
	Managed     map[string]string // credentials systemd supplies itself: name -> directive, never checked here
}

var credentialNamePattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,255}$`)

// addCredential records one `name:value` entry of a credential property. Only the name and, for LoadCredential=,
// the source path are kept: the data of SetCredential= is not stored.
func (s *unitService) addCredential(prop, entry string) error {
	name, rest, ok := strings.Cut(entry, ":")
	if !ok || !credentialNamePattern.MatchString(name) {
		return fmt.Errorf("%s= of the unit has an entry that is not NAME:VALUE", prop)
	}
	if prop == "LoadCredential" && strings.HasPrefix(rest, "/") && !strings.ContainsAny(rest, "*?[") {
		if s.Creds == nil {
			s.Creds = map[string]string{}
		}
		s.Creds[name] = rest
		return nil
	}
	if s.Managed == nil {
		s.Managed = map[string]string{}
	}
	s.Managed[name] = prop // LoadCredentialEncrypted=, SetCredential= and a LoadCredential= that is not a plain file
	return nil
}

// credentialEntries splits the value of a credential property: one entry per line, or several separated by spaces.
func credentialEntries(v string) []string {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil
	}
	words := strings.Fields(v)
	for _, w := range words {
		if !strings.Contains(w, ":") {
			return []string{v}
		}
	}
	return words
}

// unitContext is the resolved identity of the unit a doctor run reads: it is set only for --from-unit.
type unitContext struct {
	name     string // the --from-unit argument
	full     string // name with systemd's ".service" when the argument had no unit-type suffix
	svc      *unitService
	uid, gid uint32
	err      error // the account could not be resolved: `doctor` and `config check` refuse on it (`config import` does not use the account)
}

var unitTypeSuffix = regexp.MustCompile(`\.(service|socket|target|timer|scope|slice|path|mount|automount|swap|device)$`)

func unitFullName(name string) string {
	if unitTypeSuffix.MatchString(name) {
		return name
	}
	return name + ".service"
}

// credentialsDir is the directory systemd shows the unit as $CREDENTIALS_DIRECTORY.
func (u *unitContext) credentialsDir() string { return "/run/credentials/" + u.full }

// newUnitContext resolves the account of the unit. A unit without User= runs as root. An account that cannot be
// resolved sets err (the doctor and `config check` refuse on it) and becomes an account that is neither root nor
// anybody: never a fall back to the doctor's own uid, never uid 0.
func (d doctorDeps) newUnitContext(name string, svc *unitService) (*unitContext, error) {
	if svc == nil {
		svc = &unitService{}
	}
	u := &unitContext{name: name, full: unitFullName(name), svc: svc}
	lookupUser, lookupGroup := d.lookupUser, d.lookupGroup
	if lookupUser == nil {
		lookupUser = osLookupUser
	}
	if lookupGroup == nil {
		lookupGroup = osLookupGroup
	}
	// Every unit read with `systemctl show` (no --user) is a system unit: with no User= it runs as root, whoever
	// runs the doctor (uid 0, gid 0). The checks are made by stat against that account, never against the doctor's.
	if svc.User != "" {
		uid, gid, err := lookupUser(svc.User)
		if err != nil {
			u.fail(fmt.Errorf("User=%s cannot be resolved on this host (%v), so ownership cannot be checked as the service user", svc.User, err))
			return u, nil
		}
		u.uid, u.gid = uid, gid
	}
	if svc.Group != "" {
		gid, err := lookupGroup(svc.Group)
		if err != nil {
			u.fail(fmt.Errorf("Group=%s cannot be resolved on this host (%v)", svc.Group, err))
			return u, nil
		}
		u.gid = gid
	}
	return u, nil
}

func osLookupUser(name string) (uint32, uint32, error) {
	acct, err := user.Lookup(name)
	if err != nil {
		return 0, 0, errors.New("no such user")
	}
	uid, uerr := strconv.ParseUint(acct.Uid, 10, 32)
	gid, gerr := strconv.ParseUint(acct.Gid, 10, 32)
	if uerr != nil || gerr != nil {
		return 0, 0, errors.New("the account has no numeric id")
	}
	return uint32(uid), uint32(gid), nil
}

func osLookupGroup(name string) (uint32, error) {
	g, err := user.LookupGroup(name)
	if err != nil {
		return 0, errors.New("no such group")
	}
	gid, err := strconv.ParseUint(g.Gid, 10, 32)
	if err != nil {
		return 0, errors.New("the group has no numeric id")
	}
	return uint32(gid), nil
}

// unknownAccount is the id of an account that could not be resolved: no file is owned by it and it is not root.
const unknownAccount = ^uint32(0)

// fail records that the account cannot be resolved and makes it an account that can never satisfy a check.
func (u *unitContext) fail(err error) { u.err, u.uid, u.gid = err, unknownAccount, unknownAccount }

// describe is the one value-free line that says whom the checks are made as.
func (u *unitContext) describe() string {
	who := fmt.Sprintf("root (uid %d, gid %d): the unit sets no User=, and a system unit with none runs as root", u.uid, u.gid)
	if u.svc.User != "" {
		who = fmt.Sprintf("%s (uid %d, gid %d)", u.svc.User, u.uid, u.gid)
	}
	state := u.svc.Active
	if state == "" {
		state = "unknown"
	}
	s := fmt.Sprintf("service user: %s, from the unit; ownership rules are compared by stat against it. unit state: %s", who, state)
	if u.svc.MainPID > 0 {
		s += fmt.Sprintf(" (MainPID %d)", u.svc.MainPID)
	}
	return s
}

// credKind says how a credential path was resolved.
type credKind int

const (
	credNone    credKind = iota // not a credential path
	credFile                    // LoadCredential= with a plain source file
	credManaged                 // supplied by systemd itself (SetCredential=, LoadCredentialEncrypted=)
	credUnknown                 // inside the credentials directory but declared by no directive of the unit
	credInvalid                 // inside the credentials directory but not a single clean credential name
)

// credentialRef resolves a path to the credential it names: %d/<n>, ${CREDENTIALS_DIRECTORY}/<n>,
// $CREDENTIALS_DIRECTORY/<n> and /run/credentials/<unit>[.service]/<n>. The specifier forms are tolerated although
// `systemctl show` normally prints them expanded.
func (u *unitContext) credentialRef(path string) (name string, ok bool) {
	for _, prefix := range []string{"%d/", "${CREDENTIALS_DIRECTORY}/", "$CREDENTIALS_DIRECTORY/", u.credentialsDir() + "/", "/run/credentials/" + u.name + "/"} {
		if rest, found := strings.CutPrefix(path, prefix); found && credentialNamePattern.MatchString(rest) && rest != "." && rest != ".." {
			return rest, true
		}
	}
	return "", false
}

// insideCredentials reports whether a path starts in the unit's credentials directory in any of its forms.
func (u *unitContext) insideCredentials(path string) bool {
	for _, prefix := range []string{"%d/", "${CREDENTIALS_DIRECTORY}/", "$CREDENTIALS_DIRECTORY/", u.credentialsDir() + "/", "/run/credentials/" + u.name + "/"} {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	return false
}

// credentialSource resolves a path through the unit's directives. The returned source is the file systemd loads
// the credential from when kind is credFile.
func (u *unitContext) credentialSource(path string) (name, source string, kind credKind) {
	name, ok := u.credentialRef(path)
	if !ok {
		if u.insideCredentials(path) {
			return "", "", credInvalid
		}
		return "", "", credNone
	}
	if src, ok := u.svc.Creds[name]; ok {
		return name, src, credFile
	}
	if _, ok := u.svc.Managed[name]; ok {
		return name, "", credManaged
	}
	return name, "", credUnknown
}

// sourceProblem judges the file a LoadCredential= reads: a regular file (not a symlink) owned by root or the
// service user, readable by systemd and by nobody else beyond its group: 0600, 0640, 0400 and 0440 pass. It is
// systemd, not the file's mode, that hands the service its private copy.
func (u *unitContext) sourceProblem(info fs.FileInfo) string {
	if !info.Mode().IsRegular() {
		return "is not a regular file (a symlink or a special file)"
	}
	owner, ok := fileOwnerFn(info)
	if !ok || (owner != 0 && owner != u.uid) {
		return "must be owned by root or the service user"
	}
	if info.Mode().Perm()&0o027 != 0 {
		return fmt.Sprintf("is too open (mode %04o): no access for others and no group write", info.Mode().Perm())
	}
	return ""
}

// fileOwnerFn is fileOwner; a variable so a test can present a file owned by somebody else.
var fileOwnerFn = fileOwner

var errManagedCredential = errors.New("credential is supplied by systemd itself")

// readSecretUnit is readSecret for a doctor run of a unit: a *_FILE value that names a credential of the unit is
// read from its LoadCredential= source and judged by sourceProblem. Anything else goes through readSecret
// unchanged. It never returns a value in an error.
func readSecretUnit(env func(string) string, name string, u *unitContext) (string, error) {
	if u == nil {
		return readSecret(env, name)
	}
	direct, path := env(name), env(name+"_FILE")
	if direct != "" && path != "" {
		return "", fmt.Errorf("%s and %s_FILE are mutually exclusive", name, name)
	}
	cname, source, kind := u.credentialSource(path)
	switch kind {
	case credNone:
		return readSecret(env, name)
	case credManaged:
		return "", fmt.Errorf("%s_FILE: credential %q is %w: not checked here", name, cname, errManagedCredential)
	case credInvalid:
		return "", fmt.Errorf("%s_FILE is inside the unit's credentials directory but is not a clean credential name (one name of [A-Za-z0-9._-], no path)", name)
	case credUnknown:
		return "", fmt.Errorf("%s_FILE names credential %q, which no LoadCredential=, LoadCredentialEncrypted= or SetCredential= of the unit declares", name, cname)
	}
	f, err := openSecret(source)
	if err != nil {
		return "", fmt.Errorf("%s_FILE: the LoadCredential= source of credential %q is inaccessible (%s)", name, cname, unwrapErr(err))
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", fmt.Errorf("%s_FILE: the source of credential %q is inaccessible", name, cname)
	}
	if p := u.sourceProblem(info); p != "" {
		return "", fmt.Errorf("%s_FILE: the LoadCredential= source of credential %q %s", name, cname, p)
	}
	if info.Size() < 1 || info.Size() > 16384 {
		return "", fmt.Errorf("%s_FILE size invalid", name)
	}
	b, err := io.ReadAll(io.LimitReader(f, 16385))
	if err != nil || len(b) < 1 || len(b) > 16384 {
		return "", fmt.Errorf("%s_FILE unreadable or size invalid", name)
	}
	value := strings.TrimSuffix(strings.TrimSuffix(string(b), "\n"), "\r")
	if value == "" || strings.ContainsAny(value, "\r\n\x00") {
		return "", errors.New(name + "_FILE contains invalid secret")
	}
	return value, nil
}

// secretVia is the value-free "via LoadCredential" note for a *_FILE variable, or "".
func secretVia(env func(string) string, name string, u *unitContext) string {
	if u == nil {
		return ""
	}
	if cname, source, kind := u.credentialSource(env(name + "_FILE")); kind == credFile {
		return fmt.Sprintf(" (via LoadCredential %q from %s)", cname, source)
	}
	return ""
}

// accessAs is canReadExec/canWriteDir for the unit's user. When the doctor already runs as that user the
// kernel's own answer is used; otherwise (root asking about another account) only the mode bits of the directory
// itself are judged against the owner, the group and the others, never setuid: the traversal of its parents is
// not checked, which the caller says.
func accessAs(u *unitContext, path string, write bool, kernel func(string) bool) (ok bool, leafOnly bool) {
	if u != nil && u.err != nil {
		return false, true // an account that could not be resolved never passes
	}
	if u == nil || u.uid == uint32(os.Geteuid()) {
		return kernel(path), false
	}
	info, err := os.Stat(path)
	if err != nil {
		return false, true
	}
	var owner, group uint32
	if o, k := fileOwnerFn(info); k {
		owner = o
	}
	if g, k := fileGroup(info); k {
		group = g
	}
	need := os.FileMode(0o5) // r and x
	if write {
		need = 0o3 // w and x
	}
	perm := info.Mode().Perm()
	switch {
	case u.uid == 0:
		return true, true // root passes every mode bit
	case owner == u.uid:
		return perm>>6&need == need, true
	case group == u.gid:
		return perm>>3&need == need, true
	default:
		return perm&need == need, true
	}
}

// active reports whether systemd says the unit is active.
func (u *unitContext) active() bool { return u != nil && u.svc.Active == "active" }

// pidListens reports whether the process listens on a TCP port in its own network namespace, from
// /proc/<pid>/net/tcp and tcp6 (state 0A is LISTEN). It reads nothing but those two files.
func pidListens(pid, port int) (bool, error) {
	if pid <= 0 {
		return false, errors.New("no MainPID")
	}
	found := false
	var firstErr error
	for _, f := range []string{"tcp", "tcp6"} {
		data, err := readCapped(filepath.Join("/proc", strconv.Itoa(pid), "net", f), procNetCap)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if procNetListens(string(data), port) {
			found = true
		}
	}
	if !found && firstErr != nil {
		return false, unwrapErr(firstErr)
	}
	return found, nil
}

// procNetListens scans the text of /proc/net/tcp for a LISTEN socket on port.
func procNetListens(text string, port int) bool {
	for i, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if i == 0 || len(fields) < 4 || fields[3] != "0A" {
			continue
		}
		_, p, ok := strings.Cut(fields[1], ":")
		if !ok {
			continue
		}
		if n, err := strconv.ParseUint(p, 16, 32); err == nil && int(n) == port {
			return true
		}
	}
	return false
}

// dialReason is a value-free class of a failed connect.
func dialReason(err error) string {
	var ne net.Error
	switch {
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection refused"
	case errors.As(err, &ne) && ne.Timeout():
		return "timed out"
	case errors.Is(err, syscall.EHOSTUNREACH), errors.Is(err, syscall.ENETUNREACH):
		return "unreachable"
	case errors.Is(err, syscall.EACCES), errors.Is(err, syscall.EPERM):
		return "not permitted"
	}
	return "failed"
}

// leafNote says, when accessAs judged mode bits only, that the parents of the directory were not traversed.
func leafNote(leafOnly bool) string {
	if leafOnly {
		return " (mode bits of the directory only; its parents are not traversed as that user)"
	}
	return ""
}

// writable is canWriteDir for the unit's user.
func writable(u *unitContext, path string) bool {
	ok, _ := accessAs(u, path, true, canWriteDir)
	return ok
}

// serviceUIDOf is the uid the ownership rules compare against for a source: the unit's account, else fallback.
func serviceUIDOf(src *envSource, fallback int) int {
	if src != nil && src.unit != nil && src.unit.err == nil {
		return int(src.unit.uid)
	}
	return fallback
}

// reportListener probes the listen address. For a unit it first reads what systemd says: an active unit is never
// reported as "not running"; a failed connect names the unit's state, the class of the failure and, through the
// unit's own network namespace (/proc/<MainPID>/net/tcp), whether the process really listens on that port.
func reportListener(rep *report, addr string, d doctorDeps) {
	err := d.dial("tcp", addr, 2*time.Second)
	u := d.unit
	switch {
	case u == nil && err != nil:
		rep.warn("nothing is listening on %s yet (the service is not running)", addr)
	case u == nil:
		rep.ok("something is listening on %s", addr)
	case err == nil && u.active():
		pid := ""
		if u.svc.MainPID > 0 {
			pid = fmt.Sprintf(", MainPID %d", u.svc.MainPID)
		}
		rep.ok("listening on %s (unit active%s)", addr, pid)
	case err == nil:
		rep.ok("something is listening on %s (the unit is %s, so it is not necessarily this service)", addr, stateWord(u))
	case !u.active():
		rep.warn("the unit is %s: nothing is listening on %s", stateWord(u), addr)
	default:
		msg := fmt.Sprintf("the unit is active (MainPID %d) but a TCP connect to %s failed (%s)", u.svc.MainPID, addr, dialReason(err))
		port := 0
		if _, p, perr := net.SplitHostPort(addr); perr == nil {
			port, _ = strconv.Atoi(p)
		}
		listen := d.procListen
		if listen == nil {
			listen = pidListens
		}
		switch ok, lerr := listen(u.svc.MainPID, port); {
		case lerr != nil:
			rep.warn("%s; the process's own sockets could not be inspected (%v)", msg, lerr)
		case ok:
			rep.warn("%s; MainPID %d does listen on port %d in its own network namespace, so a different namespace, a firewall or a different bind address hides it from this process", msg, u.svc.MainPID, port)
		default:
			rep.warn("%s; MainPID %d has no listener on port %d: the configured server.listen is not the address the process bound", msg, u.svc.MainPID, port)
		}
	}
}

// reportListenerWithProcess is the ADR-032 S2 listener check: when the running process reports its bound listener over the
// admin socket (protocol 1), that report is the verdict. In remote mode the host's dial is then only labelled, because the
// Bridge's own firewall may drop host-originated connections (the live rc.4/rc.5 false alarm), and /proc/<MainPID> is
// corroboration. In local mode the dial stays the verdict (a dial also proves acceptance) and the report is added. Without
// a report (no socket, unreachable, a legacy server, not bound yet) the check is reportListener, unchanged.
func reportListenerWithProcess(rep *report, addr string, remote bool, rpt *admin.Report, d doctorDeps) {
	var l *admin.Listener
	if rpt != nil && rpt.Protocol >= 1 && rpt.Status.Listen != nil {
		l = renderedListener(*rpt.Status.Listen) // only the re-rendered address is printed (#986 A P2)
	}
	if l == nil {
		reportListener(rep, addr, d)
		return
	}
	tls := "no TLS"
	if l.TLS {
		tls = "TLS"
	}
	version := rpt.Version
	if !versionWord.MatchString(version) {
		version = "unknown version"
	}
	rep.ok("listener: the process reports bound %s (%s) over the admin socket (protocol %d, %s)", l.Bound, tls, rpt.Protocol, version)
	if want := boundPort(addr); want != 0 && want != boundPort(l.Bound) {
		// the config changed after the start: a dial to the configured port says nothing about this process (#986 A P3-4)
		rep.warn("listener: the process reports bound port %d but the config names port %d (the config changed after the start; run `cirak restart` to apply it)", boundPort(l.Bound), want)
		return
	}
	err := d.dial("tcp", addr, 2*time.Second)
	if !remote {
		if err != nil {
			// the process has just answered on its admin socket, so it is running: never "not running" (#986 A P3-3,
			// the same verdict as `status`)
			rep.warn("listener: the process reports bound %s (%s) but the dial to %s failed (%s): it is running and bound but does not accept connections there", l.Bound, tls, addr, dialReason(err))
			return
		}
		once := d
		once.dial = func(string, string, time.Duration) error { return nil } // the dial above answered: one dial, one verdict
		reportListener(rep, addr, once)
		return
	}
	if err == nil {
		rep.ok("listener: the host dial to %s answers", addr)
		return
	}
	note := fmt.Sprintf("listener: the host dial to %s failed (%s); in remote mode the host's path may be filtered, so the process report above is the verdict", addr, dialReason(err))
	u := d.unit
	if u == nil || u.svc.MainPID <= 0 {
		rep.ok("%s", note)
		return
	}
	port := 0
	if _, p, perr := net.SplitHostPort(l.Bound); perr == nil {
		port, _ = strconv.Atoi(p)
	}
	listen := d.procListen
	if listen == nil {
		listen = pidListens
	}
	switch ok, lerr := listen(u.svc.MainPID, port); {
	case lerr != nil:
		rep.ok("%s (MainPID %d's own sockets could not be inspected: %v)", note, u.svc.MainPID, lerr)
	case ok:
		rep.ok("%s (corroborated: MainPID %d listens on port %d in its own network namespace)", note, u.svc.MainPID, port)
	default:
		rep.warn("%s, but MainPID %d has no listener on port %d: the report and the process's sockets disagree", note, u.svc.MainPID, port)
	}
}

// versionWord is the shape of a version a socket peer may report; anything else is not printed.
var versionWord = regexp.MustCompile(`^[A-Za-z0-9._+-]{1,64}$`)

func stateWord(u *unitContext) string {
	if u.svc.Active == "" {
		return "in an unknown state"
	}
	return u.svc.Active
}

// procNetCap bounds one /proc/<pid>/net/tcp read (a host with very many sockets cannot make the doctor read without end).
const procNetCap = 4 << 20

// readCapped reads at most max bytes of a file.
func readCapped(path string, max int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, int64(max)))
}
