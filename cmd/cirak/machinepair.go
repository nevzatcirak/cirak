package main

// ADR-042 M1.2b (task #2300): the Bridge's side of pairing. The pair socket is a Unix socket of the service user (admin.Listen: a private directory, mode 0600, the same checks as the admin socket)
// that serves ONE closed request per connection: make a code, list the machines that wait, approve one (name AND the full fingerprint of the entry that was shown: D164), deny one, remove one, end the
// live codes. It is the only way to approve a machine; the console page is M1.4. The code is returned once to the person who asked and is never logged; nothing here reads a configuration file.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"os"
	"sync"
	"time"

	"github.com/nevzatcirak/cirak/internal/admin"
	"github.com/nevzatcirak/cirak/internal/machine"
	"github.com/nevzatcirak/cirak/internal/owner"
)

const (
	pairOpCode    = "code"
	pairOpPending = "pending"
	pairOpApprove = "approve"
	pairOpDeny    = "deny"
	pairOpRevoke  = "revoke"
	pairOpCancel  = "cancel"

	pairRequestMax  = 1 << 10
	pairMaxConns    = 8
	pairReadDefault = 5 * time.Second
	pairConnLife    = 15 * time.Second
)

// pairReadLife is how long a connection may take to send its one request; a variable only so a test can shorten it (its default is pinned).
var pairReadLife = pairReadDefault

