// Package machine is slice M1.1 of ADR-042 (section 14.7): the closed control calls and the `run` stream between the Bridge (the hub) and one machine (the agent) over a LOOPBACK listener, with a key
// that is provisioned (a file the owner writes, a test): there is no pairing yet (DQ-R2 is open, M1.2). It is off unless `machines.listen` is set.
//
// What it is NOT, said once: no TLS (a loopback listener only; the channel binding of section 3 comes with the TLS listener), no pairing, no address approval (M1.3), no secret or token on the
// link, no consumer in the Bridge's scheduler yet (nothing creates a workspace on a machine). Every frame is one line of JSON of a closed set; a frame outside the set closes the connection.
package machine

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"sync/atomic"
	"time"
)

// Protocol constants: the numbers of ADR-042 section 3 (the 64 KiB frame, the 15 s heartbeat, the 10 s and 8 KiB and 1 KiB and 8 connections before the key is known).
const (
	Version = "cirak-machine/1"

	labelConnect = "cirak-machine-connect-v1"
	labelAttach  = "cirak-machine-attach-v1"

	MaxFrame             = 64 << 10
	HeartbeatEvery       = 15 * time.Second
	HeartbeatLimit       = 45 * time.Second
	PreAuthTimeout       = 10 * time.Second
	MaxHeaderBytes       = 8 << 10
	MaxChallengeBody     = 1 << 10
	MaxConnsPerAddress   = 8
	maxChallenges        = 64
	challengesPerMachine = 4
	maxAuditKeys         = 64
	challengeLife        = 10 * time.Second
	MaxStreams           = 8
	maxList              = 200
)

// The frame types and the calls of the closed set. Anything else closes the connection and is audited.
const (
	tHello     = "hello"
	tHeartbeat = "heartbeat"
	tCall      = "call"
	tAnswer    = "answer"
	tAttach    = "attach"
	tLoad      = "load"

	CallCreate = "create"
	CallStart  = "start"
	CallStop   = "stop"
	CallStatus = "status"
	CallList   = "list"
	CallDelete = "delete"

	KindRun = "run"
)

// Calls is the closed set of control calls of M1.1 (section 11: create, start, stop, status, list, delete).
var Calls = []string{CallCreate, CallStart, CallStop, CallStatus, CallList, CallDelete}

func knownCall(c string) bool {
	for _, k := range Calls {
		if k == c {
			return true
		}
	}
	return false
}

// Closed reasons of this package. A word that reaches a person is one of these or a provider's own closed reason.
const (
	ReasonNoContainerRuntime = "no_container_runtime" // the agent's provider is not the container one (D159: only containers)
	ReasonNotLoopback        = "listen_not_loopback"  // M1.1 listens on loopback only
	ReasonBadArgs            = "bad_args"
	ReasonUnknownCall        = "unknown_call"
	ReasonMachineAway        = "machine_unavailable"
	ReasonTooMany            = "too_many_streams"
	ReasonTooManyCalls       = "too_many_calls"
	ReasonRunNotWired        = "run_not_wired"
	ReasonTimeout            = "machine_timeout"
)

var (
	machineIDRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	hexRE32     = regexp.MustCompile(`^[0-9a-f]{32}$`)
	hexRE128    = regexp.MustCompile(`^[0-9a-f]{128}$`)
	codeRE      = regexp.MustCompile(`^[A-Z_]{1,32}$`)
	reasonRE    = regexp.MustCompile(`^[a-z0-9_]{1,48}$`)
	templateRE  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
)

// ValidMachineID is the shape of a machine's id.
func ValidMachineID(s string) bool { return machineIDRE.MatchString(s) }

