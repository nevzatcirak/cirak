package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/nevzatcirak/cirak/internal/console"
)

// ADR-031 S1: `cirak console serve` runs the console gate, a separate process of the same binary. It reads the console.*
// keys through the same effective configuration as the daemon (flag, environment, file), refuses to start on any gap
// (invariant 3), and never prints a secret: the gate secret is only ever a file reference.

const consoleUsage = "usage: cirak console serve [--config path]\n       cirak console install-extension (--vsix FILE | --check) [--code-server PATH]\n       cirak console install-extension --print-settings [--config path]\n\nserve runs the ADR-031 gate: TLS on console.listen, the shared secret and the identity pair, in front of the dashboard\nsocket (console.socket). Every setting is a console.* key (CIRAK_CONSOLE_* names); secrets are file references.\n"

// consoleServer is the part of console.Server the command needs (a fake in the tests).
type consoleServer interface {
	Addr() string
	Listen() (net.Listener, error)
	Serve(context.Context, net.Listener) error
}

type consoleDeps struct {
	ctx            context.Context
	env            func(string) string // the process environment after the ADR-026 conflict rule
	uid            uint32              // the service user: owner of the secret file
	home           func() (string, error)
	open           func(console.Config, uint32) (consoleServer, error)
	stdout, stderr io.Writer
	// task #1099: install-extension runs code-server with a fixed argv (never a shell); runCmd and lookPath are injected, nil means the real ones
	runCmd   func(ctx context.Context, name string, args ...string) ([]byte, error)
	lookPath func(name string) (string, error)
}

func productionConsoleDeps(ctx context.Context, env func(string) string, stdout, stderr io.Writer) consoleDeps {
	return consoleDeps{ctx: ctx, env: env, uid: uint32(os.Geteuid()), home: processHome, stdout: stdout, stderr: stderr,
		open: func(c console.Config, uid uint32) (consoleServer, error) { return console.Open(c, uid) }}
}

func runConsole(args []string, d consoleDeps) int {
	if len(args) > 0 && args[0] == "install-extension" {
		return runInstallExtension(args[1:], d)
	}
	if len(args) == 0 || args[0] != "serve" {
		fmt.Fprint(d.stderr, consoleUsage)
		return 2
	}
	fs := flag.NewFlagSet("console serve", flag.ContinueOnError)
	fs.SetOutput(d.stderr)
	fs.Usage = func() { fmt.Fprint(d.stderr, consoleUsage) }
	cfgPath := fs.String("config", "", "path of the config file (it must exist)")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprint(d.stderr, consoleUsage)
		return 2
	}
	loaded, err := loadEffective(serveFlags{config: *cfgPath}, d.env, d.uid, d.home)
	if err != nil {
		fmt.Fprintf(d.stderr, "cirak console: %v\n", err)
		return 1
	}
	fmt.Fprintln(d.stdout, loaded.describePath())
	if u := loaded.res.SortedUnresolved(); len(u) > 0 {
		fmt.Fprintf(d.stderr, "cirak console: config key %s names a systemd credential but CREDENTIALS_DIRECTORY is not set\n", u[0])
		return 1
	}
	cfg, err := console.ConfigFromEnv(loaded.res.Get)
	if err == nil {
		err = cfg.Validate()
	}
	if err != nil {
		fmt.Fprintf(d.stderr, "cirak console: refusing to start: %v\n", err)
		return 1
	}
	srv, err := d.open(cfg, d.uid)
	if err != nil {
		fmt.Fprintf(d.stderr, "cirak console: refusing to start: %v\n", err)
		return 1
	}
	ln, err := srv.Listen()
	if err != nil {
		fmt.Fprintf(d.stderr, "cirak console: %v\n", err)
		return 1
	}
	fmt.Fprintf(d.stdout, "console gate listening on %s (TLS only) in front of the dashboard socket\n", srv.Addr())
	if err := srv.Serve(d.ctx, ln); err != nil {
		fmt.Fprintf(d.stderr, "cirak console: %v\n", err)
		return 1
	}
	return 0
}

// afterVsixHash is a test seam between the hash and the install. Nil in production.
var afterVsixHash func()

// maxVsixBytes bounds the artifact read for the hash.
const maxVsixBytes = 8 << 20

