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
	"os/user"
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
	"golang.org/x/sys/unix"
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
	allowRoot      bool
	// channel is stable (the latest release, as always) or rc (the newest published and verified rc, task #1308, D85 item 1); ifIdle makes the run skip, never force, when anything is in flight.
	channel string
	ifIdle  bool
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
	fs.StringVar(&f.channel, "channel", "stable", "stable (the latest release) or rc (the newest published rc, verified like any release)")
	fs.BoolVar(&f.ifIdle, "if-idle", false, "install only when nothing is in flight and no guard is held; otherwise skip (exit 0), never force (the opt-in auto-update runs this)")
	fs.BoolVar(&f.allowRoot, "allow-root", false, "run as root although the service belongs to another user (root then upgrades root's own binary and unit)")
	fs.StringVar(&f.fromDir, "from-dir", "", "test and offline path: read the archive, checksums.txt and the bundle from DIR instead of the release URL (no request is made; the signature is still verified)")
	fs.Usage = func() {
		fmt.Fprint(stderr, "usage: cirak upgrade [--version vX.Y.Z] [--allow-downgrade] [--check] [--dry-run] [--force] [--yes] [--insecure-checksum-only] [--allow-root] [--channel stable|rc] [--if-idle] [--from-dir DIR]\n")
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
	if f.channel != "stable" && f.channel != "rc" {
		return f, fmt.Errorf("--channel must be stable or rc, got %q", f.channel)
	}
	if f.channel == "rc" && f.version != "" {
		return f, errors.New("--channel rc resolves the tag itself: it cannot be combined with --version")
	}
	if f.channel == "rc" && f.insecure {
		return f, errors.New("--channel rc needs the signature: it cannot be combined with --insecure-checksum-only")
	}
	if f.ifIdle && f.force {
		return f, errors.New("--if-idle never forces: it cannot be combined with --force")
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
	// a prerelease is older than the same release without one; two prereleases follow semver precedence.
	switch {
	case pa.pre == "" && pb.pre != "":
		return 1
	case pa.pre != "" && pb.pre == "":
		return -1
	}
	return comparePrerelease(pa.pre, pb.pre)
}

// comparePrerelease is semver 2.0.0 section 11: dot-separated identifiers compared left to right, numeric ones numerically and
// below alphanumeric ones, alphanumeric ones by ASCII order, and a shorter list first when all shared ones are equal
// (so rc.10 is newer than rc.9).
func comparePrerelease(a, b string) int {
	if a == b {
		return 0
	}
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(as) && i < len(bs); i++ {
		x, y := as[i], bs[i]
		xn, xerr := strconv.ParseUint(x, 10, 64)
		yn, yerr := strconv.ParseUint(y, 10, 64)
		switch {
		case xerr == nil && yerr == nil:
			if xn != yn {
				if xn < yn {
					return -1
				}
				return 1
			}
		case xerr == nil:
			return -1
		case yerr == nil:
			return 1
		case x != y:
			if x < y {
				return -1
			}
			return 1
		}
	}
	switch {
	case len(as) < len(bs):
		return -1
	case len(as) > len(bs):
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
	// replace writes the new binary over the target and keeps the .old backup (nil: replaceBinary); a test injects a failure.
	replace func(target string, newBytes []byte, rand io.Reader) (oldPath string, err error)
	// restartUnits restarts the other cirak user units that run the replaced binary (the console gate, task #1099); nil: none are looked at
	restartUnits func(ctx context.Context) ([]string, error)
	// serviceOwner is the owner of the configured service (the uid and name of the user that owns the configuration file in use); ok is false when none is known (task #1276).
	serviceOwner func() (uid int, name string, ok bool)
	// newConfigCheck runs the NEW program's `config check` before the swap (SETTINGS-S1, D202 DQ-SETTINGS-4): refused means the upgrade stays on the old one. nil asks nothing (the tests).
	newConfigCheck func(ctx context.Context, binary []byte) configAnswer
	// releases lists the published releases for --channel rc (nil: the fixed GitHub releases API, no token; task #1308).
	releases func(ctx context.Context) ([]releaseInfo, error)
}

// restartUnitsTimeout bounds the restart of the other units at the end of an upgrade: a stuck user bus must not hang it.
const restartUnitsTimeout = 60 * time.Second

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
	if d.getenv != nil && d.getenv("CIRAK_IN_CONTAINER") == "1" { // the image sets it (DOCKER-4, ADR-038 A17 7): the binary of a read-only image is not replaced from inside
		fmt.Fprint(d.stderr, upgradeInContainerText)
		return 1
	}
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
		var sk *skippedError
		if errors.As(err, &sk) {
			// --if-idle: not now is not a failure (a timer must not report it as one); it is said on stdout and was audited
			fmt.Fprintln(d.stdout, sk.Error())
			return 0
		}
		fmt.Fprintln(d.stderr, "upgrade:", err)
		return 1
	}
	return 0
}

