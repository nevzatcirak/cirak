package docker

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// CHANGED-LINES-2 (ADR-022 A5 section 5, task #2573, D190 way A): the changed lines of ONE file of an agent's work that is not published, read from the agent's own copy INSIDE its
// container, never on the host. The agent's repository is the agent's: its .git/config and attributes can name programs (core.fsmonitor, hooks, an external diff, a textconv, a filter).
// Run on the host, git would run them with the Bridge's rights; here every call is a fixed argv, by exec, in the workspace's own container as its user, with the rights the agent already has.
// What can be switched off is switched off on the command line (an external diff, textconv, fsmonitor, hooks, the pager, colour, the attributes file, the tree's attributes through an empty
// attribute source, and the filters of the agent's own config, which linesClose names first and ends on the command line: FIX-2814); what an agent could still make its git do runs with its own rights;
// the Bridge stops waiting for it after the deadline and the output cap, which do not end it in the container (linesRun). The lines are what the
// agent's copy says, not what a merge would bring (part 1 shows those). A workspace that is not running is never started for a read.

// The closed words of a read that shows no lines (the console has one sentence for each).
const (
	LinesStopped  = "lines_stopped"   // the workspace is not running; a read never starts it
	LinesNoBase   = "lines_no_base"   // where the agent's work began cannot be found (no origin/HEAD, or no common commit)
	LinesNoChange = "lines_no_change" // the file has no change against where the work began
	LinesNoGit    = "lines_no_git"    // the workspace's image has no git
	LinesBinary   = "lines_binary"    // git says it is a binary file, or the output holds a NUL
	LinesFailed   = "lines_unavailable"
)

// The bounds of one read.
const (
	LinesExecTimeout = 5 * time.Second // each of the (at most four) calls: the Bridge's wait, not the process's life in the container (linesRun)
	LinesPatchMax    = 256 << 10       // ADR-023: 256 KiB of patch per file
	linesSmallMax    = 4 << 10         // the answer of merge-base and ls-files
	linesPathMax     = 4096
)

// emptyTree is git's empty tree: as the attribute source it gives no attribute to any path, so the tree's .gitattributes name no textconv, no diff driver and no filter (git 2.42 and newer;
// an older git ignores the variable, and --no-textconv and --no-ext-diff still hold).
const emptyTree = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"

// linesGitConfig are the settings every call overrides, whatever the repository's own configuration says.
var linesGitConfig = []string{"-c", "core.bigFileThreshold=512m", "-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null", "-c", "diff.external=", "-c", "core.pager=cat", "-c", "color.ui=false",
	"-c", "core.attributesFile=/dev/null", "-c", "diff.noprefix=false", "-c", "diff.mnemonicPrefix=false", "-c", "diff.relative=false", "-c", "core.quotePath=true",
	"-c", "diff.orderFile=/dev/null", "-c", "core.untrackedCache=false", "-c", "safe.directory=*"}

// linesGitEnv is the closed environment of every call: no system or global configuration, no prompt, no optional lock (for the commands that honour it; the diff is `diff-index`, which never writes the index), the empty attribute source.
var linesGitEnv = []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "GIT_ATTR_SOURCE=" + emptyTree, "LC_ALL=C", "GIT_PAGER=cat", "PAGER=cat"}

// LinesOut is the read's answer. Word is "" when Patch holds the lines.
type LinesOut struct {
	Word  string
	Base  string // the commit the lines are against (40 hex digits)
	Patch []byte // git's output, untrusted, at most LinesPatchMax bytes
	Cut   bool
	New   bool // a file git does not track yet: the lines are all of it, added
}

var linesOID = regexp.MustCompile(`^[0-9a-f]{40}$`)

