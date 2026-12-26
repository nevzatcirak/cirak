// Package wsagent is ADR-038 A1 slice AG1 (D86 item 2, DESIGN-QUESTION 1): the single-writer holder scan and the attached-human signal run IN the
// workspace, by the workspace agent, because the host's scan cannot see a container's processes (subordinate uids, another mount namespace).
//
// The agent side (Agent, Serve) is the same claudecode.HolderScan with the same rules (the same-uid filter, the family match, the node command line,
// the D82 comm rule, never environ) over the /proc of the workspace's own PID and mount namespaces; it answers none, found or unknown. The Bridge side
// (Check) asks with a fresh nonce over the agent channel and refuses (fails closed) on no answer, a malformed answer, a stale or replayed answer, or
// an "unknown": Claude in a workspace does not start without a fresh "none".
package wsagent

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"path"
	"strings"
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

// Answer is the agent's one-line JSON answer: the question it answers (dir and nonce, echoed), the verdict, the number of holders (only with
// "found", at least one) and the agent's time. It carries no pid, path, command line or process name.
type Answer struct {
	V       int    `json:"v"`
	Dir     string `json:"dir"`
	Nonce   string `json:"nonce"`
	Verdict string `json:"verdict"`
	Holders int    `json:"holders"`
	At      string `json:"at"`
}

// Agent is the workspace side: the shared single-writer scan over the workspace's own /proc. Self is the agent's own pid (it runs from the
// family directory of Cirak's volume, so it would otherwise match itself).
type Agent struct {
	Scan claudecode.HolderScan
	Self int
	Now  func() time.Time
}

// Answer scans for holders of dir. An incomplete or unavailable scan is "unknown", never "none".
func (a Agent) Answer(ctx context.Context, dir, nonce string) Answer {
	now := time.Now
	if a.Now != nil {
		now = a.Now
	}
	ans := Answer{V: Version, Dir: dir, Nonce: nonce, Verdict: VerdictUnknown}
	pids, err := a.Scan.HolderPIDs(ctx, dir, map[int]bool{a.Self: true})
	switch {
	case err != nil:
	case len(pids) > 0:
		ans.Verdict, ans.Holders = VerdictFound, min(len(pids), MaxHolders)
	default:
		ans.Verdict = VerdictNone
	}
	ans.At = now().UTC().Format(time.RFC3339Nano)
	return ans
}

// Serve is the agent's command: argv is exactly <dir> <nonce>, dir an absolute clean path and nonce 32 lower-case hex digits. It writes one JSON line
// and returns 0, or writes nothing and returns 125 for any other question.
func Serve(ctx context.Context, a Agent, argv []string, stdout io.Writer) int {
	if len(argv) != 2 || !validDir(argv[0]) || !validNonce(argv[1]) || stdout == nil {
		return 125
	}
	b, err := json.Marshal(a.Answer(ctx, argv[0], argv[1]))
	if err != nil {
		return 125
	}
	if _, err := stdout.Write(append(b, '\n')); err != nil {
		return 125
	}
	return 0
}

// VersionLine is what `cirak-ws-agent --version` prints: the start-time probe of an enabled app (ADR-038 A1 VP1).
const VersionLine = "cirak-ws-agent 1"

// ClaudeFamily is the holder-scan family of a workspace: the ONE FILE of the Claude CLI on the volume (D93 item 3: a family may be one file, never a directory such as bin/).
// HOTFIX-HOLDER (#1930): the family was the whole directory bin/, which holds cirak-ws-run too, and the container's own main process (`cirak-ws-run idle`, same uid) and every
// run wrapper and relay counted as a Claude holder in every workspace, always. appsMount is the mount of the volume (/opt/cirak).
func ClaudeFamily(appsMount string) []string {
	return []string{strings.TrimSuffix(appsMount, "/") + "/bin/claude"}
}

// Main is the agent binary's whole command line: `--version`, or `holders <dir> <nonce>` (Serve). Anything else writes nothing and returns 125.
func Main(argv []string, stdout io.Writer, a Agent) int {
	if len(argv) == 1 && argv[0] == "--version" && stdout != nil {
		if _, err := io.WriteString(stdout, VersionLine+"\n"); err != nil {
			return 125
		}
		return 0
	}
	if len(argv) >= 1 && argv[0] == "holders" {
		return Serve(context.Background(), a, argv[1:], stdout)
	}
	return 125
}

// Channel carries one question to a workspace's agent and returns its raw answer (the agent's stdout). An error, a non-zero exit included, is no
// answer whatever the bytes say.
type Channel interface {
	Ask(ctx context.Context, dir, nonce string) ([]byte, error)
}

