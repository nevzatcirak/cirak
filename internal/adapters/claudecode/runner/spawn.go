package runner

import (
	"context"
	"io"
	"regexp"
	"strconv"
	"sync"

	"github.com/nevzatcirak/cirak/internal/reasontext"
)

// Spec is one child to start. Argv is everything after Path; the prompt is never
// in it. Env is the complete scrubbed environment; Dir is the session root.
//
// Ctx (START-23-2) ends when the run is interrupted or the Bridge shuts down before the child exists: a Spawner that has to start something first (a stopped workspace) gives that
// start up when it is done. A nil Ctx never ends.
type Spec struct {
	Path string
	Argv []string
	Env  []string
	Dir  string
	Ctx  context.Context
}

// Exit is what wait reported.
type Exit struct {
	Code    int
	Signal  string // non-empty when the child died of a signal
	Unknown bool   // the status could not be obtained
	// Left is how many processes of a WORK run stayed in its workspace after the run ended (D122: a dev server, `nohup`, `setsid`). Only a work run in a workspace's container ever sets it;
	// it is a number, never a name or a command line, and it is not a leftover of the run's own group: the run itself is proven ended.
	Left int
	// OutOfMemory says the workspace's container had an out-of-memory kill inside this run's window and the run ended by SIGKILL that the Bridge did not send (ADR-022 A2 5.5,
	// OOM-SENTENCE): the daemon's flag changed from false at the run's start to true at its end, and no stop of the Bridge's own fell between. MemoryMiB is the workspace's memory limit then
	// (0: not known). Only a run in a workspace's container ever sets them.
	OutOfMemory bool
	MemoryMiB   int
	// MemoryKilled (OUT-OF-MEMORY, task #2753) says the daemon saw an out-of-memory kill of the workspace's container in the window of a run that did NOT end by SIGKILL: the run went
	// on, a process of it (a tool's build or install) was ended. MemoryMiB is the limit then. Only a run in a workspace's container ever sets it.
	MemoryKilled bool
}

// Signal is a signal the runner sends to the child's process group: SigInt (the §3
// interrupt) and SigTerm (the second step of the §4 escalation). There is deliberately no
// SIGKILL: ADR-021 §4 forbids killing the wrapper (a kill of the `sudo` parent orphans the
// command), and removing a stuck process is an operator action. No other value exists and
// a Child refuses any other value.
type Signal int

const (
	SigInt Signal = iota + 1
	SigTerm
)

// Child is a started process.
type Child interface {
	Stdout() io.Reader
	// WriteStdin writes p once. n is the number of bytes the pipe accepted.
	WriteStdin(p []byte) (n int, err error)
	CloseStdin() error
	Signal(Signal) error
	// Wait reaps the child. Call it after stdout was read to the end.
	Wait() Exit
	// GroupEmpty reports whether the child's process group has no member left. It is
	// the one extra fact the ADR-020 release extension needs (ADR-021 §3, last bullet)
	// and sends no signal. Only a definite "no such group" is true: every other answer
	// (members left, a permission error, any failure) is false with a non-nil error or
	// false, so release fails closed.
	GroupEmpty() (bool, error)
	// Pid is the child's process id (0 when it has none, as a fake may). The single-writer scan (ADR-035 S3) excludes the Bridge's own
	// children by pid, so it is part of the contract: a child that could not name itself would be counted as an interactive holder.
	Pid() int
}

// Spawner starts children. ExecSpawner is the production one (spawn_linux.go);
// tests inject fakes.
type Spawner interface {
	Start(Spec) (Child, error)
}

// StartRefusal is the error of a Spawner.Start that was refused BEFORE any exec of the run existed (SANDBOX-CREATE, task #1841): nothing ran and nothing can have been written, so
// the refusal is definite and carries a closed word. A create the Spawner refuses so starts no bootstrap child and may be retried with the same key; every other Start error
// keeps its meaning (a child may exist).
type StartRefusal interface {
	error
	StartRefusedWord() string
}

// WorkBodySentence is what a person is told when a run is refused with `workspace_work_body` (the container is not the pinned work body: for example a workspace made before the /tmp fix of
// D127 item 2, whose /tmp cannot run programs). It is the MCP answer of the run's refusal and the console's sentence for the word (the dashboard's test holds the two equal). Delete is
// not wired in production yet, so the way out is stated as it is today: the operator deletes the workspace and a new one is made.
const WorkBodySentence = "This workspace's container is not the one Cirak makes for runs that write and run commands (for example it was made before the /tmp fix), so no run starts in it. Its files are kept. " +
	"Delete the workspace and create it again: the console's Delete or `cirak workspace delete` (both need the delete gate; where delete is not switched on yet the operator removes it on the host)."

// RunsFullSentence is what a person is told when a run is refused with `workspace_runs_full` (SHARE-1, ADR-022 A2 2.5): the limit, and the two ways out. There is no queue (DQ-3).
func RunsFullSentence(limit int) string {
	agents := " agents"
	if limit == 1 {
		agents = " agent"
	}
	return "The workspace already runs " + strconv.Itoa(limit) + agents + " at once, its limit; try again when one has finished, or split the project's agents over two workspaces."
}

// StartRefusalLimit is optional on a StartRefusal: the limit a workspace_runs_full refusal was made against.
type StartRefusalLimit interface{ StartRefusedLimit() int }

