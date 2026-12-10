package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/nevzatcirak/cirak/internal/admin"
	"github.com/nevzatcirak/cirak/internal/release"
	"github.com/nevzatcirak/cirak/internal/version"
)

// ADR-032 S3 (item 2b, D54 Q1): `cirak upgrade` in the binary, signed by default. The command downloads the
// archive, checksums.txt and the Sigstore bundle, verifies the bundle over checksums.txt first (in-process, the
// trust root embedded), compares the archive's sha256 against its verified entry, refuses a downgrade without
// --allow-downgrade, checks the in-flight state through hello/status, replaces the binary atomically (O_EXCL temp
// + .old) and restarts and verifies the new version. The unauthenticated path is only the typed
// --insecure-checksum-only flag, printed, audited and refused under --yes. Every printed decision is also
// appended to a 0600 audit log under the caller's state directory.

type upgradeFlags struct {
	version        string
	allowDowngrade bool
	check          bool
	dryRun         bool
	force          bool
	yes            bool
	insecure       bool
	fromDir        string
}

func parseUpgradeFlags(args []string, stderr io.Writer) (upgradeFlags, error) {
	var f upgradeFlags
	fs := flag.NewFlagSet("upgrade", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&f.version, "version", "", "install this release (default: the latest)")
	fs.BoolVar(&f.allowDowngrade, "allow-downgrade", false, "install an older release than the running one")
	fs.BoolVar(&f.check, "check", false, "print the current and latest version only; download and write nothing")
	fs.BoolVar(&f.dryRun, "dry-run", false, "print the plan and stop before the download")
	fs.BoolVar(&f.force, "force", false, "continue although the in-flight state is unknown")
	fs.BoolVar(&f.yes, "yes", false, "do not ask for confirmation")
	fs.BoolVar(&f.insecure, "insecure-checksum-only", false, "verify by sha256 only, without the signature (printed and audited; refused under --yes)")
	fs.StringVar(&f.fromDir, "from-dir", "", "install from a directory holding the archive, checksums.txt and the bundle (no request is made)")
	fs.Usage = func() {
		fmt.Fprint(stderr, "usage: cirak upgrade [--version vX.Y.Z] [--allow-downgrade] [--check] [--dry-run] [--force] [--yes] [--insecure-checksum-only] [--from-dir DIR]\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return f, err
	}
	if fs.NArg() != 0 {
		return f, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if f.version != "" {
		if err := validateTarget(f.version); err != nil {
			return f, err
		}
	}
	return f, nil
}

// targetPattern is install.sh's rule: v then a digit, and only the closed character set after.
var targetPattern = regexp.MustCompile(`^v[0-9][0-9A-Za-z.+v-]*$`)

func validateTarget(v string) error {
	if !targetPattern.MatchString(v) {
		return fmt.Errorf("--version must look like v0.1.0 and hold only [0-9A-Za-z.+v-], got: %s", v)
	}
	return nil
}

// tagFromIdentity extracts the tag from a verified certificate identity: the identity is
// https://github.com/nevzatcirak/cirak/.github/workflows/release.yml@refs/tags/vX.Y.Z.
func tagFromIdentity(identity string) string {
	i := strings.LastIndex(identity, "refs/tags/")
	if i < 0 {
		return ""
	}
	return identity[i+len("refs/tags/"):]
}

// semVer is a parsed v-prefixed version, comparable for the monotonic (downgrade) rule.
type semVer struct {
	major, minor, patch int
	pre                 string
	ok                  bool
}

func parseSemVer(v string) semVer {
	s := strings.TrimPrefix(v, "v")
	pre := ""
	if i := strings.IndexByte(s, '-'); i >= 0 {
		pre = s[i+1:]
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return semVer{}
	}
	var nums [3]int
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return semVer{}
		}
		nums[i] = n
	}
	return semVer{major: nums[0], minor: nums[1], patch: nums[2], pre: pre, ok: true}
}

// compareVersions returns -1, 0, 1 for a<b, a==b, a>b, and 0 when either side is not a
// vX.Y.Z[-pre] version (not comparable: no refusal is derived from it).
func compareVersions(a, b string) int {
	pa, pb := parseSemVer(a), parseSemVer(b)
	if !pa.ok || !pb.ok {
		return 0
	}
	for _, c := range []int{pa.major - pb.major, pa.minor - pb.minor, pa.patch - pb.patch} {
		switch {
		case c < 0:
			return -1
		case c > 0:
			return 1
		}
	}
	// a prerelease is older than the same release without one.
	switch {
	case pa.pre == "" && pb.pre != "":
		return 1
	case pa.pre != "" && pb.pre == "":
		return -1
	case pa.pre < pb.pre:
		return -1
	case pa.pre > pb.pre:
		return 1
	}
	return 0
}