// Check is the Bridge side. Now is the Bridge's clock, MaxAge (default DefaultMaxAge) how far the answer's time may be from it, Timeout (default
// DefaultTimeout) the bound of one question, Rand (default crypto/rand) the nonce's source.
type Check struct {
	Channel Channel
	Now     func() time.Time
	MaxAge  time.Duration
	Timeout time.Duration
	Rand    io.Reader
}

// Holders asks the agent about dir and returns nil only on a fresh, well-formed "none" to this question. "found" is ErrHeld with the count; every
// other outcome refuses: ErrNoAnswer, ErrMalformed, ErrStale or ErrUnknown.
func (c Check) Holders(ctx context.Context, dir string) (int, error) {
	if !validDir(dir) {
		return 0, ErrMalformed
	}
	if c.Channel == nil {
		return 0, ErrNoAnswer
	}
	r := c.Rand
	if r == nil {
		r = rand.Reader
	}
	var nb [16]byte
	if _, err := io.ReadFull(r, nb[:]); err != nil {
		return 0, ErrNoAnswer
	}
	nonce := hex.EncodeToString(nb[:])
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	qctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	raw, err := c.Channel.Ask(qctx, dir, nonce)
	if err != nil || len(raw) == 0 || qctx.Err() != nil {
		return 0, ErrNoAnswer
	}
	a, err := parse(raw)
	if err != nil {
		return 0, err
	}
	if a.Dir != dir {
		return 0, ErrMalformed
	}
	if a.Nonce != nonce {
		return 0, ErrStale
	}
	now := time.Now
	if c.Now != nil {
		now = c.Now
	}
	maxAge := c.MaxAge
	if maxAge <= 0 {
		maxAge = DefaultMaxAge
	}
	at, _ := time.Parse(time.RFC3339Nano, a.At)
	if d := now().Sub(at); d > maxAge || d < -maxAge {
		return 0, ErrStale
	}
	switch a.Verdict {
	case VerdictNone:
		return 0, nil
	case VerdictFound:
		return a.Holders, ErrHeld
	}
	return 0, ErrUnknown
}

// parse is the strict reader of one answer: at most MaxAnswer bytes, one compact JSON object and an optional final newline, exactly the six keys
// (case included), no duplicate key, every field present, a known version and verdict, a count that agrees with the verdict, a valid time.
func parse(raw []byte) (Answer, error) {
	var a Answer
	if len(raw) > MaxAnswer {
		return a, ErrMalformed
	}
	body := bytes.TrimSuffix(raw, []byte("\n"))
	var compact bytes.Buffer
	if !json.Valid(body) || json.Compact(&compact, body) != nil || !bytes.Equal(compact.Bytes(), body) {
		return a, ErrMalformed // nothing outside the compact object but one final newline (review #1408 P3-3)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(body, &keys); err != nil || keys == nil || len(keys) != len(answerKeys) || dupKey(body) {
		return a, ErrMalformed
	}
	for _, k := range answerKeys { // exact case: encoding/json matches a key without case, so "Verdict" would stand in for "verdict" (review #1408 P2-1)
		if _, ok := keys[k]; !ok {
			return a, ErrMalformed
		}
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&a); err != nil || dec.More() {
		return a, ErrMalformed
	}
	if a.V != Version || !validDir(a.Dir) || !validNonce(a.Nonce) {
		return a, ErrMalformed
	}
	switch {
	case a.Verdict == VerdictFound && a.Holders >= 1 && a.Holders <= MaxHolders:
	case (a.Verdict == VerdictNone || a.Verdict == VerdictUnknown) && a.Holders == 0:
	default:
		return a, ErrMalformed
	}
	if _, err := time.Parse(time.RFC3339Nano, a.At); err != nil {
		return a, ErrMalformed
	}
	return a, nil
}

// answerKeys are the answer's keys, exactly (with their case).
var answerKeys = []string{"v", "dir", "nonce", "verdict", "holders", "at"}

// dupKey reports a key that occurs twice in the top-level object (encoding/json keeps the last one silently).
func dupKey(body []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(body))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return true
	}
	seen := map[string]bool{}
	for dec.More() {
		t, err := dec.Token()
		k, ok := t.(string)
		if err != nil || !ok || seen[k] {
			return true
		}
		seen[k] = true
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return true
		}
	}
	return false
}

// validDir is an absolute, clean path with no control character.
func validDir(d string) bool {
	if !path.IsAbs(d) || path.Clean(d) != d {
		return false
	}
	for _, r := range d {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// validNonce is 32 lower-case hex digits.
func validNonce(n string) bool {
	if len(n) != 32 {
		return false
	}
	for _, r := range n {
		if !('0' <= r && r <= '9' || 'a' <= r && r <= 'f') {
			return false
		}
	}
	return true
}
