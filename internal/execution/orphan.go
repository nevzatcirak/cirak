package execution

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
)

// OC-ORPHAN (#3212): a restart of OpenCode or of the Bridge in the middle of a run leaves an assistant message with no end. The run and `settled` live in memory, so after a restart nothing opens the
// session and `send_prompt` answers SESSION_BUSY for ever (ORPHAN_MESSAGE_RECOVERY.md asked for a deletion on the host). The admission now decides from what it can PROVE at this moment, with no
// write to OpenCode's store and nothing kept in memory between calls (so it holds after a second restart):
//   - the native status of the session is idle or absent, in two looks `orphanGap` apart;
//   - nothing in the history window was written to (no message created or completed, no part started or ended) for the no-progress bound (`stallThreshold`);
//   - no run of this Bridge on the session and no pending native question of it.
// Then the message is an orphan. It never silently takes the next prompt: the refusal says so in words and names the one step, `settle_orphan` on send_prompt, which gives the message up (the same
// effect as interrupt_execution's settle: `settled` is set to the time of the newest write, so the messages up to it no longer refuse), and the submission's audit line says it did.

const orphanWords = "an earlier answer of this session never ended (OpenCode was restarted, or the Bridge was, in the middle of a run). It looks orphaned: this OpenCode server does not run it (it is idle or absent from the server's own list), nothing was written to it for %s, and this Bridge runs nothing on it. What is NOT known: a turn that another OpenCode process runs (a TUI a person started on its own) is not seen by this server. Send the same prompt again with settle_orphan=true to give that answer up and go on, only if no such process works on it. OpenCode offers no proof that a process a tool of that answer started is dead: giving it up does not stop one"

type orphanLook struct {
	msgID  string    // the newest unfinished assistant message
	newest time.Time // the newest write of any message of the window
	tool   bool      // a tool part of an unfinished message is `running` or `pending`: the longer bound applies
}

// orphanToolBound is how long an unfinished message with a running or pending tool part must have been quiet to be called an orphan (FIX-3243, #3254). A turn that a person's OpenCode process runs
// is absent from this server's status and question lists, and a running tool part shows only when it started, so the short no-progress bound would call a long command an orphan. The restart that
// really left such a part behind is older than this, and the refusal says what is not known.
const orphanToolBound = 30 * time.Minute

// lookForOrphan reads, for this look, the status, the pending questions and the runs, and says (ok) whether the unfinished message of history is an orphan by every test; why is a closed word for
// the logs and the tests.
func (m *Manager) lookForOrphan(ctx context.Context, r Runner, session string, history []opencode.Message) (orphanLook, bool) {
	var l orphanLook
	now := m.clock()
	limit := now.UnixMilli()
	var newest int64
	for _, msg := range history {
		if msg.Info.SessionID != session {
			continue
		}
		for _, v := range []int64{msg.Info.Time.Created, msg.Info.Time.Completed} {
			if v > newest && v <= limit {
				newest = v
			}
		}
		for _, part := range msg.Parts {
			if v := partProgress(part, limit); v > newest {
				newest = v
			}
		}
		if msg.Info.Role == "assistant" && msg.Info.Time.Completed <= 0 {
			l.msgID = msg.Info.ID
			for _, part := range msg.Parts {
				if runningToolPart(part) {
					l.tool = true
				}
			}
		}
	}
	if l.msgID == "" || newest == 0 {
		return l, false
	}
	l.newest = time.UnixMilli(newest).UTC()
	bound := m.stallThreshold
	if l.tool && orphanToolBound > bound {
		bound = orphanToolBound
	}
	if now.Sub(l.newest) < bound {
		return l, false
	}
	statuses, err := r.Status(ctx)
	if err != nil {
		return l, false
	}
	if s, ok := statuses[session]; ok && s.Type != "idle" {
		return l, false
	}
	permissions, err := r.Permissions(ctx)
	if err != nil || pendingCount(permissions, session) > 0 {
		return l, false
	}
	for _, x := range m.sessionRuns(session) {
		x.mu.Lock()
		live := !terminal(x.view.State)
		x.mu.Unlock()
		if live {
			return l, false
		}
	}
	return l, true
}

// orphanAdmission is called when the admission found an unfinished assistant message that no settled run explains. It returns nil only when the prompt may go on: the message is an orphan by two
// looks and the caller asked to give it up. Every other case is the refusal: the plain one of before, or, when the first look proves the orphan, the words that name the step.
func (m *Manager) orphanAdmission(ctx context.Context, r Runner, spec PromptSpec, history []opencode.Message) error {
	first, ok := m.lookForOrphan(ctx, r, spec.Session, history)
	if !ok {
		return Fail("SESSION_BUSY", "unfinished native assistant message")
	}
	if !spec.SettleOrphan {
		return Fail("SESSION_BUSY", orphanText(m.stallThreshold))
	}
	select {
	case <-time.After(m.gap()):
	case <-ctx.Done():
		return ctx.Err()
	}
	again, err := readAdmissionHistory(ctx, r, spec.Session)
	if err != nil {
		return err
	}
	second, ok := m.lookForOrphan(ctx, r, spec.Session, again)
	if !ok || second.msgID != first.msgID || !second.newest.Equal(first.newest) {
		return Fail("SESSION_BUSY", "unfinished native assistant message")
	}
	m.mu.Lock()
	if m.orphaned == nil {
		m.orphaned = map[string]time.Time{}
	}
	m.orphaned[spec.Session] = second.newest
	m.mu.Unlock()
	if spec.OrphanSettled != nil {
		*spec.OrphanSettled = second.msgID
	}
	return nil
}

func orphanText(bound time.Duration) string {
	return fmt.Sprintf(orphanWords, bound.Round(time.Second).String())
}

// SetOrphanLookGap sets the time between the two looks of settle_orphan (default 5 s); tests shorten it, production leaves it.
func (m *Manager) SetOrphanLookGap(d time.Duration) {
	if d > 0 {
		m.mu.Lock()
		m.orphanGap = d
		m.mu.Unlock()
	}
}

func (m *Manager) gap() time.Duration {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.orphanGap
}

// runningToolPart says that a part is a tool call whose state is running or pending (read leniently: anything else is not).
func runningToolPart(raw json.RawMessage) bool {
	if len(raw) > maxPartBytes {
		return false
	}
	var p struct {
		Type  string `json:"type"`
		State struct {
			Status string `json:"status"`
		} `json:"state"`
	}
	if json.Unmarshal(raw, &p) != nil || p.Type != "tool" {
		return false
	}
	return p.State.Status == "running" || p.State.Status == "pending"
}
