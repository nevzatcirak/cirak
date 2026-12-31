package wsrun

import (
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace/toolinstall"
)

// Options is the wrapper's world: in the container it is the process's own (cmd/cirak-ws-run); tests and the fake daemon give their own.
type Options struct {
	Env    []string // the child's environment, exactly
	Dir    string   // the child's working directory
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	// Grace is the pause between SIGINT and SIGTERM when the wrapper stops the child itself (deadline, lost Bridge). Zero means 10 s.
	Grace time.Duration
	// GroupWait bounds how long the wrapper waits for the child's process group to empty after the child exited. Zero means 5 s.
	GroupWait time.Duration
	// Settle is how long the child's group may stay unchanged after the child was reaped before the wrapper stops waiting for it (D122): a group whose members do not change for this long
	// is a group that stays (a dev server), and waiting the rest of GroupWait for it would only delay the end of the run. Zero means 1 s, never more than GroupWait.
	Settle time.Duration
	// Subreaper makes the wrapper the reaper of the child's orphaned descendants (PR_SET_CHILD_SUBREAPER), so a descendant that outlives its parent is reaped by the
	// wrapper, not left a zombie that keeps the group busy. Only the real wrapper process sets it: it changes the whole process.
	Subreaper bool
	// Bwrap, Socat and ProbeCmd are the sandbox probe's tools (ADR-038 U6): bubblewrap, socat and the command run inside the probe sandbox.
	Bwrap, Socat string
	ProbeCmd     []string
	// TokenFile is where this process reads the token file (ADR-038 A2 HP3, option A); empty means ClaudeTokenFile, the only path the command line may name. Tests give their own.
	TokenFile string
	// Dial is how `relay` reaches its port (ADR-038 A3 UP1); nil means the real dial. The relay asks it for exactly "tcp" and 127.0.0.1:<port>, then [::1]:<port> only when that
	// failed (A5 PT5), nothing else: it is the seam for tests, which answer those addresses with a listener of their own.
	Dial func(network, addr string) (net.Conn, error)
	// ProcNet is the socket tables `listening` reads (A5 PT5); nil means ProcNetTables, the container's own. Tests give fixtures.
	ProcNet []string
	// ProcRoot is the process table `processes` reads (K8S-6b); empty means /proc. Tests give a fake tree.
	ProcRoot string
	// TreeMax bounds the entries `tree` lists (K8S-7a); zero means 20000. Tests give a small one.
	TreeMax int
	// The CodeXxx fields are the seams of `serve-code` (A1 CS2); all zero in production. CodeBin is the program (default CodeServerBin); CodeEstablished counts the connections to
	// code-server's port (default: the kernel's table); CodeTick is the polling step (default 5 s), CodeStartBound how long code-server may take to answer (default 60 s) and
	// CodeIdleScale shortens the idle time of the command line (a test's: 0.001 makes 300 s last 0.3 s).
	CodeBin         string
	CodeEstablished func(port int) (int, error)
	CodeTick        time.Duration
	CodeStartBound  time.Duration
	CodeIdleScale   float64
	// RepairDir is the transcript tree whose group read bits the wrapper repairs while a run lives and before its end marker (CONTAINER-UID, repair_linux.go); empty: none. RepairTick is
	// the pass interval, zero means half a second.
	RepairDir  string
	RepairTick time.Duration
	// IdleReady is called once by `idle` after its signal handling is in place (a seam for tests that must create children after that moment; nil in production).
	IdleReady func()
	// Tools is the first-open installer's world (`prepare-tools`); nil in production, where it is built from the environment (CIRAK_TOOLS_DIR, HTTPS_PROXY) and /opt/toolchains.
	Tools *toolinstall.Options
	// ToolRepo is the repository directory whose version files name the toolchains of a run; empty means RepoDir (tests only).
	ToolRepo string
	// ToolWork stands in for /work when a test looks for the repository above the run's directory (FIX-2057).
	ToolWork string
	// RelayIdle ends a relay in which nothing crossed either way for this long. Zero means DefaultRelayIdle.
	RelayIdle time.Duration
}

// ClaudeProjectsDir is the transcript tree of the container's Claude config directory (A2: CLAUDE_CONFIG_DIR is /home/ws/.claude); the wrapper repairs its group read bits (repair_linux.go).
const ClaudeProjectsDir = "/home/ws/.claude/projects"