// skippedError is the outcome of --if-idle when the Bridge is busy or its state is unknown: nothing was downloaded or changed.
type skippedError struct{ reason string }

func (e *skippedError) Error() string { return "skipped: " + e.reason }

type upgrader struct {
	d upgradeDeps
	f upgradeFlags
	// audit is the decision log, opened before any decision is printed (nil for --check/--dry-run).
	audit *auditLog
	// auditErr is the first failed audit write: an upgrade whose decisions cannot be recorded stops before the service is
	// touched (#1056 P3-12).
	auditErr error
}

// decide prints a decision to stderr and appends it to the audit log. The audit log carries a tag and the
// decision only, never a token or a value that is not already printed.
func (u *upgrader) decide(tag, decision string) {
	fmt.Fprintln(u.d.stderr, decision)
	if u.audit != nil {
		if err := u.audit.line(tag, decision); err != nil && u.auditErr == nil {
			u.auditErr = err
		}
	}
}

// auditHealthy reports a failed audit write; checked before the service is stopped.
func (u *upgrader) auditHealthy() error {
	if u.auditErr != nil {
		return fmt.Errorf("cannot write the upgrade audit log: %w", u.auditErr)
	}
	return nil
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
		return u.checkLatest(cur)
	}
	if u.f.dryRun {
		u.printPlan(cur, target)
		return nil
	}

	// Task #1276: the one unusual run that is not read-only. As root, or as a user other than the service's owner, the upgrade would replace that user's own binary and
	// start that user's own unit (seen live: root's stale cirak.service). Refused before anything is written; --check and --dry-run above stay available.
	if err := upgradeUserGuard(u.d.uid, u.f.allowRoot, u.d.serviceOwner); err != nil {
		return err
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

	// Task #1308 (D85 item 1): --if-idle looks first, before anything is downloaded; it skips, it never forces and never asks.
	if u.f.ifIdle {
		if err := u.idleCheck(); err != nil {
			return err
		}
	}
	// --channel rc: the newest published rc becomes the explicit target of the ordinary verified path, so the signature must name exactly that tag.
	if u.f.channel == "rc" {
		tag, err := u.resolveRC()
		if err != nil {
			return err
		}
		u.decide("channel", fmt.Sprintf("channel rc: the newest published rc is %s (the running version is %s)", tag, cur))
		if parseSemVer(cur).ok && compareVersions(tag, cur) <= 0 {
			fmt.Fprintf(u.d.stdout, "up to date on channel rc: current %s, newest rc %s\n", cur, tag)
			return nil
		}
		u.f.version = tag
	}

	// The unauthenticated path has no verified tag: it needs an explicit --version, so the monotonic rule and the post-start
	// check always have a target (#1056 P3-13).
	if u.f.insecure && u.f.version == "" {
		u.decide("insecure-checksum-only", "insecure-checksum-only refused without --version: the target cannot be known unsigned")
		return u.fallback("")
	}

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
	if !u.f.insecure {
		// The verified certificate names the tag the release workflow signed. An explicit --version must be exactly that tag
		// (an older signed set served under download/<version>/ is refused before anything is stopped, #1056 P2-4); latest
		// learns its target from it.
		if verifiedTag == "" {
			u.decide("tag-mismatch", "refused: the verified identity names no release tag")
			return u.fallback(u.f.version)
		}
		if !parseSemVer(verifiedTag).ok {
			// a tag that is no vX.Y.Z[-pre] compares equal to anything, which would silence the downgrade rule (#1075 N3)
			u.decide("tag-mismatch", fmt.Sprintf("refused: the verified tag %s is not a release version", verifiedTag))
			return u.fallback(u.f.version)
		}
		if u.f.version != "" && verifiedTag != u.f.version {
			u.decide("tag-mismatch", fmt.Sprintf("refused: the release served for %s is signed as %s", u.f.version, verifiedTag))
			return u.fallback(u.f.version)
		}
		targetVersion = verifiedTag
	}
	if u.f.version == "" && isOlder(targetVersion, cur) {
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
	if !binaryWritable(targetPath) {
		fmt.Fprintf(u.d.stderr, "cirak at %s is not writable; install the new version with: install.sh --system --version %s (never sudo)\n", targetPath, valueOrVersion(targetVersion))
		return u.fallback(targetVersion)
	}
	if err := checkBinaryDir(targetPath); err != nil {
		return err
	}

	// Step 5: in-flight (hello -> status -> unknown) and the [y/N] answer.
	if err := u.guard(); err != nil {
		return err
	}
	if err := u.auditHealthy(); err != nil {
		return err
	}

	// Step 5b (SETTINGS-S1, D202 DQ-SETTINGS-4): the new program is asked whether it accepts this configuration, before anything is stopped. A refusal keeps the old one running, with the reason.
	if err := u.askNewConfig(binary, cur, targetVersion); err != nil {
		return err
	}

	// Step 6: stop, replace, start, and verify the new version answers.
	if err := u.d.stop(context.Background()); err != nil {
		return fmt.Errorf("stop: %w", err)
	}
	replace := u.d.replace
	if replace == nil {
		replace = replaceBinary
	}
	oldPath, err := replace(targetPath, binary, u.d.rand)
	if err != nil {
		return u.restartAfterFailedReplace(cur, err)
	}
	if err := u.d.start(context.Background()); err != nil {
		return u.rollback(targetPath, oldPath, fmt.Errorf("start: %w", err))
	}
	confirmed, err := u.awaitVersion(targetVersion, cur)
	if err != nil {
		return u.rollback(targetPath, oldPath, err)
	}
	if !confirmed {
		fmt.Fprintf(u.d.stdout, "upgraded to %s (replaced %s; not confirmed: no admin socket)\n", valueOrVersion(targetVersion), cur)
	} else {
		fmt.Fprintf(u.d.stdout, "upgraded to %s (replaced %s)\n", valueOrVersion(targetVersion), cur)
	}
	// the other user units that ran the replaced binary keep running it until they are restarted; the upgrade itself is done and stays
	if u.d.restartUnits != nil {
		rctx, cancel := context.WithTimeout(context.Background(), restartUnitsTimeout)
		_, err := u.d.restartUnits(rctx)
		cancel()
		if err != nil {
			u.decide("units-restart", "a cirak user unit could not be restarted: "+err.Error())
			return err
		}
	}
	return nil
}

// configAnswer is what the new program's `config check` said: refused (exit 2) with its REFUSED lines, or fine, or that it could not be asked (it did not run).
type configAnswer struct {
	Refused bool
	Lines   []string
	Err     error
}

// configAnswerOf reads the exit code of `config check` (0 clean, 1 warnings, 2 refused) and its output: only the REFUSED lines are kept, and they carry keys and closed reasons, never a value.
func configAnswerOf(code int, out string) configAnswer {
	switch code {
	case 0, 1:
		return configAnswer{}
	case 2:
		a := configAnswer{Refused: true}
		for _, l := range strings.Split(out, "\n") {
			if strings.HasPrefix(l, "REFUSED") {
				a.Lines = append(a.Lines, l)
			}
		}
		return a
	}
	return configAnswer{Err: fmt.Errorf("config check exited %d", code)}
}

// askNewConfig asks the new program; nil when it accepts or could not be asked (said, audited, and the rollback of the start still stands), an error that stops the upgrade when it refuses.
func (u *upgrader) askNewConfig(binary []byte, cur, target string) error {
	if u.d.newConfigCheck == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), configCheckTimeout)
	defer cancel()
	ans := u.d.newConfigCheck(ctx, binary)
	switch {
	case ans.Err != nil:
		u.decide("config-check-unavailable", "the new version's config check could not be asked ("+ans.Err.Error()+"); going on, the start is still rolled back if it fails")
		fmt.Fprintln(u.d.stderr, "the new version's config check could not be asked; going on")
	case ans.Refused:
		for _, l := range ans.Lines {
			fmt.Fprintln(u.d.stderr, l)
		}
		u.decide("config-refused", fmt.Sprintf("%s refuses this configuration; staying on %s", valueOrVersion(target), cur))
		return fmt.Errorf("%s refuses this configuration (see above); staying on %s, nothing was stopped or replaced", valueOrVersion(target), cur)
	}
	return nil
}