// linesPathOK is a path in the agent's repository as the session's model names it: relative, no "." or ".." part, no NUL or line break, within its bound. It is given to git after "--" as a
// literal pathspec, so no glob and no pathspec magic of the name applies.
func linesPathOK(p string) bool {
	if p == "" || len(p) > linesPathMax || !utf8.ValidString(p) || strings.HasPrefix(p, "/") || strings.ContainsAny(p, "\x00\r\n") {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

// linesArgv is one git call: the fixed program, the overrides, then the command's own arguments.
func linesArgv(args ...string) []string {
	return append(append([]string{"git", "--no-pager"}, linesGitConfig...), args...)
}

// linesDiffArgv is the diff of the working tree of path against base. --no-ext-diff and --no-textconv are given whatever the configuration says.
// It is `diff-index -p` and not `diff`: git's `diff` refreshes the index and writes it back when a file's stat data is stale (a new modification time, the same bytes), and
// GIT_OPTIONAL_LOCKS=0 does not stop it (git 2.43: measured, FLAKE-AGENT-LINES); `diff-index` is plumbing, reads the index and never writes it. The patch is the same.
func linesDiffArgv(base, path string) []string {
	return linesArgv("diff-index", "-p", "--no-ext-diff", "--no-textconv", "--no-color", "--no-renames", "--submodule=short", base, "--", ":(literal)"+path)
}

// linesNewArgv is the diff of a file git does not track against nothing: all of it, added.
func linesNewArgv(path string) []string {
	return linesArgv("diff", "--no-index", "--no-ext-diff", "--no-textconv", "--no-color", "--", "/dev/null", path)
}

// linesBase is the start of every read of the agent's copy (the lines of one file, the list of its changes): the folder must be one of the agent's, the container must run (it is never
// started) and git must find where the agent's work began. word is "" when base holds the commit; otherwise the closed word that says why nothing is read. The context it returns carries
// the closing of the agent's filters (linesClose): every later call must be made with it.
func (p *Provider) linesBase(ctx context.Context, id workspace.ID, dir string) (rctx context.Context, base, word string) {
	ictx, cancel := context.WithTimeout(ctx, callTimeout)
	info, err := p.eng.InspectContainer(ictx, ContainerName(id))
	cancel()
	if err != nil {
		if status(err) == http.StatusNotFound { // no container: not running
			return ctx, "", LinesStopped
		}
		return ctx, "", LinesFailed
	}
	if info.State.Status != "running" {
		return ctx, "", LinesStopped
	}
	out, code, over, err := p.linesRun(ctx, id, dir, linesArgv("merge-base", "HEAD", "refs/remotes/origin/HEAD"), linesSmallMax)
	switch {
	case err != nil:
		return ctx, "", LinesFailed
	case code == 127 || code == 126:
		return ctx, "", LinesNoGit
	}
	base = strings.TrimSpace(string(out))
	if code != 0 || over || !linesOID.MatchString(base) {
		return ctx, "", LinesNoBase
	}
	cctx, cword := p.linesClose(ctx, id, dir) // FIX-2814 P2-1: the filters of the agent's own config end before any call that reads a file
	if cword != "" {
		return ctx, "", cword
	}
	return cctx, base, ""
}

// AgentLines reads the lines of one file of the agent's copy in dir (/work or /work/<agent>). It never starts the workspace and never returns an error: every way to fail is a word.
func (p *Provider) AgentLines(ctx context.Context, id workspace.ID, dir, path string) LinesOut {
	if !toolsDirOK(dir) || !linesPathOK(path) {
		return LinesOut{Word: LinesFailed}
	}
	ctx, base, word := p.linesBase(ctx, id, dir)
	if word != "" {
		return LinesOut{Word: word}
	}
	var (
		out  []byte
		code int
		over bool
		err  error
	)
	res := LinesOut{Base: base}
	out, code, over, err = p.linesRun(ctx, id, dir, linesDiffArgv(base, path), LinesPatchMax)
	if err != nil || (code != 0 && !over) {
		return LinesOut{Word: LinesFailed, Base: base}
	}
	if len(out) == 0 {
		// no change against base, or a file git does not track: ls-files says which. FIX-2584 P2-1: `diff --no-index` follows a link in a directory part of the path, so it
		// runs only for a path git itself lists as untracked; git never goes into a link, so a path through one (to the copy's parent, to an absolute path, a tracked link) is not
		// listed. Neither is a missing path: both are refused with the copy's "could not be read" words, and nothing beyond a link is read.
		var listed []byte
		listed, code, over, err = p.linesRun(ctx, id, dir, linesArgv("ls-files", "-z", "-t", "--cached", "--others", "--", ":(literal)"+path), linesSmallMax)
		if err != nil || code != 0 || over {
			return LinesOut{Word: LinesFailed, Base: base}
		}
		switch string(listed) {
		case "? " + path + "\x00": // untracked: the one case --no-index reads
		case "H " + path + "\x00", "S " + path + "\x00":
			return LinesOut{Word: LinesNoChange, Base: base}
		default:
			return LinesOut{Word: LinesFailed, Base: base}
		}
		out, code, over, err = p.linesRun(ctx, id, dir, linesNewArgv(path), LinesPatchMax)
		if err != nil || (code != 0 && code != 1 && !over) || len(out) == 0 {
			return LinesOut{Word: LinesNoChange, Base: base} // no such file: nothing to show
		}
		res.New = true
	}
	if bytes.IndexByte(out, 0) >= 0 || binaryNote(out) {
		return LinesOut{Word: LinesBinary, Base: base}
	}
	res.Patch, res.Cut = out, over
	if over { // cut after the last whole line within the bound
		if i := bytes.LastIndexByte(out, '\n'); i > 0 {
			res.Patch = out[:i+1]
		}
	}
	return res
}

// binaryNote is git's own line for a binary file ("Binary files a/x and b/x differ") standing where a line of the patch's header can stand: before the first hunk.
func binaryNote(out []byte) bool {
	head := out
	if i := bytes.Index(out, []byte("\n@@ ")); i >= 0 {
		head = out[:i]
	}
	for _, l := range bytes.Split(head, []byte("\n")) {
		if bytes.HasPrefix(l, []byte("Binary files ")) || bytes.Equal(l, []byte("GIT binary patch")) {
			return true
		}
	}
	return false
}

// linesRun runs one fixed git call in the container, in dir, with the closed environment, and keeps at most max bytes of its standard output (standard error is never read). over says the
// output was longer; the Bridge then closes the connection and does not wait for the exit code. FIX-2584 P3-2: the deadline (LinesExecTimeout) and the cap end the BRIDGE's wait, not
// the process in the container: whether Docker ends an exec's process when its connection closes is not verified here, so a slow or endless call (a filter of the agent's own
// .git/info/attributes, a diff of a very large file) may go on in the agent's own container, under that container's own limits, as the agent's own user.
func (p *Provider) linesRun(ctx context.Context, id workspace.ID, dir string, argv []string, max int) (out []byte, code int, over bool, err error) {
	if cl, _ := ctx.Value(filterCloseKey{}).([]string); len(cl) > 0 && len(argv) > 2 && argv[0] == "git" && argv[1] == "--no-pager" { // the filters of the agent's own config end here, in every call
		argv = append(append(append([]string{}, argv[:2]...), cl...), argv[2:]...)
	}
	ectx, cancel := context.WithTimeout(ctx, LinesExecTimeout)
	defer cancel()
	eid, err := p.eng.CreateExec(ectx, ContainerName(id), ExecBody{AttachStdout: true, AttachStderr: true, Env: append([]string{}, linesGitEnv...), WorkingDir: dir, Cmd: argv})
	if err != nil {
		return nil, 0, false, err
	}
	p.ownAdd(eid)
	defer p.ownDrop(eid)
	conn, br, err := p.eng.StartExec(ectx, eid)
	if err != nil {
		return nil, 0, false, err
	}
	_ = conn.SetDeadline(time.Now().Add(LinesExecTimeout))
	var buf bytes.Buffer
	derr := demux(br, func(stream byte, b []byte) error {
		if stream != 1 {
			return nil
		}
		if room := max - buf.Len(); len(b) > room {
			buf.Write(b[:room])
			over = true
			return errLinesOver
		}
		buf.Write(b)
		return nil
	})
	_ = conn.Close()
	if over {
		return buf.Bytes(), 0, true, nil
	}
	if derr != nil || ectx.Err() != nil {
		return nil, 0, false, errors.New("docker: the read did not end in time")
	}
	i, err := p.eng.InspectExec(ectx, eid)
	if err != nil || i.Running {
		return nil, 0, false, errors.New("docker: the read's end is not known")
	}
	return buf.Bytes(), i.ExitCode, false, nil
}

var errLinesOver = errors.New("docker: more lines than the bound")

// FIX-2814 P2-1 (A's #2827): the filters of the agent's own .git/config. git runs `filter.<name>.clean` (and a `process`) of a file named by the agent's own .git/info/attributes when it compares a
// file whose stat data is stale: in `diff-index -p`, in the list's `status` and `diff-index --numstat` and in WORK-STATE's `status`, not only in AgentLines. Before any read the config is asked
// for the NAMES of the filters (`git config --get-regexp`, which runs none), and the read's calls then carry `-c filter.<name>.<clean|smudge|process>=` (empty: no program) for each. A config with
// more than filterNamesMax of them, or a name that cannot be given on the command line, is not read at all: the read says it could not be made.
const filterNamesMax = 16

var filterKey = regexp.MustCompile(`^filter\.([^\x00-\x1f=]+)\.(clean|smudge|process)$`)

// filterClosingArgv is the config's question: the names of the keys, NUL-separated, from the repository's own configuration (the system and the user's are off in linesGitEnv).
var filterClosingArgv = []string{"config", "-z", "--name-only", "--get-regexp", `^filter\..*\.(clean|smudge|process)$`}

// filterClosing turns git's answer (the key names, NUL-separated) into the command-line settings that end every filter, or false when the answer cannot be closed.
func filterClosing(out []byte) ([]string, bool) {
	var args []string
	n := 0
	for _, k := range strings.Split(string(out), "\x00") {
		if k == "" {
			continue
		}
		if !filterKey.MatchString(k) || !utf8.ValidString(k) {
			return nil, false
		}
		if n++; n > filterNamesMax {
			return nil, false
		}
		args = append(args, "-c", k+"=")
	}
	return args, true
}

type filterCloseKey struct{}

// withFilterClosing carries the settings to linesRun, the one place a call is made.
func withFilterClosing(ctx context.Context, args []string) context.Context {
	return context.WithValue(ctx, filterCloseKey{}, args)
}

// linesClose asks the config for the filters of the agent's repository once and returns ctx carrying their closing, or the closed word of why the read must not go on.
func (p *Provider) linesClose(ctx context.Context, id workspace.ID, dir string) (context.Context, string) {
	out, code, over, err := p.linesRun(ctx, id, dir, linesArgv(filterClosingArgv...), linesSmallMax)
	args, word := closingOfAnswer(out, code, over, err)
	if word != "" || len(args) == 0 {
		return ctx, word
	}
	return withFilterClosing(ctx, args), ""
}

// closingOfAnswer is the settings that close the filters the config's answer names, or the closed word of why the read must not go on: an answer cut at the bound (the names after the cut are
// unknown, so closing the first few would be no closing), a git that is missing, or a config that cannot be closed.
func closingOfAnswer(out []byte, code int, over bool, err error) (args []string, word string) {
	switch {
	case err != nil || over:
		return nil, LinesFailed
	case code == 127 || code == 126:
		return nil, LinesNoGit
	case code == 1: // no such key: no filter
		return nil, ""
	case code != 0:
		return nil, LinesFailed
	}
	args, ok := filterClosing(out)
	if !ok {
		return nil, LinesFailed
	}
	return args, ""
}