func isOlder(target, current string) bool { return compareVersions(target, current) < 0 }

// checksumsEntry returns the sha256 hex of name from a checksums.txt, or "" when it is absent.
func checksumsEntry(checksums []byte, name string) string {
	for _, line := range strings.Split(string(checksums), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || fields[1] != name {
			continue
		}
		if len(fields[0]) == 64 {
			return fields[0]
		}
	}
	return ""
}

// archiveName is the release archive of one platform.
func archiveName(goos, goarch string) string {
	return fmt.Sprintf(release.ArchiveName, goos, goarch)
}

// releaseURL is the fixed https download URL of one release file. tag is "" for the latest layout.
func releaseURL(base, tag, name string) string {
	if tag == "" {
		return base + "/latest/download/" + name
	}
	return base + "/download/" + tag + "/" + name
}

// upgradeDeps is the dependency surface of runUpgrade; tests replace every one of them.
type upgradeDeps struct {
	goos, goarch string
	uid          int
	getenv       func(string) string
	home         func() (string, error)
	executable   func() (string, error)
	version      func() string
	stdin        io.Reader
	stdout       io.Writer
	stderr       io.Writer
	isTTY        bool
	now          func() time.Time
	// fetch downloads one release file over https (base is the fixed release base, tag "" = latest).
	fetch func(ctx context.Context, base, tag, name string) ([]byte, error)
	// adminSocket resolves the writer's admin socket path ("" = none configured).
	adminSocket func() string
	// probe is the hello/status sequence of the in-flight and version check.
	probe func(ctx context.Context, socket string) (admin.Report, error)
	// verify checks a Sigstore bundle over checksums.txt; nil means the embedded-trust-root default.
	verify func(bundle, checksums []byte) (*release.Verified, error)
	// stop and start control the running service around the replacement.
	stop  func(ctx context.Context) error
	start func(ctx context.Context) error
	// pollTimeout bounds the post-start wait for the new version; sleep is the poll interval.
	pollTimeout time.Duration
	sleep       func(time.Duration)
	rand        io.Reader
}

// auditLog is the 0600 append-only upgrade decision log (ADR-032 item 2 step 8).
type auditLog struct {
	path string
	f    *os.File
}

// openAuditLog opens <stateHome>/cirak/upgrade-audit.log (directory 0700, file 0600,
// O_APPEND|O_NOFOLLOW). A failure refuses the upgrade before any replacement.
func openAuditLog(stateHome string) (*auditLog, error) {
	dir := filepath.Join(stateHome, "cirak")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("cannot create the audit directory %s: %w", dir, err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, fmt.Errorf("cannot secure the audit directory %s: %w", dir, err)
	}
	path := filepath.Join(dir, "upgrade-audit.log")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, fmt.Errorf("cannot open the upgrade audit log %s: %w", path, err)
	}
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return nil, fmt.Errorf("cannot secure the upgrade audit log %s: %w", path, err)
	}
	return &auditLog{path: path, f: f}, nil
}

func (a *auditLog) line(tag, decision string) error {
	_, err := fmt.Fprintf(a.f, "%s %s\n", tag, decision)
	return err
}

func (a *auditLog) close() error { return a.f.Close() }

// stateHome resolves the caller's state home: $XDG_STATE_HOME or ~/.local/state.
func stateHome(getenv func(string) string, home func() (string, error)) (string, error) {
	if s := getenv("XDG_STATE_HOME"); s != "" {
		return s, nil
	}
	h, err := home()
	if err != nil {
		return "", err
	}
	return filepath.Join(h, ".local", "state"), nil
}

// positiveLine is the one positive line per check (the install finding #117 comment 7394085831): the same
// wording in install.sh and cirak upgrade.
func positiveLine() string {
	return fmt.Sprintf("verified: sha256 ok; cosign bundle ok (identity %s, issuer %s)", release.IdentityPattern, release.Issuer)
}