// configCheckTimeout bounds the new program's check.
const configCheckTimeout = 60 * time.Second

// restartAfterFailedReplace runs when the replacement failed after the stop (#1075 N1). replaceBinary renames over the
// target last, so the binary on disk is still the previous version: start it again, and audit and say whether that worked.
func (u *upgrader) restartAfterFailedReplace(cur string, cause error) error {
	if err := u.d.start(context.Background()); err != nil {
		u.decide("replace-failed", fmt.Sprintf("replacement failed (%v); restart failed (%v): the service is stopped, the binary is still %s: run cirak start", cause, err, cur))
		return fmt.Errorf("%w; the service is stopped", cause)
	}
	u.decide("replace-failed", fmt.Sprintf("replacement failed (%v); the previous version %s was started again", cause, cur))
	return cause
}

// rollback stops whatever the new binary started, moves the .old backup back and starts the previous version, then records
// what actually happened: "restored ... and restarted" only when every step succeeded, "rollback incomplete" otherwise
// (#1056 P2-7). cause is the failure that triggered it.
func (u *upgrader) rollback(targetPath, oldPath string, cause error) error {
	var failed []string
	if err := u.d.stop(context.Background()); err != nil {
		failed = append(failed, "stop: "+err.Error())
	}
	if err := restoreBinary(targetPath, oldPath); err != nil {
		failed = append(failed, "restore: "+err.Error())
	} else if err := u.d.start(context.Background()); err != nil {
		failed = append(failed, "start: "+err.Error())
	}
	if len(failed) > 0 {
		u.decide("rollback", fmt.Sprintf("rollback incomplete (%s); the previous binary is %s: install manually", strings.Join(failed, "; "), oldPath))
		return fmt.Errorf("%w; the rollback is incomplete", cause)
	}
	u.decide("rollback", fmt.Sprintf("rollback: restored %s and restarted the previous version", oldPath))
	return fmt.Errorf("%w; the previous version was restored", cause)
}