// ClaudeTokenFile is where a profile's Claude token is bound read-only in the container (A2 section 2.2). ClaudeTokenEnv is the one variable the wrapper sets from it.
const (
	ClaudeTokenFile = "/run/secrets/claude_oauth_token"
	ClaudeTokenEnv  = "CLAUDE_CODE_OAUTH_TOKEN"
)

var tokenShape = regexp.MustCompile(`^[A-Za-z0-9._~+/=-]+$`)

// readToken reads the token file: a regular file (never through a link), 8 to 4096 bytes of a closed character set after one trailing newline is dropped (at most 4098 bytes are read). It returns the value; no error holds it.
func readToken(path string) (string, bool) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", false
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return "", false
	}
	b, err := io.ReadAll(io.LimitReader(f, 4098))
	if err != nil {
		return "", false
	}
	v := strings.TrimSuffix(string(b), "\n")
	if len(v) < 8 || len(v) > 4096 || !tokenShape.MatchString(v) {
		return "", false
	}
	return v, true
}

// MaxDeadline bounds the run cap the wrapper accepts (seconds).
const MaxDeadline = 7 * 24 * 3600

// Run is the wrapper. argv is `run --deadline-seconds N [--dir /abs] [--claude-token-file F] -- /abs/claude args...` or `probe-sandbox`. It returns the process's exit code: 0 when it reaped the child and
// wrote its marker (the child's own code, 128+n for a signal, is in the marker), 125 for a command line it refuses (nothing started) or a child whose status it could not
// read, 127 for a child that did not start.
// VersionLine is what `cirak-ws-run version` prints: the provider runs it in a started workspace to prove the wrapper runs from the volume in that image (ADR-038 A1 VP1). The start
// probe asks only for exit 0; the number tells the operator which wrapper a volume holds: 2 relays application ports and has `listening` (ADR-038 A5 PT5), 1 does neither.
const VersionLine = "cirak-ws-run 2"