// runUpgrade is the upgrade entry point. Exit codes: 0 success, 1 refusal or failure, 2 usage error.
func runUpgrade(args []string, d upgradeDeps) int {
	f, err := parseUpgradeFlags(args, d.stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		fmt.Fprintln(d.stderr, "upgrade:", err)
		return 2
	}
	u := &upgrader{d: d, f: f}
	if err := u.run(); err != nil {
		fmt.Fprintln(d.stderr, "upgrade:", err)
		return 1
	}
	return 0
}

type upgrader struct {
	d upgradeDeps
	f upgradeFlags
	// audit is the decision log, opened before any decision is printed (nil for --check/--dry-run).
	audit *auditLog
}

// decide prints a decision to stderr and appends it to the audit log. The audit log carries a tag and the
// decision only, never a token or a value that is not already printed.
func (u *upgrader) decide(tag, decision string) {
	fmt.Fprintln(u.d.stderr, decision)
	if u.audit != nil {
		_ = u.audit.line(tag, decision)
	}
}

func (u *upgrader) run() error {
	if u.d.now == nil {
		u.d.now = time.Now
	}
	cur := u.d.version()
	target := u.f.version
	if target == "" {
		target = "latest"
	}
	if u.f.check {
		fmt.Fprintf(u.d.stdout, "current: %s\n", cur)
		fmt.Fprintf(u.d.stdout, "latest: %s\n", target)
		return nil
	}
	if u.f.dryRun {
		u.printPlan(cur, target)
		return nil
	}

	// The audit log is opened before the first printed decision, so every decision is recorded; a failure
	// to open it refuses the upgrade before anything is replaced (step 8). --dry-run and --check write nothing.
	sh, err := stateHome(u.d.getenv, u.d.home)
	if err != nil {
		return fmt.Errorf("cannot resolve the state directory: %w", err)
	}
	u.audit, err = openAuditLog(sh)
	if err != nil {
		return err
	}
	defer u.audit.close()

	// Step 1: the monotonic rule, for an explicit target before the download.
	if u.f.version != "" && isOlder(u.f.version, cur) {
		if !u.f.allowDowngrade {
			u.decide("downgrade", fmt.Sprintf("downgrade refused: %s is older than the running %s (pass --allow-downgrade to accept)", u.f.version, cur))
			return u.fallback(u.f.version)
		}
		u.decide("downgrade", fmt.Sprintf("downgrade accepted --allow-downgrade: %s -> %s", cur, u.f.version))
	}

	// Step 2: fetch and verify. The signature is the default; the unauthenticated path is only the typed flag.
	archive, _, _, verifiedTag, err := u.fetchAndVerify()
	if err != nil {
		return err
	}
	targetVersion := u.f.version
	if targetVersion == "" {
		// latest: the exact target is learned from the verified bundle identity (refs/tags/vX.Y.Z).
		targetVersion = verifiedTag
	}
	if u.f.version == "" && targetVersion != "" && isOlder(targetVersion, cur) {
		if !u.f.allowDowngrade {
			u.decide("downgrade", fmt.Sprintf("downgrade refused: %s is older than the running %s (pass --allow-downgrade to accept)", targetVersion, cur))
			return u.fallback(targetVersion)
		}
		u.decide("downgrade", fmt.Sprintf("downgrade accepted --allow-downgrade: %s -> %s", cur, targetVersion))
	}

	// Step 3: extract the single cirak member safely.
	binary, err := release.Extract(archive)
	if err != nil {
		return err
	}

	// Already installed: the positive line was printed during verification; nothing is replaced.
	if targetVersion != "" && compareVersions(targetVersion, cur) == 0 {
		fmt.Fprintf(u.d.stdout, "%s is already installed\n", cur)
		return nil
	}

	// Step 4: the executable to replace (symlink-resolved target), its directory chain and ownership.
	targetPath, err := resolveExecutable(u.d.executable)
	if err != nil {
		return err
	}
	if cmd := packageManager(targetPath, u.d.goos); cmd != "" {
		fmt.Fprintf(u.d.stderr, "cirak at %s is installed by a package manager; do not overwrite it. Run: %s (then cirak restart)\n", targetPath, cmd)
		return u.fallback(targetVersion)
	}
	if err := checkBinaryDir(targetPath); err != nil {
		return err
	}
	if !binaryWritable(targetPath) {
		fmt.Fprintf(u.d.stderr, "cirak at %s is not writable; install the new version with: install.sh --system --version %s (never sudo)\n", targetPath, valueOrVersion(targetVersion))
		return u.fallback(targetVersion)
	}

	// Step 5: in-flight (hello -> status -> unknown) and the [y/N] answer.
	if err := u.guard(); err != nil {
		return err
	}

	// Step 6: stop, replace, start, and verify the new version answers.
	if err := u.d.stop(context.Background()); err != nil {
		return fmt.Errorf("stop: %w", err)
	}
	oldPath, err := replaceBinary(targetPath, binary, u.d.rand)
	if err != nil {
		return err
	}
	if err := u.d.start(context.Background()); err != nil {
		// start failed: restore the previous binary and start it again.
		u.decide("rollback", fmt.Sprintf("rollback: restored %s", oldPath))
		_ = restoreBinary(targetPath, oldPath)
		_ = u.d.start(context.Background())
		return fmt.Errorf("start: %w; the previous binary was restored", err)
	}
	if err := u.awaitVersion(targetVersion, cur); err != nil {
		u.decide("rollback", fmt.Sprintf("rollback: restored %s", oldPath))
		_ = restoreBinary(targetPath, oldPath)
		_ = u.d.start(context.Background())
		return err
	}
	fmt.Fprintf(u.d.stdout, "upgraded to %s (replaced %s)\n", valueOrVersion(targetVersion), cur)
	return nil
}