// checkLatest is --check: the latest release's checksums.txt and bundle are fetched (or read from --from-dir) and verified,
// and the verified tag is printed beside the current version. It writes nothing and never touches the service.
func (u *upgrader) checkLatest(cur string) error {
	fmt.Fprintf(u.d.stdout, "current: %s\n", cur)
	tag, label := "", "latest"
	if u.f.channel == "rc" {
		var err error
		if tag, err = u.resolveRC(); err != nil {
			return err
		}
		label = "latest (rc)"
	}
	get := u.getter(tag)
	checksums, err := get(release.ChecksumsName)
	if err != nil {
		return fmt.Errorf("cannot get %s: %w", release.ChecksumsName, err)
	}
	bundle, err := get(release.BundleName)
	if err != nil {
		return fmt.Errorf("cannot get %s: %w", release.BundleName, err)
	}
	verified, err := u.verifyBundle(bundle, checksums)
	if err != nil {
		return fmt.Errorf("signature verification failed: %w", err)
	}
	if tag != "" && verified.Tag() != tag {
		return fmt.Errorf("the release served for %s is signed as %s", tag, verified.Tag())
	}
	fmt.Fprintf(u.d.stdout, "%s: %s\n", label, verified.Tag())
	return nil
}

// resolveRC is the newest published rc of the releases API, as a tag. It is only a request: the signature of the release it names must be for exactly that tag.
func (u *upgrader) resolveRC() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	list := u.d.releases
	if list == nil {
		list = func(ctx context.Context) ([]releaseInfo, error) {
			return fetchReleasePages(ctx, upgradeClient(), releasesAPIURL)
		}
	}
	rels, err := list(ctx)
	if err != nil {
		return "", fmt.Errorf("cannot read the release list: %w%s", err, releaseListWayOut)
	}
	tag, ok := newestRC(rels)
	if !ok {
		return "", errors.New("no published rc release was found")
	}
	return tag, nil
}