const trustNote = `workspace trust: code-server opens a folder in Restricted Mode until you trust it, and the attach extension is inactive there (it runs a terminal). Trust the
lifecycle roots only: in code-server use "Manage Workspace Trust" on a lifecycle root (or its parent). Never disable workspace trust globally
(security.workspace.trust.enabled=false); cirak does not change code-server's settings.`

func (d consoleDeps) run(ctx context.Context, name string, args ...string) ([]byte, error) {
	if d.runCmd != nil {
		return d.runCmd(ctx, name, args...)
	}
	return exec.CommandContext(ctx, name, args...).CombinedOutput()
}

// runInstallExtension is `cirak console install-extension`: it checks the .vsix against the pinned sha256 (the file must be a regular file, not a link),
// runs `code-server --install-extension <file>` with a fixed argv, and then asks code-server for its extension list to confirm the pinned id and version.
func runInstallExtension(args []string, d consoleDeps) int {
	fs := flag.NewFlagSet("console install-extension", flag.ContinueOnError)
	fs.SetOutput(d.stderr)
	fs.Usage = func() { fmt.Fprint(d.stderr, consoleUsage) }
	vsix := fs.String("vsix", "", "path of the pinned cirak-attach .vsix (built by extension/cirak-attach/build.mjs)")
	check := fs.Bool("check", false, "only report whether the attach extension is installed at the pinned version (no install, no --vsix)")
	cs := fs.String("code-server", "", "absolute path of code-server (default: found on PATH)")
	printSettings := fs.Bool("print-settings", false, "print the attach extension's settings.json keys from the effective configuration (task #1185; no secret, no install)")
	cfgPath := fs.String("config", "", "path of the config file, with --print-settings only (it must exist)")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprint(d.stderr, consoleUsage)
		return 2
	}
	if *printSettings {
		if *check || *vsix != "" || *cs != "" {
			fmt.Fprint(d.stderr, consoleUsage)
			return 2
		}
		return printAttachSettings(*cfgPath, d)
	}
	if *cfgPath != "" || (*check && *vsix != "") || (!*check && *vsix == "") {
		fmt.Fprint(d.stderr, consoleUsage)
		return 2
	}
	if *check {
		return checkAttachExtension(*cs, d)
	}
	path, err := filepath.Abs(*vsix)
	if err != nil {
		fmt.Fprintf(d.stderr, "cirak console: %v\n", err)
		return 2
	}
	data, err := readVsix(path)
	if err != nil {
		fmt.Fprintf(d.stderr, "cirak console: %s is not a regular file of at most %d bytes that can be read (a link is refused)\n", path, maxVsixBytes)
		return 1
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); got != console.AttachExtensionSHA256 {
		fmt.Fprintf(d.stderr, "cirak console: %s is not the pinned artifact (sha256 %s, pinned %s); build it with `node build.mjs` in extension/cirak-attach\n", path, got, console.AttachExtensionSHA256)
		return 1
	}
	if afterVsixHash != nil {
		afterVsixHash()
	}
	bin, err := codeServerBinary(*cs, d)
	if err != nil {
		fmt.Fprintf(d.stderr, "cirak console: %v\n", err)
		if *cs != "" {
			return 2
		}
		return 1
	}
	ctx, cancel := commandContext(d)
	defer cancel()
	// code-server is given a private copy of the bytes that were hashed, never the path that was checked: the file at that path can change between the hash and
	// the install (review #1105 P2-1)
	staged, cleanup, err := stageVsix(data)
	if err != nil {
		fmt.Fprintf(d.stderr, "cirak console: the verified package could not be staged for code-server (%v)\n", err)
		return 1
	}
	defer cleanup()
	if _, err := d.run(ctx, bin, "--install-extension", staged); err != nil {
		fmt.Fprintf(d.stderr, "cirak console: code-server could not install the extension (%v)\n", err)
		return 1
	}
	list, err := d.run(ctx, bin, "--list-extensions", "--show-versions")
	if err != nil || !strings.Contains("\n"+string(list), "\n"+console.AttachExtensionID+"@"+console.AttachExtensionVersion+"\n") {
		fmt.Fprintf(d.stderr, "cirak console: code-server does not list %s@%s after the install%s\n", console.AttachExtensionID, console.AttachExtensionVersion, map[bool]string{true: " (" + errString(err) + ")"}[err != nil])
		return 1
	}
	fmt.Fprintf(d.stdout, "installed %s@%s into code-server (pinned sha256 %s)\n%s\n", console.AttachExtensionID, console.AttachExtensionVersion, console.AttachExtensionSHA256, trustNote)
	return 0
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// codeServerBinary is --code-server or code-server on PATH.
func codeServerBinary(flagValue string, d consoleDeps) (string, error) {
	if flagValue != "" {
		if !filepath.IsAbs(flagValue) {
			return "", errors.New("--code-server must be an absolute path")
		}
		return flagValue, nil
	}
	look := d.lookPath
	if look == nil {
		look = exec.LookPath
	}
	bin, err := look("code-server")
	if err != nil {
		return "", errors.New("code-server was not found on PATH; pass --code-server with its absolute path")
	}
	return bin, nil
}

