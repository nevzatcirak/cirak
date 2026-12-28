package machine

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/nevzatcirak/cirak/internal/projects"
)

// ADR-042 M1.2: the machine's half of pairing (`cirak machine join`). The order is the point: the machine checks the fingerprint of the server's key and the server's signature over the transcript
// of THIS connection (both nonces and the host name it typed) BEFORE it derives anything from the code. A fake server, a relay and a mistyped name get nothing but the machine's own nonce.

// Closed errors of a join: each is a word a person can act on.
var (
	ErrBadJoinInput        = errors.New("join_input")           // the host, code, fingerprint or name is not of its shape
	ErrFingerprintMismatch = errors.New("fingerprint_mismatch") // the server's key is not the one the join command names: nothing derived from the code was sent
	ErrServerSignature     = errors.New("server_signature_bad") // the server's signature over the transcript does not hold: a fake server or a relay; nothing derived from the code was sent
	ErrJoinRefused         = errors.New("join_refused")         // the code is wrong, old, used or burned, or this address is blocked
	ErrNameTaken           = errors.New("name_taken")           // a machine of that name exists or waits
	ErrTooManyPending      = errors.New("too_many_pending")     // the owner has too many machines waiting
	ErrApprovalDenied      = errors.New("approval_denied")      // the owner said no
	ErrApprovalExpired     = errors.New("approval_expired")     // nobody approved it in time
	ErrAlreadyJoined       = errors.New("already_joined")       // the state directory holds a machine's identity
	ErrNoJoined            = errors.New("not_joined")           // the state directory holds none
	ErrJoinedFile          = errors.New("machine_state_file")   // the identity file cannot be read as it must be
	maxJoinReply           = int64(1 << 10)
	maxWaitErrors          = 5 // network errors in a row that a wait goes on through
	joinHostRE             = regexp.MustCompile(`^[A-Za-z0-9._:\[\]-]{1,260}$`)
)

// JoinOptions is a join. Host is the name the person typed (with its port, if the join command has one): it is what the server's signature covers. Dial is where to connect, when that is not Host (an SSH
// tunnel to the loopback listener, DQ-A4's option (a)); it must be a loopback address in M1.
type JoinOptions struct {
	Host, Dial, Code, Fingerprint, Name string
	Poll                                time.Duration // how often to ask whether the owner approved (default 2 s)
	Wait                                time.Duration // how long to wait for the approval (default PendingLife)
	DialFunc                            func(ctx context.Context, addr string) (net.Conn, error)
	// OnPending is told, once the code is accepted, the fingerprint of the key this machine made: the owner compares it with the one the server shows.
	OnPending func(name, keyFingerprint string)
}

// Joined is a machine's identity after an approved join.
type Joined struct {
	ID          string
	Key         ed25519.PrivateKey
	Server      ed25519.PublicKey
	Host        string
	Fingerprint string // the server key's
}

type joinClient struct {
	o    JoinOptions
	dial string
	hc   *http.Client
}

// ValidJoinHost says whether a host (a name or an address, with an optional port) is of the shape the join command carries; the Bridge's `machines.host` is checked with it.
func ValidJoinHost(h string) bool { return joinHostRE.MatchString(h) }

func (c *joinClient) post(ctx context.Context, path string, in any) (int, []byte, error) {
	b, _ := json.Marshal(in)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+c.dial+path, bytes.NewReader(b))
	if err != nil {
		return 0, nil, err
	}
	req.Host = c.o.Host // the name the person typed: it is in the signed transcript, and the server refuses a name that is not its own
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.hc.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxJoinReply+1))
	if err != nil || int64(len(body)) > maxJoinReply {
		return 0, nil, errors.New("join: the server's answer is too long")
	}
	return resp.StatusCode, body, nil
}