func (u *upgrader) printPlan(cur, target string) {
	fmt.Fprintln(u.d.stdout, "plan:")
	fmt.Fprintf(u.d.stdout, "  current      %s\n", cur)
	fmt.Fprintf(u.d.stdout, "  target       %s\n", target)
	fmt.Fprintf(u.d.stdout, "  from         %s (https only)\n", release.DefaultBase)
	fmt.Fprintln(u.d.stdout, "  verify       sha256 of the archive against checksums.txt; cosign bundle over checksums.txt")
	fmt.Fprintln(u.d.stdout, "  nothing was downloaded, written or run")
}

// fallback is the step-7 text every failure ends with: the manual path, never "unknown, try again".
func (u *upgrader) fallback(target string) error {
	v := valueOrVersion(target)
	return fmt.Errorf("install manually: install.sh --version %s (then cirak restart)", v)
}

func valueOrVersion(target string) string {
	if target == "" || target == "latest" {
		return "vX.Y.Z"
	}
	return target
}

// fetchAndVerify downloads (or reads from --from-dir) the archive, checksums and bundle, then verifies the
// bundle over checksums.txt first and the archive sha256 against its verified entry. It returns the verified
// tag ("" for an explicit --version) and prints the positive verification line.
func (u *upgrader) fetchAndVerify() (archive, checksums, bundle []byte, tag string, err error) {
	base := release.DefaultBase
	versionTag := u.f.version
	name := archiveName(u.d.goos, u.d.goarch)
	get := func(name string) ([]byte, error) {
		if u.f.fromDir != "" {
			data, rerr := os.ReadFile(filepath.Join(u.f.fromDir, name))
			if rerr != nil {
				return nil, fmt.Errorf("--from-dir: cannot read %s: %w", name, rerr)
			}
			return data, nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		return u.d.fetch(ctx, base, versionTag, name)
	}

	archive, err = get(name)
	if err != nil {
		return nil, nil, nil, "", fmt.Errorf("cannot get %s: %w", name, err)
	}
	checksums, err = get(release.ChecksumsName)
	if err != nil {
		return nil, nil, nil, "", fmt.Errorf("cannot get %s: %w", release.ChecksumsName, err)
	}
	bundle, berr := get(release.BundleName)
	haveBundle := berr == nil

	if u.f.insecure {
		if u.f.yes {
			u.decide("insecure-checksum-only", "insecure-checksum-only refused under --yes")
			return nil, nil, nil, "", u.fallback(versionTag)
		}
		u.decide("insecure-checksum-only", "insecure-checksum-only: signature verification skipped (sha256 only)")
	} else {
		if !haveBundle {
			return nil, nil, nil, "", fmt.Errorf("the release has no signature bundle (%s); refuse to install an unsigned archive (pass --insecure-checksum-only to accept sha256 only): %s", release.BundleName, u.fallback(versionTag).Error())
		}
		verified, verr := u.verifyBundle(bundle, checksums)
		if verr != nil {
			return nil, nil, nil, "", fmt.Errorf("signature verification failed: %w", verr)
		}
		fmt.Fprintln(u.d.stdout, positiveLine())
		tag = tagFromIdentity(verified.Identity)
	}

	// The archive is hashed only against the (verified) checksums.txt entry.
	want := checksumsEntry(checksums, name)
	if want == "" {
		return nil, nil, nil, "", fmt.Errorf("%s does not list %s", release.ChecksumsName, name)
	}
	got := sha256Hex(archive)
	if got != want {
		return nil, nil, nil, "", fmt.Errorf("checksum mismatch for %s (checksums.txt says %s, the file is %s)", name, want, got)
	}
	if u.f.insecure {
		fmt.Fprintf(u.d.stdout, "verified: sha256 ok\n")
	}
	return archive, checksums, bundle, tag, nil
}

// verifyBundle checks the bundle with the injected verifier, or the embedded-trust-root default.
func (u *upgrader) verifyBundle(bundle, checksums []byte) (*release.Verified, error) {
	if u.d.verify != nil {
		return u.d.verify(bundle, checksums)
	}
	return release.Verify(bundle, checksums, release.VerifyOptions{})
}

// resolveExecutable resolves the running binary through EvalSymlinks: the target is replaced and the symlink kept.
func resolveExecutable(executable func() (string, error)) (string, error) {
	exe, err := executable()
	if err != nil {
		return "", err
	}
	target, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return "", fmt.Errorf("cannot resolve the running binary %s: %w", exe, err)
	}
	return target, nil
}

