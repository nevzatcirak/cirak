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

	"github.com/nevzatcirak/cirak/internal/config"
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
	err      error // the account could not be resolved: only the doctor refuses on it; config import/check do not need the account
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

// newUnitContext resolves the account of the unit. A unit without User= keeps the doctor's own account. An account that
// cannot be resolved sets err (the doctor refuses on it), never a fall back to the doctor's own uid.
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
	if svc.User == "" {
		// no User=: the unit names no account to compare with, so the doctor's own is kept (what the doctor did
		// before); a system unit with no User= runs as root, and a doctor run as root says the same
		u.uid, u.gid = uint32(d.uid), uint32(os.Getegid())
	}
	if svc.User != "" {
		uid, gid, err := lookupUser(svc.User)
		if err != nil {
			u.err = fmt.Errorf("User=%s cannot be resolved on this host (%v), so ownership cannot be checked as the service user", svc.User, err)
			return u, nil
		}
		u.uid, u.gid = uid, gid
	}
	if svc.Group != "" {
		gid, err := lookupGroup(svc.Group)
		if err != nil {
			u.err = fmt.Errorf("Group=%s cannot be resolved on this host (%v)", svc.Group, err)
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

// describe is the one value-free line that says whom the checks are made as.
func (u *unitContext) describe() string {
	who := fmt.Sprintf("the account of this process (uid %d): the unit sets no User= (a system unit with none runs as root: run the doctor as root to check it as root)", u.uid)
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

// credentialSource resolves a path through the unit's directives. The returned source is the file systemd loads
// the credential from when kind is credFile.
func (u *unitContext) credentialSource(path string) (name, source string, kind credKind) {
	name, ok := u.credentialRef(path)
	if !ok {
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
		data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "net", f))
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

// discoveryCandidates is the order locateConfig tries when no config is named: the system file, then the XDG or
// per-user file. It is read-only and mirrors locateConfig so the doctor can say why a candidate was skipped.
func discoveryCandidates(flagPath string, env func(string) string, home func() (string, error)) (explicit string, candidates []string, homeErr error) {
	switch {
	case flagPath != "":
		return flagPath, nil, nil
	case env("CIRAK_CONFIG") != "":
		return env("CIRAK_CONFIG"), nil, nil
	}
	candidates = []string{systemConfigPath}
	if x := env("XDG_CONFIG_HOME"); x != "" {
		candidates = append(candidates, filepath.Join(x, "cirak", "config.json"))
	} else if h, err := home(); err == nil && h != "" {
		candidates = append(candidates, filepath.Join(h, ".config", "cirak", "config.json"))
	} else {
		homeErr = errors.New("the source sets no absolute HOME")
	}
	return "", candidates, homeErr
}

// configExists is config.Exists; a variable so a test can present a candidate the unit cannot see.
var configExists = config.Exists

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

// reportDiscovery says, value-free, which config candidates the unit's discovery would try and why one is not
// used (H6-FIX-1, #598: a per-user path under /home that the unit's sandbox hides). An explicit CIRAK_CONFIG or
// --config is not a discovery and prints nothing. It reads nothing but each candidate's existence.
func reportDiscovery(rep *report, f serveFlags, src *envSource) {
	explicit, candidates, homeErr := discoveryCandidates(f.config, src.getenv, src.home)
	if explicit != "" {
		return
	}
	fmt.Fprintln(rep.out, "config discovery (no CIRAK_CONFIG or --config):")
	for _, c := range candidates {
		ok, err := configExists(c)
		switch {
		case err != nil && (errors.Is(err, fs.ErrPermission) || errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM)):
			fmt.Fprintf(rep.out, "  candidate %s: skipped, permission denied (a ProtectHome= or ProtectSystem= sandbox hides it from the unit; set CIRAK_CONFIG)\n", c)
		case err != nil:
			fmt.Fprintf(rep.out, "  candidate %s: skipped, %v\n", c, unwrapErr(err))
		case ok:
			fmt.Fprintf(rep.out, "  candidate %s: found\n", c)
		default:
			fmt.Fprintf(rep.out, "  candidate %s: not present\n", c)
		}
	}
	if homeErr != nil {
		fmt.Fprintf(rep.out, "  per-user candidate: not tried (%v)\n", homeErr)
	}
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

func stateWord(u *unitContext) string {
	if u.svc.Active == "" {
		return "in an unknown state"
	}
	return u.svc.Active
}