// Join pairs this machine with a server and returns the identity once the owner approved it. Nothing is written here: the caller saves the result (SaveJoined).
func Join(ctx context.Context, o JoinOptions) (Joined, error) {
	if !joinHostRE.MatchString(o.Host) || !ValidFingerprint(o.Fingerprint) || !machineIDRE.MatchString(o.Name) {
		return Joined{}, ErrBadJoinInput
	}
	code, ok := ParseCode(o.Code)
	if !ok {
		return Joined{}, ErrBadJoinInput
	}
	dial := o.Dial
	if dial == "" {
		dial = o.Host
	}
	if !loopbackAddr(dial) {
		return Joined{}, ErrNotLoopback
	}
	if o.Poll <= 0 {
		o.Poll = 2 * time.Second
	}
	if o.Wait <= 0 {
		o.Wait = PendingLife
	}
	dialFn := o.DialFunc
	if dialFn == nil {
		dialFn = func(ctx context.Context, addr string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "tcp", addr)
		}
	}
	c := &joinClient{o: o, dial: dial, hc: &http.Client{Timeout: PreAuthTimeout, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return dialFn(ctx, dial) }, DisableKeepAlives: true}}}

	// 1. hello: the machine's nonce goes out; nothing derived from the code does
	var nb [16]byte
	_, _ = rand.Read(nb[:])
	mnonce := hex.EncodeToString(nb[:])
	st, body, err := c.post(ctx, "/v1/pair/hello", map[string]string{"nonce": mnonce})
	if err != nil || st != http.StatusOK {
		return Joined{}, ErrJoinRefused
	}
	var hello struct {
		ServerKey string `json:"server_key"`
		Nonce     string `json:"nonce"`
		Sig       string `json:"sig"`
	}
	if !strictJSON(body, &hello) || !hexRE64.MatchString(hello.ServerKey) || !hexRE32.MatchString(hello.Nonce) || !hexRE128.MatchString(hello.Sig) {
		return Joined{}, ErrServerSignature
	}
	srvB, _ := hex.DecodeString(hello.ServerKey)
	srv := ed25519.PublicKey(srvB)
	if !FingerprintEqual(Fingerprint(srv), o.Fingerprint) {
		return Joined{}, ErrFingerprintMismatch
	}
	if !verify(srv, joinTranscript(mnonce, hello.Nonce, o.Host), hello.Sig) {
		return Joined{}, ErrServerSignature
	}

	// 2. join: only now is anything derived from the code
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return Joined{}, err
	}
	pubHex := hex.EncodeToString(pub)
	req := joinRequest{NS: hello.Nonce, KID: CodeID(code), Pub: pubHex, Name: o.Name,
		Proof: joinProof(ProofKey(code), mnonce, hello.Nonce, o.Host, pubHex, o.Name), PSig: sign(priv, ownTranscript(mnonce, hello.Nonce, o.Host, pubHex, o.Name))}
	st, body, err = c.post(ctx, "/v1/pair/join", req)
	if err != nil {
		return Joined{}, ErrJoinRefused
	}
	switch st {
	case http.StatusOK:
	case http.StatusConflict:
		return Joined{}, ErrNameTaken
	case http.StatusTooManyRequests:
		if bytes.Contains(body, []byte("too_many_pending")) {
			return Joined{}, ErrTooManyPending
		}
		return Joined{}, ErrJoinRefused
	default:
		return Joined{}, ErrJoinRefused
	}
	var pend struct {
		Pending  string `json:"pending"`
		ExpiresS int    `json:"expires_s"`
	}
	if !strictJSON(body, &pend) || !hexRE32.MatchString(pend.Pending) {
		return Joined{}, ErrJoinRefused
	}
	if o.OnPending != nil {
		o.OnPending(o.Name, Fingerprint(pub))
	}

	// 3. wait for the owner's last approval by name
	deadline := time.Now().Add(o.Wait)
	failed := 0
	for {
		st, body, err = c.post(ctx, "/v1/pair/wait", map[string]string{"pending": pend.Pending})
		if err != nil && ctx.Err() == nil && failed < maxWaitErrors { // one transient network error does not end a join the owner is about to approve (review #2290 P3-2)
			failed++
			select {
			case <-ctx.Done():
				return Joined{}, ctx.Err()
			case <-time.After(o.Poll):
			}
			continue
		}
		if err != nil || st != http.StatusOK {
			return Joined{}, ErrJoinRefused
		}
		failed = 0
		var w struct {
			State string `json:"state"`
		}
		if !strictJSON(body, &w) {
			return Joined{}, ErrJoinRefused
		}
		switch w.State {
		case stateApproved:
			return Joined{ID: o.Name, Key: priv, Server: srv, Host: o.Host, Fingerprint: o.Fingerprint}, nil
		case stateDenied:
			return Joined{}, ErrApprovalDenied
		case stateExpired:
			return Joined{}, ErrApprovalExpired
		case statePending:
		default:
			return Joined{}, ErrJoinRefused
		}
		if time.Now().After(deadline) {
			return Joined{}, ErrApprovalExpired
		}
		select {
		case <-ctx.Done():
			return Joined{}, ctx.Err()
		case <-time.After(o.Poll):
		}
	}
}