// idleCheck is the --if-idle test: nothing in flight, no unresolved run holding a guard, and a state that could be read. Anything else is a skip (printed and
// audited, exit 0); there is no --force and no question.
func (u *upgrader) idleCheck() error {
	skip := func(reason string) error {
		if u.audit != nil {
			if err := u.audit.line("skipped", "skipped: "+reason); err != nil && u.auditErr == nil {
				u.auditErr = err
			}
		}
		return &skippedError{reason: reason}
	}
	socket := u.d.adminSocket()
	if socket == "" {
		return skip("cannot determine whether the Bridge is idle: no admin socket is configured")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	report, err := u.d.probe(ctx, socket)
	if err != nil {
		return skip("cannot determine whether the Bridge is idle: " + err.Error())
	}
	if n := len(report.Status.Unresolved); n > 0 {
		return skip(fmt.Sprintf("%d session guard(s) are held by an unresolved run (cirak status names the release command)", n))
	}
	if report.Status.InFlight > 0 {
		reason := fmt.Sprintf("%d execution(s) in flight", report.Status.InFlight)
		if h := inFlightLines(report.Status); h != "" {
			reason += h
		}
		return skip(reason)
	}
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

// getter reads one release file of the tag ("" = latest) from --from-dir, or fetches it from the fixed release base.
func (u *upgrader) getter(versionTag string) func(string) ([]byte, error) {
	return func(name string) ([]byte, error) {
		if u.f.fromDir != "" {
			data, err := os.ReadFile(filepath.Join(u.f.fromDir, name))
			if err != nil {
				return nil, fmt.Errorf("--from-dir: cannot read %s: %w", name, err)
			}
			return data, nil
		}
		if u.d.fetch == nil {
			return nil, errors.New("no release client")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		return u.d.fetch(ctx, release.DefaultBase, versionTag, name)
	}
}

// fetchAndVerify downloads (or reads from --from-dir) the archive, checksums and bundle, then verifies the
// bundle over checksums.txt first and the archive sha256 against its verified entry. It returns the verified
// tag ("" for an explicit --version) and prints the positive verification line.
func (u *upgrader) fetchAndVerify() (archive, checksums, bundle []byte, tag string, err error) {
	versionTag := u.f.version
	name := archiveName(u.d.goos, u.d.goarch)
	get := u.getter(versionTag)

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
		tag = verified.Tag()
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
	// nfpm installs /usr/bin/cirak; /usr/local/bin is install.sh --system's target, replaced like any other (#1056 P2-6).
	if goos == "linux" && target == "/usr/bin/cirak" {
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
// the system-install command, never sudo). The replacement is a temp file plus rename in the binary's directory, so
// the directory's write permission decides; opening the running binary for writing would fail with ETXTBSY on Linux
// for every running cirak (#1056 P1-3).
func binaryWritable(path string) bool {
	return unix.Access(filepath.Dir(path), unix.W_OK) == nil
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
	if u.f.ifIdle {
		return u.idleCheck()
	}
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
		msg := fmt.Sprintf("%d execution(s) in flight; use --force to stop anyway", report.Status.InFlight)
		if h := inFlightLines(report.Status); h != "" {
			msg += h
		}
		if h := unresolvedHelp(report.Status, socket); h != "" {
			msg += "\n" + h
		}
		return errors.New(msg)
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
// awaitVersion waits for the target to answer on the admin socket. confirmed is false when there is no socket to ask.
func (u *upgrader) awaitVersion(target, cur string) (confirmed bool, err error) {
	socket := u.d.adminSocket()
	if socket == "" {
		// nothing to poll: a foreground install has no admin socket. Said and audited, never reported as checked.
		u.decide("post-start", "post-start check skipped: no admin socket, the new version was not confirmed")
		return false, nil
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
		// the target itself must answer: a version that does not parse (a dev build, a stuck process) is not it (#1057 P3-6).
		if err == nil && report.Version != "" && report.Version != cur && sameVersion(report.Version, target) {
			return true, nil
		}
		if time.Now().After(deadline) {
			return false, fmt.Errorf("the new version did not answer (the old version %s was restored)", cur)
		}
		sleep(500 * time.Millisecond)
	}
}

// sameVersion is true when a answers b: equal strings, or two comparable versions of equal precedence.
func sameVersion(a, b string) bool {
	if a == b {
		return true
	}
	pa, pb := parseSemVer(a), parseSemVer(b)
	return pa.ok && pb.ok && compareVersions(a, b) == 0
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
		fetch: httpsFetch, probe: admin.Probe, newConfigCheck: execNewConfigCheck, // upgradeconfig.go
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
	d.serviceOwner = func() (int, string, bool) {
		s, err := load()
		if err != nil || s.cfg.Path == "" {
			return 0, "", false
		}
		fi, err := os.Stat(s.cfg.Path)
		if err != nil {
			return 0, "", false
		}
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok {
			return 0, "", false
		}
		name := ""
		if u, err := user.LookupId(strconv.Itoa(int(st.Uid))); err == nil {
			name = u.Username
		}
		return int(st.Uid), name, true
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
	d.restartUnits = func(ctx context.Context) ([]string, error) {
		s, err := load()
		if err != nil {
			return nil, nil // no service configuration: no unit to look at
		}
		return upgradeRestartUnits(s)(ctx)
	}
	return d
}

// upgradeUserGuard refuses an upgrade run by the wrong user. Root is refused unless --allow-root (and the service user is named when it is known); another ordinary user
// than the owner of the configured service is refused whatever the flags say. A configuration owned by root (a system file) names no user, so it refuses nobody. A pure
// check: it reads nothing.
func upgradeUserGuard(uid int, allowRoot bool, owner func() (int, string, bool)) error {
	ownerUID, ownerName, known := -1, "", false
	if owner != nil {
		ownerUID, ownerName, known = owner()
	}
	named := known && ownerUID > 0 && ownerName != ""
	if uid == 0 {
		if allowRoot {
			return nil
		}
		msg := "refusing to run as root: it would upgrade root's own binary and start root's own service, not the service user's"
		if named {
			msg += "; run it as " + ownerName + " (sudo -u " + ownerName + " cirak upgrade)"
		}
		return errors.New(msg + "; pass --allow-root if root really owns the service")
	}
	if known && ownerUID > 0 && ownerUID != uid {
		who := ownerName
		if who == "" {
			who = fmt.Sprintf("uid %d", ownerUID)
		}
		return fmt.Errorf("refusing to run as uid %d: the service's configuration belongs to %s; run it as %s (sudo -u %s cirak upgrade)", uid, who, who, who)
	}
	return nil
}

// upgradeInContainerText is what `cirak upgrade` says inside a container (DOCKER-4, ADR-038 A17 7): it changes nothing and says what to do instead.
const upgradeInContainerText = `upgrade: this Cirak runs in a container, and a container's binary is not replaced from inside it (the image is read-only, and a replacement would be thrown away at the next start).
To upgrade, give the compose file the new image and start it again:
  1. set CIRAK_IMAGE in your .env to the new image, pinned by digest (the release notes name it);
  2. docker compose pull && docker compose up -d
What stays: the volumes (cirak-config: the configuration, the token, the certificate; cirak-state: the state, the registry, the audit trail, the artifacts) and the state tree
CIRAK_DATA. What changes: the binary only. The configuration is not written again (the first start does nothing when config.json is there).
The way back: put the old CIRAK_IMAGE (its digest) back and run docker compose up -d again; a newer Cirak may have changed a file of the volumes, so keep a copy of them before an upgrade.
`