func Run(argv []string, o Options) int {
	if len(argv) == 1 && argv[0] == "version" { // VP1: the start-time check that the wrapper itself runs from the volume in this image
		if o.Stdout != nil {
			_, _ = io.WriteString(o.Stdout, VersionLine+"\n")
		}
		return 0
	}
	if len(argv) == 1 && argv[0] == "probe-sandbox" {
		return probe(o)
	}
	if len(argv) > 0 && argv[0] == IdleCommand { // IDLE-MAIN: the container's main process: it waits, reaps what is reparented to it and ends on SIGTERM or SIGINT
		return idle(argv, o)
	}
	if len(argv) > 0 && argv[0] == "prepare-tools" { // ADR-038 A11 (task #1920): prepare-tools <abs repo dir>, the first-open installer; one JSON line, exit 0 whatever it found
		return prepareTools(argv, o)
	}
	if len(argv) > 0 && argv[0] == "serve-code" { // ADR-038 A1 CS2: serve-code <idle-seconds>, code-server started and stopped by this process
		return serveCode(argv, o)
	}
	if len(argv) > 0 && argv[0] == "relay" { // ADR-038 A3 UP1: relay <port>, one of the Bridge's two or an application port of the rule (A5 PT5), nothing else
		return relay(argv, o)
	}
	if len(argv) > 0 && argv[0] == CleanCommand { // WS-CLEAN (ADR-038 A12): clean <cache|all>, the removal of what the workspace's tools made, as the workspace's own uid
		return clean(argv, o)
	}
	if len(argv) > 0 && argv[0] == BundleCommand { // PUB-1 (ADR-022 A3): bundle <agent> <base|-> <max-bytes>, one branch as a git bundle
		return bundle(argv, o)
	}
	if len(argv) > 0 && argv[0] == CatchUpCommand { // BRANCH-CATCH-UP (D220): catchup <agent> <branch> <last> <tip>, the commits a person made on GitHub into the agent's copy
		return catchUp(argv, o)
	}
	if len(argv) > 0 && argv[0] == ExportCommand { // WS-DELETE-2 (ADR-038 A14): export <max-bytes>, git inside the container over the read-only work tree
		return export(argv, o)
	}
	if len(argv) > 0 && argv[0] == ReadCommand { // K8S-7a: a bounded part of one file of a Kubernetes workspace's history
		return read(argv, o)
	}
	if len(argv) > 0 && argv[0] == TreeCommand { // K8S-7a: the read-only snapshot of a Kubernetes workspace's trees
		return tree(argv, o)
	}
	if len(argv) > 0 && argv[0] == CopyPartsCommand { // K8S-6b (D201): the parts into a pod without image volumes
		return copyParts(argv, o)
	}
	if len(argv) > 0 && argv[0] == WitnessCommand { // K8S-6b (D201): the witness container's process list
		return witness(argv, o)
	}
	if len(argv) > 0 && argv[0] == "listening" { // ADR-038 A5 PT5: the application ports something listens on, for the card's suggestions
		return listening(argv, o)
	}
	if len(argv) < 5 || argv[0] != "run" || argv[1] != "--deadline-seconds" {
		return refuse(o)
	}
	rest := argv[3:]
	if len(rest) >= 1 && rest[0] == "--dir" { // K8S-5: pods/exec has no working directory of its own; at most once, first, an absolute clean path
		if len(rest) < 2 || !filepath.IsAbs(rest[1]) || filepath.Clean(rest[1]) != rest[1] {
			return refuse(o)
		}
		o.Dir, rest = rest[1], rest[2:]
	}
	tokenPath, flagSeen := "", false
	if len(rest) >= 2 && rest[0] == "--claude-token-file" { // HP3: at most once, before the dashes, and only the one allowed path
		tokenPath, rest, flagSeen = rest[1], rest[2:], true
	}
	if len(rest) < 2 || rest[0] != "--" || !filepath.IsAbs(rest[1]) {
		return refuse(o)
	}
	n, err := strconv.Atoi(argv[2])
	if err != nil || n < 1 || n > MaxDeadline {
		return refuse(o)
	}
	if o.Grace <= 0 {
		o.Grace = 10 * time.Second
	}
	if o.GroupWait <= 0 {
		o.GroupWait = 5 * time.Second
	}
	if o.Settle <= 0 {
		o.Settle = time.Second
	}
	if o.Settle > o.GroupWait {
		o.Settle = o.GroupWait
	}
	if flagSeen { // the flag, not its value, decides: an empty value is a refusal, never a run without the token
		if tokenPath != ClaudeTokenFile { // the command line names the one path; where the file really is in this process is the Options' business (tests)
			return refuse(o)
		}
		readFrom := o.TokenFile
		if readFrom == "" {
			readFrom = ClaudeTokenFile
		}
		for _, kv := range o.Env {
			if strings.HasPrefix(kv, ClaudeTokenEnv+"=") { // the Bridge never sets it; a value it sent is refused, not overridden
				return refuse(o)
			}
		}
		v, ok := readToken(readFrom)
		if !ok {
			return refuse(o)
		}
		o.Env = append(append([]string(nil), o.Env...), ClaudeTokenEnv+"="+v) // the child's environment only
	}
	o.Env = withTools(o) // A11 slice 2 (c): what the first open installed is first on the child's PATH
	return run(time.Duration(n)*time.Second, rest[1], rest[2:], o)
}

func refuse(o Options) int {
	if o.Stderr != nil {
		_, _ = io.WriteString(o.Stderr, "cirak-ws-run: refused command line\n")
	}
	return 125
}

// sepFilter passes the child's stderr on without any record separator, and nothing at all once the marker was written (so the marker stays the last line).
type sepFilter struct {
	mu     sync.Mutex
	w      io.Writer
	sealed bool
}

func (f *sepFilter) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sealed {
		return len(p), nil
	}
	b := make([]byte, 0, len(p))
	for _, c := range p {
		if c != Sep {
			b = append(b, c)
		}
	}
	if _, err := f.w.Write(b); err != nil {
		return 0, err
	}
	return len(p), nil
}

// seal writes the marker as the last thing on the stream.
func (f *sepFilter) seal(r Result) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.sealed {
		f.sealed = true
		_, _ = io.WriteString(f.w, Marker(r))
	}
}

// formatExit is what the wrapper reports on its own failure to start the child.
func formatExit(err error) string {
	return fmt.Sprintf("cirak-ws-run: the child did not start: %v\n", err)
}

// WS-CLEAN (ADR-038 A12): `cirak-ws-run clean <cache|all>` in the cleaner container. CleanMount is the one directory under which the provider mounts the directories to empty,
// each one by its own name; maxCleanEntries bounds the entries one clean visits (past it the clean stops and exits 1, nothing more removed).
const (
	CleanCommand    = "clean"
	CleanCache      = "cache"
	CleanAll        = "all"
	CleanAgent      = "agent" // `clean agent <name>`: one agent's directory under CleanMount/work (FIX-2530)
	CleanMount      = "/clean"
	maxCleanEntries = 4_000_000
	maxCleanDepth   = 256
)