// checkAttachExtension is `install-extension --check`: it asks code-server for its extensions and says whether the pinned attach extension is installed. It is a
// separate command because `cirak doctor` runs exactly one command (ADR-027 S3). Exit 0 current, 1 missing, outdated or not checkable.
func checkAttachExtension(codeServer string, d consoleDeps) int {
	bin, err := codeServerBinary(codeServer, d)
	if err != nil {
		fmt.Fprintf(d.stderr, "cirak console: attach extension cannot be checked: %v\n", err)
		return 1
	}
	ctx, cancel := commandContext(d)
	defer cancel()
	out, err := d.run(ctx, bin, "--list-extensions", "--show-versions")
	if err != nil {
		fmt.Fprintf(d.stderr, "cirak console: attach extension cannot be checked: code-server could not list its extensions (%v)\n", err)
		return 1
	}
	installed := ""
	for _, line := range strings.Split(string(out), "\n") {
		if id, v, ok := strings.Cut(strings.TrimSpace(line), "@"); ok && id == console.AttachExtensionID {
			installed = v
		}
	}
	switch {
	case installed == "":
		fmt.Fprintf(d.stdout, "attach extension missing: code-server has no %s, so the Open in VS Code link of an OpenCode session attaches nothing; run `cirak console install-extension --vsix <the pinned .vsix>`\n", console.AttachExtensionID)
		return 1
	case installed != console.AttachExtensionVersion:
		fmt.Fprintf(d.stdout, "attach extension outdated (%s, pinned %s): run `cirak console install-extension --vsix <the pinned .vsix>`\n", installed, console.AttachExtensionVersion)
		return 1
	}
	fmt.Fprintf(d.stdout, "attach extension %s is installed in code-server (%s)\n", console.AttachExtensionVersion, console.AttachExtensionID)
	return 0
}

// commandTimeout bounds every command install-extension and --check run (a stuck code-server must not hang the terminal).
const commandTimeout = 60 * time.Second

func commandContext(d consoleDeps) (context.Context, context.CancelFunc) {
	ctx := d.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithTimeout(ctx, commandTimeout)
}

// readVsix opens the file once without following a link, checks the descriptor (a regular file within the bound) and reads from that descriptor: the bytes
// returned are the bytes of the file that was checked.
func readVsix(path string) ([]byte, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > maxVsixBytes {
		return nil, errors.New("not a regular file within the bound")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxVsixBytes+1))
	if err != nil || int64(len(data)) > maxVsixBytes || int64(len(data)) != st.Size() {
		return nil, errors.New("the file changed while it was read")
	}
	return data, nil
}

// stageVsix writes the verified bytes to a new 0600 file in a fresh 0700 directory (created exclusively, no link followed) and returns its path and a function
// that removes the directory.
func stageVsix(data []byte) (path string, cleanup func(), err error) {
	dir, err := os.MkdirTemp("", "cirak-ext-")
	if err != nil {
		return "", func() {}, err
	}
	cleanup = func() { _ = os.RemoveAll(dir) }
	if err := os.Chmod(dir, 0o700); err != nil {
		cleanup()
		return "", func() {}, err
	}
	path = filepath.Join(dir, "cirak-attach.vsix")
	fd, err := syscall.Open(path, syscall.O_WRONLY|syscall.O_CREAT|syscall.O_EXCL|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		cleanup()
		return "", func() {}, err
	}
	f := os.NewFile(uintptr(fd), path)
	if _, err := f.Write(data); err != nil {
		f.Close()
		cleanup()
		return "", func() {}, err
	}
	if err := f.Close(); err != nil {
		cleanup()
		return "", func() {}, err
	}
	return path, cleanup, nil
}
