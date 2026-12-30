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
	streams map[string]*streamWait
	forgot  []forgotten // ids of calls that were given up (timeout or cancel): a late honest answer to one of them is ignored
	done    chan struct{}
	load    *Load     // NODE-N3: the last report, clamped
	busy    busyTrack // and the busy count that goes with it
	ready   bool      // the machine's hello was read: only then is the session one that calls and streams may use
	once    sync.Once
}

func newSession(h *Hub, machine string) *session {
	return &session{h: h, machine: machine, id: randHex(16), pending: map[uint64]chan Frame{}, streams: map[string]*streamWait{}, done: make(chan struct{})}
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
		case tLoad:
			s.observeLoad(*f.Load)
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
			if ch == nil {
				if s.wasForgotten(f.ID) { // the caller gave up before the machine answered: that is not the machine's fault
					continue
				}
				s.h.auditNow("frame_refused", s.machine, "answer") // an answer to an id never issued: the machine is confused or lying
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

// forgotten is a call that was given up, and when.
type forgotten struct {
	id uint64
	at time.Time
}

// forget gives up a call. Its id is remembered for twice callWait (a machine that answers later than that is wrong), and at most maxForgotten ids at all: the oldest go first when a flood
// of calls fills the list (an honest answer later than that many other given-up calls ends the session, which is acceptable).
func (s *session) forget(id uint64) {
	now := s.h.now()
	s.mu.Lock()
	delete(s.pending, id)
	keep := s.forgot[:0]
	for _, f := range s.forgot {
		if now.Sub(f.at) < 2*callWait {
			keep = append(keep, f)
		}
	}
	s.forgot = append(keep, forgotten{id, now})
	if len(s.forgot) > maxForgotten {
		s.forgot = s.forgot[len(s.forgot)-maxForgotten:]
	}
	s.mu.Unlock()
}

const maxForgotten = 1024

func (s *session) wasForgotten(id uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.h.now()
	for _, f := range s.forgot {
		if f.id == id && now.Sub(f.at) < 2*callWait {
			return true
		}
	}
	return false
}

// streamWait is a data stream that was asked for and has not come: delivery and giving up cannot both win, so a connection that arrives after the caller gave up is closed, not leaked.
type streamWait struct {
	mu   sync.Mutex
	ch   chan *streamConn
	gone bool
}

func newStreamWait() *streamWait { return &streamWait{ch: make(chan *streamConn, 1)} }

// deliver hands the connection to the waiter; false when the waiter has gone.
func (w *streamWait) deliver(c *streamConn) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.gone {
		return false
	}
	w.ch <- c
	return true
}

// abandon ends the wait and closes a connection that was delivered but not taken.
func (w *streamWait) abandon() {
	w.mu.Lock()
	w.gone = true
	w.mu.Unlock()
	select {
	case c := <-w.ch:
		_ = c.Close()
	default:
	}
}

func (s *session) takeStream(id string) *streamWait {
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
	sw := newStreamWait()
	s.mu.Lock()
	if len(s.streams) >= MaxStreams {
		s.mu.Unlock()
		return nil, &CallError{Code: "UPSTREAM_FAILURE", Reason: ReasonTooMany}
	}
	s.streams[id] = sw
	s.mu.Unlock()
	if err := s.send(Frame{T: tAttach, Stream: id, Kind: KindRun, Workspace: workspace, DeadlineS: secs}); err != nil {
		s.takeStream(id)
		return nil, &CallError{Code: "UPSTREAM_FAILURE", Reason: ReasonMachineAway}
	}
	select {
	case c := <-sw.ch:
		return c, nil
	case <-ctx.Done():
	case <-time.After(PreAuthTimeout):
	case <-s.done:
	}
	s.takeStream(id)
	sw.abandon()
	return nil, &CallError{Code: "UPSTREAM_FAILURE", Reason: ReasonTimeout}
}