// WS-DELETE-2 (ADR-038 A14 slice 2): `cirak-ws-run export <max-bytes>` in the export container (see export_linux.go): the work tree read-only at ExportWork, one writable scratch directory.
const (
	ExportCommand = "export"
	ExportWork    = "/work"
	ExportScratch = "/scratch"

	ExitExportOverBound = 3
	// ExitExportGitIgnoresOverrides: the git of the image does not read GIT_CONFIG_COUNT (it is older than 2.31), so no program the repository names could be closed: the export is refused, nothing runs (review #2090 P3-1).
	ExitExportGitIgnoresOverrides = 4
	// FIX-NO-REPO-REMOVE (#2812): a failed export names its part in its exit code (twice the cause had to be guessed from outside): the git steps of a repository, the files that no repository holds,
	// the small lists (stashes, repos, layout). 1 stays the failures that name no part (no git, the scratch directory, the work tree cannot be read).
	ExitExportRepo  = 11
	ExitExportFiles = 12
	ExitExportLists = 13

	// PUB-1 (ADR-022 A3): `cirak-ws-run bundle <agent> <base|-> <max-bytes>` in the same kind of helper container: the one branch cirak/<agent> of /work/<agent>, as a git bundle
	// since <base> (40 hex digits, or "-": everything the repository's own remote-tracking refs do not already hold), written to ExportScratch/BundleFile and nothing else.
	BundleCommand        = "bundle"
	BundleFile           = "branch.bundle"
	ExitBundleNoRepo     = 5  // no repository at /work/<agent> (a layout-1 work tree has none)
	ExitBundleNoBranch   = 6  // the repository has no branch cirak/<agent>
	ExitBundleNothingNew = 7  // the branch holds nothing since the base
	ExitBundleBadBase    = 8  // the repository has no such commit as the base the Bridge named (a workspace made again; review #2161 P2-2 c)
	ExitAgentNested      = 10 // FIX-2270 (P2-1 of #2273): the agent's tree holds a repository of its own below its top (a nested or linked one), whose work the export does not keep: nothing is written
	// BRANCH-CATCH-UP (D220): `cirak-ws-run catchup <agent> <branch> <last> <tip>` in a helper like the bundle's, but with the work tree writable and the bundle (BundleFile, made by the Bridge from
	// its own clone: last..tip) in the scratch directory. The commits go into the repository as refs/remotes/github/<branch>; when the agent's branch is exactly <last> and the tree is clean the branch
	// moves forward to <tip> (fast-forward only), else nothing but that ref is touched. Exit 0: the branch moved; 11: the agent has commits of its own since <last>; 12: the tree is not clean (or HEAD
	// is not the branch); 13: the bundle is not the one named (not last..tip, or it does not verify); 5, 6: no repository, no branch; 3 and 4 as the bundle's.
	CatchUpCommand       = "catchup"
	ExitCatchUpOwn       = 11
	ExitCatchUpDirty     = 12
	ExitCatchUpBadBundle = 13
	ExitBundleLayoutOne  = 9 // FIX-W25: no repository at /work/main, but /work is one (a layout-1 work tree: its one agent main has its repository at /work itself, which the bundle does not read)
)

// the names of the files the export writes under the scratch directory; the Bridge reads exactly these.
const (
	ExportBundle    = "work.bundle"
	ExportDiff      = "working-tree.diff"
	ExportUntracked = "untracked.tar"
	ExportStashes   = "stashes"
	ExportRefs      = "refs"           // FIX-2270: the export of one agent only: HEAD and every ref of its repository with the object it names (show-ref --head) (the recheck before the removal compares it)
	ExportFiles     = "work-files.tar" // FIX-NO-REPO-REMOVE (#2812): the files of the work tree that no repository holds: all of it when there is no repository, else what lies beside the repositories (absent when there is none)
	ExportLayout    = "layout"         // FIX-NO-REPO-REMOVE: one closed word and a newline (LayoutNoRepository) when the work tree holds no repository; absent otherwise
	ExportRepos     = "repos"          // layout 2 only: the agents whose repositories were exported, one per line; their files are named "<agent>." plus the names above
)

// LayoutNoRepository is the word of ExportLayout: the work tree holds no repository (nothing was cloned into the workspace); its files, if any, are in ExportFiles.
const LayoutNoRepository = "no_repository"

// IdleCommand is the wrapper's command that is the main process of a workspace's container (IDLE-MAIN, ADR-038 7.3): `cirak-ws-run idle`.
const IdleCommand = "idle"