// WorkOldSentence is what a person is told when a run is refused with `workspace_work_old` (WS-UPGRADE slice 1, ADR-038 A15): the container is one this Bridge made under another release of Cirak.
// It is refused like any other container that is not the current pinned body, but the sentence says whose it is. The console shows the same text (the dashboard's test holds the two equal).
const WorkOldSentence = "This workspace's container was made by another release of Cirak (its parts folder, its /tmp, its git setup or its swap differ from what this release makes), so no run starts in it. Nothing of it was changed or removed: its files, sessions and download cache are where they were. " +
	"Stop the workspace and start it again: Cirak then makes the container again (what is in /tmp and any process left running are lost; the files, sessions and download cache are kept). If it is still refused after that, export what you need, then delete the workspace and create it again: the console's Delete or `cirak workspace delete` (delete is blocked while there are stashes or an unverified export)."

var startRefusalWord = regexp.MustCompile(`^[a-z0-9_]{1,48}$`)

// StartRefusalText is the text the run's failure carries for a closed refusal word of the Spawner: the sentence of a word that has one, else the word itself (a closed shape only).
func StartRefusalText(word string) string { return StartRefusalTextLimit(word, 0) }

// StartRefusalTextDetail is StartRefusalTextLimit with the numbers of the refusal (nil: none known).
func StartRefusalTextDetail(word string, limit int, d *reasontext.Detail) string {
	return startRefusalText(word, limit, d)
}

// StartRefusalTextLimit is StartRefusalText with the limit of a workspace_runs_full refusal (0: not known, the sentence then says "its limit" without the number).
func StartRefusalTextLimit(word string, limit int) string { return startRefusalText(word, limit, nil) }

func startRefusalText(word string, limit int, d *reasontext.Detail) string {
	if word == "workspace_work_body" {
		return word + ": " + WorkBodySentence
	}
	if word == "workspace_runs_full" && limit > 0 {
		return word + ": " + RunsFullSentence(limit)
	}
	if word == "workspace_work_old" {
		return word + ": " + WorkOldSentence
	}
	if startRefusalWord.MatchString(word) {
		if t := reasontext.Sentence(word, d); t != "" { // LIVE-1 (task #2120): the plain sentence, the closed word first
			return t
		}
		return word
	}
	return ""
}

// StartRefusalDetail is a StartRefusal that carries the numbers of its refusal (workspace_host_full, workspace_disk_full, workspace_quota): the sentence then says them.
type StartRefusalDetail interface {
	StartRefusedDetail() *reasontext.Detail
}

// ContainerPreflighter is a Spawner that sends some runs into a container (D97 item 2, task #1585). ContainerPreflight reports whether a run in dir is one of them and, if
// so, the check that replaces the host command file check for it: the preflight of what the container really gets. A dir it does not send anywhere but the host is not
// its (ok false), and the runner's host checks apply unchanged.
type ContainerPreflighter interface {
	ContainerPreflight(dir string) (check func() error, ok bool)
}

// ContainerView is how a run the Spawner sends into a container sees its paths (WIRE-1e-2, D101 items 2 and 3): Dir is the run's directory in the container (the CLI's cwd, so
// the CanonicalRoot its init event must name, and the root of its settings document), ClaudeHost the host directory bound at the container's Claude configuration directory
// (the only place the transcript of such a run may be).
type ContainerView struct {
	Dir, ClaudeHost string
	// Rights is what the workspace's container lets a Claude run do (WS-WRITE, D119): "" or "read" the read-only run, "work" the run that may write files and run commands
	// (claudecode.BuildContainerWorkArgv). Any other word refuses the run. The Spawner states it from the workspace's record and its container; the runner only chooses the
	// shape, and the Spawner decides again before an exec (it never runs the work shape in a workspace that does not have the rights).
	Rights string
	// Pending (START-23-2) says the workspace is stopped: Dir and ClaudeHost are the workspace's, but its rights are known only once it runs (its spawner cannot be made before, and an
	// older release's container is made again by the start). Rights is "" then; the run's own background start (ContainerStarter) gives the whole view before anything is built from it.
	Pending bool
}

// ContainerStarter is a ContainerMapper that can give a Pending view its rights: StartContainer makes the run's container ready (a stopped workspace is started, under whatever cap,
// guard and audit the Spawner has) and returns the whole view. It ends with ctx (the run was interrupted, or the Bridge closes). An error that is a StartRefusal is the run's closed
// word. It is called in the background of the run, never inside the call that sent the prompt.
type ContainerStarter interface {
	StartContainer(ctx context.Context, dir string) (ContainerView, error)
}

// Rights of a container view.
const (
	RightsRead = "read"
	RightsWork = "work"
)

// Works reports whether the view is a work view.
func (v ContainerView) Works() bool { return v.Rights == RightsWork }

// ContainerMapper is a ContainerPreflighter that knows the container view of the runs it sends into a container. ContainerView answers for exactly the directories
// ContainerPreflight calls its own (ok false for any other); Inside reports whether a path lies in the tree the workspaces live in (the state directory): the transcript of a
// host run is never there. A run the Spawner sends into a container without a view is refused: it is never built with the host's paths.
type ContainerMapper interface {
	ContainerView(dir string) (ContainerView, bool)
	Inside(path string) bool
}

// ringBuffer keeps the last cap bytes written to it: the child's stderr, bounded
// (64 KiB) and never forwarded to a client.
type ringBuffer struct {
	mu  sync.Mutex
	cap int
	buf []byte
}

func newRing(capacity int) *ringBuffer { return &ringBuffer{cap: capacity} }

func (r *ringBuffer) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.buf = append(r.buf, p...)
	if len(r.buf) > r.cap {
		r.buf = append([]byte(nil), r.buf[len(r.buf)-r.cap:]...)
	}
	return len(p), nil
}

func (r *ringBuffer) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return string(r.buf)
}