// Frame is the one shape of a line on a link. A field not in the closed list of its type is a refusal (DisallowUnknownFields), and Validate says which fields each type may carry.
type Frame struct {
	T         string          `json:"t"`
	ID        uint64          `json:"id,omitempty"`
	Call      string          `json:"call,omitempty"`
	Args      json.RawMessage `json:"args,omitempty"`
	Stream    string          `json:"stream,omitempty"`
	Kind      string          `json:"kind,omitempty"`
	Workspace string          `json:"workspace,omitempty"`
	DeadlineS int             `json:"deadline_s,omitempty"`
	OK        bool            `json:"ok,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	Code      string          `json:"code,omitempty"`
	Reason    string          `json:"reason,omitempty"`
	Version   string          `json:"version,omitempty"`
	Machine   string          `json:"machine,omitempty"`
	Load      *Load           `json:"load,omitempty"`
}

// Direction says who sent a frame.
type Direction int

const (
	FromMachine Direction = iota
	FromServer
)

var errFrame = errors.New("frame outside the closed set")

// Validate is the closed set: the types each side may send and the fields each may carry.
func (f Frame) Validate(d Direction) error {
	only := func(ok bool) error {
		if !ok {
			return errFrame
		}
		return nil
	}
	switch {
	case d == FromMachine && f.T == tHello:
		return only(f.Version == Version && machineIDRE.MatchString(f.Machine) && f.ID == 0 && f.Call == "" && f.Args == nil && f.Stream == "" && f.Kind == "" && f.Workspace == "" && f.DeadlineS == 0 && !f.OK && f.Result == nil && f.Code == "" && f.Reason == "" && f.Load == nil)
	case f.T == tHeartbeat:
		return only(f.ID == 0 && f.Call == "" && f.Args == nil && f.Stream == "" && f.Kind == "" && f.Workspace == "" && f.DeadlineS == 0 && !f.OK && f.Result == nil && f.Code == "" && f.Reason == "" && f.Version == "" && f.Machine == "" && f.Load == nil)
	case d == FromServer && f.T == tCall:
		return only(f.ID != 0 && knownCall(f.Call) && f.Stream == "" && f.Kind == "" && f.Workspace == "" && f.DeadlineS == 0 && !f.OK && f.Result == nil && f.Code == "" && f.Reason == "" && f.Version == "" && f.Machine == "" && f.Load == nil)
	case d == FromServer && f.T == tAttach:
		return only(hexRE32.MatchString(f.Stream) && f.Kind == KindRun && f.Workspace != "" && f.DeadlineS > 0 && f.DeadlineS <= 24*3600 && f.ID == 0 && f.Call == "" && f.Args == nil && !f.OK && f.Result == nil && f.Code == "" && f.Reason == "" && f.Version == "" && f.Machine == "" && f.Load == nil)
	case d == FromMachine && f.T == tLoad:
		return only(f.Load != nil && f.Load.valid() && f.ID == 0 && f.Call == "" && f.Args == nil && f.Stream == "" && f.Kind == "" && f.Workspace == "" && f.DeadlineS == 0 && !f.OK && f.Result == nil && f.Code == "" && f.Reason == "" && f.Version == "" && f.Machine == "")
	case d == FromMachine && f.T == tAnswer:
		if f.Load != nil || f.ID == 0 || f.Call != "" || f.Args != nil || f.Stream != "" || f.Kind != "" || f.Workspace != "" || f.DeadlineS != 0 || f.Version != "" || f.Machine != "" {
			return errFrame
		}
		if f.OK {
			return only(f.Code == "" && f.Reason == "")
		}
		return only(f.Result == nil && codeRE.MatchString(f.Code) && reasonRE.MatchString(f.Reason))
	}
	return errFrame
}

// ReadFrame reads one line (at most MaxFrame bytes: the reader's buffer must be MaxFrame+2) and decodes it strictly. io.EOF is passed on as it is.
func ReadFrame(r *bufio.Reader, d Direction) (Frame, error) {
	line, err := r.ReadSlice('\n')
	if err != nil {
		if errors.Is(err, bufio.ErrBufferFull) {
			return Frame{}, errFrame
		}
		return Frame{}, err
	}
	if len(line) > MaxFrame+1 {
		return Frame{}, errFrame
	}
	if !exactKeys(line, Frame{}) { // the keys exactly as written, none twice (encoding/json would match them without regard to case and take the last of two)
		return Frame{}, errFrame
	}
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	var f Frame
	if err := dec.Decode(&f); err != nil {
		return Frame{}, errFrame
	}
	if _, err := dec.Token(); err != io.EOF {
		return Frame{}, errFrame
	}
	return f, f.Validate(d)
}

// NewReader is the reader of frames: its buffer is one frame and a newline.
func NewReader(r io.Reader) *bufio.Reader { return bufio.NewReaderSize(r, MaxFrame+2) }

func encode(f Frame) ([]byte, error) {
	b, err := json.Marshal(f)
	if err != nil || len(b) > MaxFrame {
		return nil, errFrame
	}
	return append(b, '\n'), nil
}

// connectTranscript is what a machine signs to connect: a fixed label, its own nonce, the server's challenge, its id and the host it dialed (the server refuses a name that is not its own).
func connectTranscript(machine, mnonce, challenge, host string) []byte {
	return []byte(labelConnect + "\x00" + machine + "\x00" + mnonce + "\x00" + challenge + "\x00" + host)
}

// attachTranscript is what a machine signs to open a data stream: the stream id (issued to this session), its id and the session id.
func attachTranscript(stream, machine, session string) []byte {
	return []byte(labelAttach + "\x00" + stream + "\x00" + machine + "\x00" + session)
}

func sign(k ed25519.PrivateKey, msg []byte) string { return hex.EncodeToString(ed25519.Sign(k, msg)) }

func verify(pub ed25519.PublicKey, msg []byte, sigHex string) bool {
	if !hexRE128.MatchString(sigHex) || !ValidPublicKey(pub) { // a small-order key would verify a forged signature of every message
		return false
	}
	sig, err := hex.DecodeString(sigHex)
	if err != nil {
		return false
	}
	edChecks.Add(1)
	return ed25519.Verify(pub, msg, sig)
}

// dummyKey is a valid key nobody holds: an unknown machine id is checked against it, so the check costs the same.
var dummyKey = func() ed25519.PublicKey {
	k := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, ed25519.SeedSize))
	return k.Public().(ed25519.PublicKey)
}()

// edChecks counts the Ed25519 verifications that really ran: a test pins that an unknown id costs one, like a bad signature (review #2255 P3-2).
var edChecks atomic.Int64
