package machine

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"sync"
	"time"
)

// session is the live control stream of one machine.
type session struct {
	h       *Hub
	machine string
	id      string

	mu      sync.Mutex
	conn    net.Conn
	nextID  uint64
	pending map[uint64]chan Frame
	streams map[string]chan *streamConn
	done    chan struct{}
	ready   bool // the machine's hello was read: only then is the session one that calls and streams may use
	once    sync.Once
}

func newSession(h *Hub, machine string) *session {
	return &session{h: h, machine: machine, id: randHex(16), pending: map[uint64]chan Frame{}, streams: map[string]chan *streamConn{}, done: make(chan struct{})}
}

func (s *session) close() {
	s.once.Do(func() {
		close(s.done)
		s.mu.Lock()
		if s.conn != nil {
			_ = s.conn.Close()
		}
		s.mu.Unlock()
		s.h.dropSession(s)
	})
}

func (s *session) send(f Frame) error {
	b, err := encode(f)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn == nil {
		return errors.New("no connection")
	}
	_ = s.conn.SetWriteDeadline(time.Now().Add(PreAuthTimeout))
	_, err = s.conn.Write(b)
	return err
}

// run is the life of the control stream: the machine's hello within the pre-auth time, then frames until the heartbeat is missed, a frame is outside the set or the stream ends.
func (s *session) run(conn net.Conn, br *bufio.Reader) {
	s.mu.Lock()
	s.conn = conn
	s.mu.Unlock()
	defer s.close()
	_ = conn.SetReadDeadline(time.Now().Add(s.h.preAuth))
	hello, err := ReadFrame(br, FromMachine)
	if err != nil || hello.T != tHello || hello.Machine != s.machine {
		s.h.auditNow("frame_refused", s.machine, "hello")
		return
	}
	s.mu.Lock()
	s.ready = true
	s.mu.Unlock()
	s.h.auditNow("machine_connected", s.machine, "")
	go s.heartbeats()
	for {
		_ = conn.SetReadDeadline(time.Now().Add(s.h.hbLimit))
		f, err := ReadFrame(br, FromMachine)
		if err != nil {
			if errors.Is(err, errFrame) {
				s.h.auditNow("frame_refused", s.machine, "frame")
			}
			return
		}
		switch f.T {
		case tHeartbeat, tHello:
			if f.T == tHello {
				s.h.auditNow("frame_refused", s.machine, "second_hello")
				return
			}
		case tAnswer:
			s.mu.Lock()
			ch := s.pending[f.ID]
			delete(s.pending, f.ID)
			s.mu.Unlock()
			if ch == nil { // an answer to nothing: the machine is confused or lying
				s.h.auditNow("frame_refused", s.machine, "answer")
				return
			}
			ch <- f
		}
	}
}

func (s *session) heartbeats() {
	t := time.NewTicker(HeartbeatEvery)
	defer t.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-t.C:
			if s.send(Frame{T: tHeartbeat}) != nil {
				s.close()
				return
			}
		}
	}
}

const callWait = 60 * time.Second

func (s *session) call(ctx context.Context, call string, args any) (json.RawMessage, error) {
	var raw json.RawMessage
	if args != nil {
		b, err := json.Marshal(args)
		if err != nil || len(b) > MaxFrame-512 {
			return nil, &CallError{Code: "INVALID_INPUT", Reason: ReasonBadArgs}
		}
		raw = b
	}
	ch := make(chan Frame, 1)
	s.mu.Lock()
	s.nextID++
	id := s.nextID
	s.pending[id] = ch
	s.mu.Unlock()
	if err := s.send(Frame{T: tCall, ID: id, Call: call, Args: raw}); err != nil {
		s.forget(id)
		return nil, &CallError{Code: "UPSTREAM_FAILURE", Reason: ReasonMachineAway}
	}
	select {
	case f := <-ch:
		if f.OK {
			return f.Result, nil
		}
		return nil, &CallError{Code: f.Code, Reason: f.Reason}
	case <-ctx.Done():
		s.forget(id)
		return nil, ctx.Err()
	case <-time.After(callWait):
		s.forget(id)
		return nil, &CallError{Code: "UPSTREAM_FAILURE", Reason: ReasonTimeout}
	case <-s.done:
		return nil, &CallError{Code: "UPSTREAM_FAILURE", Reason: ReasonMachineAway}
	}
}

func (s *session) forget(id uint64) {
	s.mu.Lock()
	delete(s.pending, id)
	s.mu.Unlock()
}

func (s *session) takeStream(id string) chan *streamConn {
	s.mu.Lock()
	defer s.mu.Unlock()
	ch := s.streams[id]
	delete(s.streams, id) // single use
	return ch
}

func (s *session) openRun(ctx context.Context, workspace string, deadline time.Duration) (net.Conn, error) {
	secs := int(deadline / time.Second)
	if workspace == "" || secs <= 0 || secs > 24*3600 {
		return nil, &CallError{Code: "INVALID_INPUT", Reason: ReasonBadArgs}
	}
	id := randHex(16) // 128 bits, unguessable
	ch := make(chan *streamConn, 1)
	s.mu.Lock()
	if len(s.streams) >= MaxStreams {
		s.mu.Unlock()
		return nil, &CallError{Code: "UPSTREAM_FAILURE", Reason: ReasonTooMany}
	}
	s.streams[id] = ch
	s.mu.Unlock()
	if err := s.send(Frame{T: tAttach, Stream: id, Kind: KindRun, Workspace: workspace, DeadlineS: secs}); err != nil {
		s.takeStream(id)
		return nil, &CallError{Code: "UPSTREAM_FAILURE", Reason: ReasonMachineAway}
	}
	select {
	case c := <-ch:
		return c, nil
	case <-ctx.Done():
	case <-time.After(PreAuthTimeout):
	case <-s.done:
	}
	s.takeStream(id)
	return nil, &CallError{Code: "UPSTREAM_FAILURE", Reason: ReasonTimeout}
}