// pairReq is the one request: an operation and, for approve, deny and revoke, the machine's name, and for approve the full fingerprint of the entry that was shown.
type pairReq struct {
	Op          string `json:"op"`
	Name        string `json:"name,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
}

type pairWaiting struct {
	Name        string `json:"name"`
	Fingerprint string `json:"fingerprint"`
	Short       string `json:"short"`
	Expires     string `json:"expires"`
}

// pairResp is the answer: Error is a closed word (the library's machines_* words, or pair_*), never free text.
type pairResp struct {
	OK        bool          `json:"ok"`
	Error     string        `json:"error,omitempty"`
	Code      string        `json:"code,omitempty"`
	Expires   string        `json:"expires,omitempty"`
	Host      string        `json:"host,omitempty"`
	ServerKey string        `json:"server_key,omitempty"`
	Waiting   []pairWaiting `json:"waiting,omitempty"`
	Count     int           `json:"count,omitempty"`
}

// pairService is what the socket calls: the pairing of the hub, the host name of the join command and the fingerprint of the server key.
type pairService struct {
	p         *machine.Pairing
	host      string
	serverKey string
}

func pairFail(word string) pairResp { return pairResp{Error: word} }

// word turns a library error into its closed word; anything it does not know is pair_failed (the detail is not sent).
func pairWord(err error) string {
	for _, e := range []error{machine.ErrTooManyCodes, machine.ErrNoPending, machine.ErrNoMachine, machine.ErrApproveKey, machine.ErrPairRegistry, machine.ErrRegistryFull, machine.ErrMachineKnown, owner.ErrNotSupported} {
		if errors.Is(err, e) {
			return e.Error()
		}
	}
	return "pair_failed"
}

// handle runs one request. Every field a request does not take must be empty; a name and a fingerprint must be of their shapes before the pairing is touched.
func (s *pairService) handle(req pairReq) pairResp {
	own := owner.Fixed
	switch req.Op {
	case pairOpCode, pairOpPending, pairOpCancel:
		if req.Name != "" || req.Fingerprint != "" {
			return pairFail("pair_bad_request")
		}
	case pairOpDeny, pairOpRevoke:
		if !machine.ValidMachineID(req.Name) || req.Fingerprint != "" {
			return pairFail("pair_bad_request")
		}
	case pairOpApprove:
		if !machine.ValidMachineID(req.Name) || !machine.ValidFingerprint(req.Fingerprint) {
			return pairFail("pair_bad_request")
		}
	default:
		return pairFail("pair_bad_request")
	}
	switch req.Op {
	case pairOpCode:
		code, exp, err := s.p.NewCode(own)
		if err != nil {
			return pairFail(pairWord(err))
		}
		return pairResp{OK: true, Code: code, Expires: exp.UTC().Format(time.RFC3339), Host: s.host, ServerKey: s.serverKey}
	case pairOpPending:
		var w []pairWaiting
		for _, p := range s.p.Pending(own) {
			w = append(w, pairWaiting{Name: p.Name, Fingerprint: p.Fingerprint, Short: p.Short, Expires: p.Expires.UTC().Format(time.RFC3339)})
		}
		return pairResp{OK: true, Waiting: w}
	case pairOpApprove:
		if err := s.p.Approve(own, req.Name, req.Fingerprint); err != nil {
			return pairFail(pairWord(err))
		}
	case pairOpDeny:
		if err := s.p.Deny(own, req.Name); err != nil {
			return pairFail(pairWord(err))
		}
	case pairOpRevoke:
		if err := s.p.Revoke(own, req.Name); err != nil {
			return pairFail(pairWord(err))
		}
	case pairOpCancel:
		n, err := s.p.CancelCodes(own)
		if err != nil {
			return pairFail(pairWord(err))
		}
		return pairResp{OK: true, Count: n}
	}
	return pairResp{OK: true}
}

// pairSocket is the open socket.
type pairSocket struct {
	ln   net.Listener
	wg   sync.WaitGroup
	slot chan struct{}
}

// pairSocketKey is the key of the socket openPairSocket opens (its path is given by the plan). TestEverySocketOfTheBridgeIsProbedAtTheStart reads it from here and
// requires it in liveSocketKeys, so a second start is stopped by a live pair socket.
var pairSocketKey = envMachinesPairSocket

// openPairSocket opens the socket and serves it. The file is the service user's and 0600 in a 0700 directory of theirs (admin.Listen refuses anything else).
func openPairSocket(path string, s *pairService) (*pairSocket, error) {
	ln, err := admin.Listen(path, os.Geteuid())
	if err != nil {
		return nil, err
	}
	ps := &pairSocket{ln: ln, slot: make(chan struct{}, pairMaxConns)}
	ps.wg.Add(1)
	go func() {
		defer ps.wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			select {
			case ps.slot <- struct{}{}:
			default:
				_ = c.Close() // all the slots are in use: the connection is dropped, not queued
				continue
			}
			ps.wg.Add(1)
			go func() {
				defer ps.wg.Done()
				defer func() { <-ps.slot }()
				serveOnePair(c, s)
			}()
		}
	}()
	return ps, nil
}

// Close stops the socket and waits for the requests in progress. Safe on nil.
func (p *pairSocket) Close() {
	if p == nil {
		return
	}
	_ = p.ln.Close()
	p.wg.Wait()
}

func serveOnePair(c net.Conn, s *pairService) {
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(pairReadLife))
	b, err := io.ReadAll(io.LimitReader(c, pairRequestMax+1))
	if err != nil || len(b) > pairRequestMax {
		reply(c, pairFail("pair_bad_request"))
		return
	}
	var req pairReq
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || dec.More() {
		reply(c, pairFail("pair_bad_request"))
		return
	}
	resp := s.handle(req)
	out := "ok"
	if !resp.OK {
		out = resp.Error
	}
	log.Printf("machines pair socket: op=%s outcome=%s %s=%s", pairLogOp(req.Op), out, owner.Key, owner.Fixed) // never the code, the name's key or the fingerprint
	reply(c, resp)
}

// pairLogOp is the operation as it is logged: a known one by its name, any other as the word "unknown" (FIX-2308, #2321 P3-1: a newline or a long text in "op" never reaches the log).
func pairLogOp(op string) string {
	switch op {
	case pairOpCode, pairOpPending, pairOpApprove, pairOpDeny, pairOpRevoke, pairOpCancel:
		return op
	}
	return "unknown"
}

func reply(c net.Conn, r pairResp) {
	_ = c.SetWriteDeadline(time.Now().Add(pairConnLife))
	_ = json.NewEncoder(c).Encode(r)
}

// callPairSocket is the client: one request, one answer.
func callPairSocket(ctx context.Context, path string, req pairReq) (pairResp, error) {
	var d net.Dialer
	c, err := d.DialContext(ctx, "unix", path)
	if err != nil {
		return pairResp{}, errors.New("the pair socket cannot be reached (is the Bridge running with machines.pair_socket set, and are you the service user?)")
	}
	defer c.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = c.SetDeadline(dl)
	}
	b, _ := json.Marshal(req)
	if _, err := c.Write(b); err != nil {
		return pairResp{}, errors.New("the pair socket did not take the request")
	}
	if uc, ok := c.(*net.UnixConn); ok {
		_ = uc.CloseWrite() // the server reads to the end of the request
	}
	var r pairResp
	if err := json.NewDecoder(io.LimitReader(c, 64<<10)).Decode(&r); err != nil {
		return pairResp{}, errors.New("the pair socket gave no answer")
	}
	return r, nil
}
