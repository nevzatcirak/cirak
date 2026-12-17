package mcp

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
)

// D70 (task #1124): the native transcript of a Claude session, at the MCP layer. The adapter (internal/claudewire) reads the tail of ONE admitted transcript, read-only, bounded and
// redacted; this file turns it into two things: a history answer for a session the Bridge did not run, and the waiting_for_input state with its question. Nothing here sends,
// interrupts, spawns or answers: it is all reads.

// waitingForInputWord is the additive session state of a Claude session that waits for an answer. It is not waiting_for_permission: that state is one Cirak can answer through
// reply_permission, and this question is not one it can or does answer.
const waitingForInputWord = "waiting_for_input"

// stateFilterEnum is the closed set of the `state` input of the listing tools.
func stateFilterEnum() []any {
	return []any{"idle", "running", "waiting_for_permission", waitingForInputWord, activeWord, "unknown"}
}

// activeWord is the additive session state of a Claude session that is working without the Bridge running it (task #1237): a session started in a terminal. The adapter can only
// say idle for it (no guard, no child of this Bridge), so the native transcript decides: it changed within the live window and its newest record is not a finished assistant turn.
// waiting_for_input wins over it and a run of this Bridge is `running`; this word is only ever a refinement of `idle`.
const activeWord = "active"

// defaultActiveWindow is liveness.no_progress_s's default (ADR-017 A2.6): the transcript must have changed this recently.
const defaultActiveWindow = 120 * time.Second

func (s *Server) activeWindow() time.Duration {
	if s.ClaudeActiveWindow > 0 {
		return s.ClaudeActiveWindow
	}
	return defaultActiveWindow
}

// claudeActive reports whether a native tail read at now shows a session that is working: its modification time (the fstat of the open file) is inside the window, and the newest
// record is not a finished assistant turn (a prompt, a tool call or a tool result is: the model still owes the next step). No records, no modification time or one in the future
// beyond the window cannot be shown to be live, so they are not active. Nothing here reads more than the tail the waiting check already reads.
func (s *Server) claudeActive(tl claudecode.Tail, now time.Time) bool {
	if tl.MTime.IsZero() || len(tl.Records) == 0 {
		return false
	}
	age := now.Sub(tl.MTime)
	w := s.activeWindow()
	if age >= w || age <= -w {
		return false
	}
	last := tl.Records[len(tl.Records)-1]
	return !(last.Role == "assistant" && last.Kind == "text")
}

// claudeLastActivity is the later of the listing's modification time and the native read's (the file may have changed since the listing).
func claudeLastActivity(sess claudecode.Session, tl claudecode.Tail, ok bool) time.Time {
	var t time.Time
	if sess.Admitted != nil {
		t = sess.Admitted.MTime
	}
	if ok && tl.MTime.After(t) {
		t = tl.MTime
	}
	return t
}

// claudeNativeTail is the optional capability of the Claude adapter (the production harness has it). The Admitted chain is re-checked by the adapter before it opens the file.
type claudeNativeTail interface {
	NativeTail(ctx context.Context, adm claudecode.Admitted, now time.Time) (claudecode.Tail, error)
}

const (
	nativeTTL     = 3 * time.Second // one read of a transcript is reused for this long
	nativeMax     = 128             // the cache never holds more than this many transcripts
	nativeTimeout = 3 * time.Second // one read is bounded
)

type nativeKey struct {
	path  string
	mtime time.Time
}

type nativeEntry struct {
	tail claudecode.Tail
	ok   bool
	at   time.Time
}

func (s *Server) nativeClock() time.Time {
	if s.nativeNow != nil {
		return s.nativeNow()
	}
	return time.Now()
}

// claudeNative returns the native tail of a session that was admitted by root (it carries the resolved transcript). ok is false for every session it cannot or may not read:
// an explicit-list session (no admitted transcript), an adapter without the capability, a refused or failing read. A read is cached per (transcript, modification time) for
// nativeTTL, so a list refresh does not read the same file again; a changed modification time is read at once.
func (s *Server) claudeNative(ctx context.Context, sess claudecode.Session) (claudecode.Tail, bool) {
	nt, capable := s.Claude.(claudeNativeTail)
	if !capable || sess.Admitted == nil || sess.Admitted.Transcript == "" {
		return claudecode.Tail{}, false
	}
	key := nativeKey{path: sess.Admitted.Transcript, mtime: sess.Admitted.MTime}
	now := s.nativeClock()
	s.nativeMu.Lock()
	if e, hit := s.nativeCache[key]; hit && now.Sub(e.at) < nativeTTL && !now.Before(e.at) {
		s.nativeMu.Unlock()
		return e.tail, e.ok
	}
	s.nativeMu.Unlock()
	rctx, cancel := context.WithTimeout(ctx, nativeTimeout)
	defer cancel()
	tl, err := nt.NativeTail(rctx, *sess.Admitted, now)
	ok := err == nil
	if !ok {
		tl = claudecode.Tail{}
	}
	s.nativeMu.Lock()
	if s.nativeCache == nil || len(s.nativeCache) >= nativeMax {
		s.nativeCache = map[nativeKey]nativeEntry{}
	}
	s.nativeCache[key] = nativeEntry{tail: tl, ok: ok, at: now}
	s.nativeMu.Unlock()
	return tl, ok
}

func waitingView(w claudecode.Waiting, now time.Time) *WaitingInput {
	out := &WaitingInput{Question: w.Question, AgeSeconds: int64(w.Age(now) / time.Second), Source: "native_transcript"}
	if !w.At.IsZero() {
		out.AskedAt = w.At.UTC().Format(time.RFC3339)
	}
	return out
}

// nativeHistory renders the tail as a history page: the newest `limit` records, text only by default. The parts are small and fixed in shape: text; a tool use (its name and id, and
// for the question its redacted text); a tool result (its id, and its text only with parts=all).
func nativeHistory(session string, tl claudecode.Tail, limit int, textOnly bool) History {
	recs := tl.Records
	if limit > 0 && len(recs) > limit {
		recs = recs[len(recs)-limit:]
	}
	msgs := make([]opencode.Message, 0, len(recs))
	for i, r := range recs {
		part := map[string]any{"type": r.Kind}
		switch r.Kind {
		case "text":
			part["text"] = r.Text
		case "tool_use":
			part["name"], part["id"] = r.Tool, r.ToolUseID
			if r.Text != "" {
				part["text"] = r.Text
			}
		case "tool_result":
			part["tool_use_id"] = r.ToolUseID
			if !textOnly {
				part["text"] = r.Text
			}
		}
		raw, _ := json.Marshal(part)
		m := opencode.Message{Parts: []json.RawMessage{raw}}
		m.Info.ID = "nat_" + strconv.Itoa(i)
		m.Info.Role = r.Role
		m.Info.SessionID = session
		if !r.At.IsZero() {
			m.Info.Time.Created = r.At.UnixMilli()
		}
		msgs = append(msgs, m)
	}
	complete, truncated := false, tl.Truncated || len(recs) < len(tl.Records)
	h := History{Messages: msgs, Source: "native_transcript", HistoryComplete: &complete, HistoryTruncated: &truncated}
	if len(tl.Records) > 0 && !tl.Records[0].At.IsZero() {
		t := tl.Records[0].At.UTC()
		h.FirstRecordedAt = &t
	}
	return h
}