// the identity file of a joined machine: `machine.json` in the state directory, 0600, the seed of its key and the key it pinned.
type joinedFile struct {
	ID        string `json:"id"`
	Host      string `json:"host"`
	ServerKey string `json:"server_key"`
	Seed      string `json:"seed"`
}

const joinedName = "machine.json"

// PreflightJoined says, BEFORE a join is tried, whether this state directory can take an identity afterwards: it is made (0700) if absent and must be private and the user's own, and no identity file may be
// there already (readable or not).
func PreflightJoined(dir string) (err error) {
	_, statErr := os.Lstat(dir)
	made := errors.Is(statErr, os.ErrNotExist)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return ErrJoinedFile
	}
	defer func() {
		if err != nil && made {
			_ = os.Remove(dir) // a directory this call made and then refused is taken away again; only an empty one goes (review #2301 nit)
		}
	}()
	path := filepath.Join(dir, joinedName)
	if _, err := os.Lstat(path); err == nil {
		return ErrAlreadyJoined // whatever it is: readable or not, it is not replaced
	} else if !errors.Is(err, os.ErrNotExist) {
		return ErrJoinedFile
	}
	if err := projects.CheckCredentialDir(path, "the machine's state directory"); err != nil {
		return ErrJoinedFile
	}
	return nil
}

// SaveJoined writes the identity into dir (made 0700 if absent), 0600, and never over an existing one.
func SaveJoined(dir string, j Joined) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return ErrJoinedFile
	}
	if err := projects.CheckCredentialDir(filepath.Join(dir, joinedName), "the machine's state directory"); err != nil {
		return ErrJoinedFile // private, the user's own, and every ancestor too (review #2289 P3-2)
	}
	b, _ := json.Marshal(joinedFile{ID: j.ID, Host: j.Host, ServerKey: hex.EncodeToString(j.Server), Seed: hex.EncodeToString(j.Key.Seed())})
	f, err := os.OpenFile(filepath.Join(dir, joinedName), os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return ErrAlreadyJoined
		}
		return ErrJoinedFile
	}
	if _, err := f.Write(append(b, '\n')); err != nil || f.Sync() != nil || f.Close() != nil {
		_ = os.Remove(filepath.Join(dir, joinedName))
		return ErrJoinedFile
	}
	return nil
}

// LoadJoined reads the identity from dir: a regular file of the user's own with no group or other bit.
func LoadJoined(dir string) (Joined, error) {
	path := filepath.Join(dir, joinedName)
	li, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return Joined{}, ErrNoJoined
	}
	if err != nil || !li.Mode().IsRegular() || projects.CheckCredentialFile(path, "the machine's identity file") != nil { // regular, the user's own, 0600, one link, private ancestors
		return Joined{}, ErrJoinedFile
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return Joined{}, ErrJoinedFile
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 4<<10))
	if err != nil {
		return Joined{}, ErrJoinedFile
	}
	var jf joinedFile
	if !strictJSON(b, &jf) || !machineIDRE.MatchString(jf.ID) || !joinHostRE.MatchString(jf.Host) {
		return Joined{}, ErrJoinedFile
	}
	srv, e1 := hex.DecodeString(jf.ServerKey)
	seed, e2 := hex.DecodeString(strings.TrimSpace(jf.Seed))
	if e1 != nil || e2 != nil || len(srv) != ed25519.PublicKeySize || len(seed) != ed25519.SeedSize || !ValidPublicKey(ed25519.PublicKey(srv)) {
		return Joined{}, ErrJoinedFile
	}
	return Joined{ID: jf.ID, Key: ed25519.NewKeyFromSeed(seed), Server: ed25519.PublicKey(srv), Host: jf.Host, Fingerprint: Fingerprint(ed25519.PublicKey(srv))}, nil
}
