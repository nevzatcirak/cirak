// Package wsagent is ADR-038 A1 slice AG1 (D86 item 2, DESIGN-QUESTION 1): the single-writer holder scan and the attached-human signal run IN the
// workspace, by the workspace agent, because the host's scan cannot see a container's processes (subordinate uids, another mount namespace).
//
// The agent side (Agent, Serve) is the same claudecode.HolderScan with the same rules (the same-uid filter, the family match, the node command line,
// the D82 comm rule, never environ) over the /proc of the workspace's own PID and mount namespaces; it answers none, found or unknown. The Bridge side
// (Check) asks with a fresh nonce over the agent channel and refuses (fails closed) on no answer, a malformed answer, a stale or replayed answer, or
// an "unknown": Claude in a workspace does not start without a fresh "none".
package wsagent

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// Version is the answer's format version.
const Version = 1

// The closed verdicts of an answer.
const (
	VerdictNone    = "none"
	VerdictFound   = "found"
	VerdictUnknown = "unknown"
)

const (
	// MaxAnswer bounds an answer's bytes as the Bridge reads it.
	MaxAnswer = 1024
	// DefaultMaxAge is how far an answer's time may be from the Bridge's clock (the agent runs on the same kernel clock).
	DefaultMaxAge = 5 * time.Second
	// DefaultTimeout bounds one question: the scan's own bound plus the channel.
	DefaultTimeout = claudecode.DefaultScanBound + 3*time.Second
	// MaxHolders bounds the count an answer may carry (the scan's pid bound).
	MaxHolders = claudecode.DefaultScanMaxPIDs
)

// Refusals of the Bridge side. Every one refuses the start.
var (
	ErrNoAnswer  = errors.New("wsagent: the workspace agent did not answer")
	ErrMalformed = errors.New("wsagent: the workspace agent's answer is malformed")
	ErrStale     = errors.New("wsagent: the workspace agent's answer is not fresh, or not the answer to this question")
	ErrUnknown   = errors.New("wsagent: the workspace agent could not complete its scan")
	ErrHeld      = errors.New("wsagent: an interactive claude in the workspace holds the session or a directory around it")
)

// Answer is the agent's one-line JSON answer.
type Answer struct {
	V       int    `json:"v"`
	Dir     string `json:"dir"`
	Nonce   string `json:"nonce"`
	Verdict string `json:"verdict"`
	Holders int    `json:"holders"`
	At      string `json:"at"`
}

// Agent is the workspace side.
type Agent struct {
	Scan claudecode.HolderScan
	Self int
	Now  func() time.Time
}

// Answer scans for holders of dir and answers.
func (a Agent) Answer(ctx context.Context, dir, nonce string) Answer { return Answer{} }

// Serve is the agent's command: argv is <dir> <nonce>.
func Serve(ctx context.Context, a Agent, argv []string, stdout io.Writer) int { return 0 }

// Channel carries one question to a workspace's agent and returns its raw answer.
type Channel interface {
	Ask(ctx context.Context, dir, nonce string) ([]byte, error)
}

// Check is the Bridge side.
type Check struct {
	Channel Channel
	Now     func() time.Time
	MaxAge  time.Duration
	Timeout time.Duration
	Rand    io.Reader
}

// Holders asks the agent about dir.
func (c Check) Holders(ctx context.Context, dir string) (int, error) { return 0, nil }

func validNonce(n string) bool { return false }