// packageManager returns the manager's upgrade command when the resolved binary is owned by a package manager,
// or "" when cirak may replace it. It never runs or searches a PATH.
func packageManager(target, goos string) string {
	if strings.Contains(target, "/Cellar/") || strings.HasPrefix(target, "/opt/homebrew/") || strings.HasPrefix(target, "/usr/local/opt/") || strings.HasPrefix(target, "/usr/local/Cellar/") {
		return "brew upgrade cirak"
	}
	if goos == "linux" && (target == "/usr/bin/cirak" || target == "/usr/local/bin/cirak") {
		return "apt upgrade cirak or dnf upgrade cirak"
	}
	return ""
}

// checkBinaryDir applies the section-4 chain check to the directory the binary lives in before any write.
func checkBinaryDir(target string) error {
	dir := filepath.Dir(target)
	if info, err := os.Lstat(dir); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s is a symbolic link; refusing to write there", dir)
	}
	return checkTargetDir(dir)
}

// binaryWritable reports whether the binary can be replaced by this user (a non-writable system binary prints
// the system-install command, never sudo).
func binaryWritable(path string) bool {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return false
	}
	f.Close()
	return true
}

// replaceBinary writes newBytes to a fresh O_EXCL temporary file in the target's directory and renames it over
// the target, keeping a hard-linked .old backup. The temp and the .old are created O_EXCL; a symlink named .old
// is refused.
func replaceBinary(target string, newBytes []byte, rand io.Reader) (oldPath string, err error) {
	dir := filepath.Dir(target)
	if rand == nil {
		rand = cryptoReader{}
	}
	var nonce [8]byte
	if _, err := io.ReadFull(rand, nonce[:]); err != nil {
		return "", errors.New("no randomness for a temporary file name")
	}
	tmp := filepath.Join(dir, fmt.Sprintf(".cirak.new-%x", nonce))
	fd, err := syscall.Open(tmp, syscall.O_WRONLY|syscall.O_CREAT|syscall.O_EXCL|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0o755)
	if err != nil {
		return "", fmt.Errorf("cannot create the temporary binary: %w", err)
	}
	f := os.NewFile(uintptr(fd), tmp)
	if _, err := f.Write(newBytes); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return "", fmt.Errorf("cannot write the temporary binary: %w", err)
	}
	if err := f.Chmod(0o755); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return "", fmt.Errorf("cannot set the binary mode: %w", err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return "", fmt.Errorf("cannot sync the temporary binary: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("cannot close the temporary binary: %w", err)
	}

	oldPath = target + ".old"
	if fi, err := os.Lstat(oldPath); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			_ = os.Remove(tmp)
			return "", fmt.Errorf("refusing to follow %s (a symbolic link)", oldPath)
		}
		if err := os.Remove(oldPath); err != nil {
			_ = os.Remove(tmp)
			return "", fmt.Errorf("cannot remove the previous backup %s: %w", oldPath, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("cannot inspect %s: %w", oldPath, err)
	}
	// The .old is a hard link to the current binary (created O_EXCL by Link); the temp then replaces the target.
	if err := os.Link(target, oldPath); err != nil {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("cannot back up the current binary to %s: %w", oldPath, err)
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("cannot replace %s: %w", target, err)
	}
	return oldPath, nil
}

// restoreBinary moves the .old backup back over the target (rollback keeps the previous binary).
func restoreBinary(target, oldPath string) error {
	if _, err := os.Stat(oldPath); err != nil {
		return err
	}
	return os.Rename(oldPath, target)
}

// guard is the in-flight check of step 4: hello -> status -> unknown. Unknown requires --force or an
// interactive [y/N] (default No), and is never treated as zero.
func (u *upgrader) guard() error {
	if u.f.force {
		u.decide("force", "force: continuing although the in-flight state is unknown")
		return nil
	}
	socket := u.d.adminSocket()
	if socket == "" {
		return u.unknownInflight()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	report, err := u.d.probe(ctx, socket)
	if err != nil {
		return u.unknownInflight()
	}
	if report.Status.InFlight > 0 {
		return fmt.Errorf("%d execution(s) in flight; use --force to stop anyway", report.Status.InFlight)
	}
	return nil
}

func (u *upgrader) unknownInflight() error {
	if !u.d.isTTY {
		return errors.New("cannot determine whether an execution is in flight; use --force")
	}
	fmt.Fprint(u.d.stdout, "cannot determine whether an execution is in flight; continue? [y/N] ")
	line, err := bufioLine(u.d.stdin)
	if err != nil {
		return err
	}
	answer := strings.ToLower(strings.TrimSpace(line))
	ok := answer == "y" || answer == "yes"
	u.decide("in-flight", fmt.Sprintf("in-flight unknown: answer %q", strings.TrimSpace(line)))
	if !ok {
		return errors.New("refused: the in-flight state is unknown")
	}
	return nil
}

// awaitVersion polls the admin socket until the new version answers (bounded by pollTimeout).
func (u *upgrader) awaitVersion(target, cur string) error {
	socket := u.d.adminSocket()
	if socket == "" {
		return nil // nothing to poll: a foreground install has no admin socket
	}
	timeout := u.d.pollTimeout
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	sleep := u.d.sleep
	if sleep == nil {
		sleep = func(d time.Duration) { time.Sleep(d) }
	}
	deadline := time.Now().Add(timeout)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		report, err := u.d.probe(ctx, socket)
		cancel()
		if err == nil && report.Version != "" && report.Version != cur {
			if target == "" || target == "latest" || compareVersions(report.Version, target) == 0 {
				return nil
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the new version did not answer (the old version %s was restored)", cur)
		}
		sleep(500 * time.Millisecond)
	}
}

// cryptoReader reads from crypto/rand.Reader (the replaceBinary default).
type cryptoReader struct{}

func (cryptoReader) Read(p []byte) (int, error) { return rand.Read(p) }

// bufioLine reads one line from r.
func bufioLine(r io.Reader) (string, error) {
	line, err := bufio.NewReader(r).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return line, nil
}

// sha256Hex is the sha256 of data as 64 hex characters.
func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// productionUpgradeDeps wires the process for the upgrade command.
func productionUpgradeDeps(getenv func(string) string) upgradeDeps {
	sd := productionServiceDeps(getenv)
	d := upgradeDeps{
		goos: runtime.GOOS, goarch: runtime.GOARCH, uid: os.Geteuid(), getenv: getenv,
		home: os.UserHomeDir, executable: os.Executable, version: version.Version,
		stdin: os.Stdin, stdout: os.Stdout, stderr: os.Stderr,
		isTTY: stdinIsTerminalPortable(), now: time.Now,
		fetch: httpsFetch, probe: admin.Probe,
		verify: func(bundle, checksums []byte) (*release.Verified, error) {
			return release.Verify(bundle, checksums, release.VerifyOptions{})
		},
	}
	var svc *service
	var svcErr error
	load := func() (*service, error) {
		if svc == nil && svcErr == nil {
			cfg, err := sd.load(serveFlags{})
			if err != nil {
				svcErr = err
			} else {
				svc = &service{d: sd, cfg: cfg}
			}
		}
		return svc, svcErr
	}
	d.adminSocket = func() string {
		s, err := load()
		if err != nil {
			return ""
		}
		return s.cfg.AdminSocket
	}
	d.stop = func(ctx context.Context) error {
		s, err := load()
		if err != nil {
			return err
		}
		return s.stop(ctx, true) // the upgrade guard already ran (hello -> status -> unknown)
	}
	d.start = func(ctx context.Context) error {
		s, err := load()
		if err != nil {
			return err
		}
		return s.start(ctx)
	}
	return d
}
