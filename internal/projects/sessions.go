package projects

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
)

// ADR-033 S3 (D55): sessions after the clone. After a successful clone the service does, per harness the project asks for:
//
//   - opencode: the ONE session of the project, created through the existing ADR-022 create_session path (the SessionCreator), with no first prompt, unless
//     the clone holds OpenCode project configuration (the guard: opening such a directory executes its plugins) and the operator did not mark the project in
//     projects.trust_project_config;
//   - claudecode: nothing is started. The clone root is an allowed Claude root, so the step only reports root_ready: the first Claude session comes from the
//     maintainer's own `claude` run in that directory (D55 Q4).
//
// Every step is recorded in the registry in a closed word. A session creation is persisted as session_creating BEFORE the call, so a crash or an unknown
// outcome leaves a trace and the Bridge never creates a second session for the project by itself (the same rule as a clone left in state cloning).

// The closed values of an entry's per-harness step (ADR-033 section 6).
const (
	StepSessionReady         = "session_ready"
	StepSessionCreating      = "session_creating"
	StepSessionFailed        = "session_failed" // a definite refusal: nothing was created, a later request tries again
	StepSessionUnknown       = "session_unknown"
	StepProjectConfigPresent = "project_config_present"
	StepRootReady            = "root_ready"
	StepRootNotAllowed       = "root_not_allowed"
)

var (
	openCodeSteps = []string{StepSessionReady, StepSessionCreating, StepSessionFailed, StepSessionUnknown, StepProjectConfigPresent}
	claudeSteps   = []string{StepRootReady, StepRootNotAllowed}
)

// SessionCreator creates the one OpenCode session of an onboarded project through the ADR-022 create_session path: name is the project (the directory is
// <clone_root>/<name>), title the session title, key a stable idempotency key derived from the project. It returns the session ID. A *Error whose Code is
// not UNKNOWN_OUTCOME is a definite refusal (nothing was created); UNKNOWN_OUTCOME and any other error leave the outcome unknown.
type SessionCreator interface {
	CreateSession(ctx context.Context, name, title, key string) (string, error)
}

// checkSteps validates an entry's steps: only the project's own harnesses, only the closed words of that harness.
func checkSteps(harnesses []string, steps map[string]string) error {
	for h, v := range steps {
		if !slices.Contains(harnesses, h) {
			return fmt.Errorf("a step for harness %q, which the project does not use", h)
		}
		switch h {
		case HarnessOpenCode:
			if !slices.Contains(openCodeSteps, v) {
				return fmt.Errorf("step %q is not an opencode step", v)
			}
		case HarnessClaude:
			if !slices.Contains(claudeSteps, v) {
				return fmt.Errorf("step %q is not a claudecode step", v)
			}
		default:
			return fmt.Errorf("a step for harness %q", h)
		}
	}
	return nil
}

func copySteps(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// Update is the one registry write of the onboarding path: it moves one project from state `from` to `to` (compare-and-set) and merges steps into its steps
// (a nil map leaves them alone, an empty value removes a step), validated against the closed words, then writes the file atomically. On any failure nothing
// changes in memory or on disk.
func (r *Registry) Update(name, from, to string, steps map[string]string) error {
	if !r.writer {
		return errors.New("projects registry is read-only in this process")
	}
	if !states[from] || !states[to] {
		return fmt.Errorf("%q to %q is not a transition between project states", from, to)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[name]
	if !ok {
		return errors.New("no project with this name")
	}
	if e.State != from {
		return fmt.Errorf("the project is %q, not %q", e.State, from)
	}
	merged := copySteps(e.Steps)
	for h, v := range steps {
		if v == "" {
			delete(merged, h)
			continue
		}
		if merged == nil {
			merged = map[string]string{}
		}
		merged[h] = v
	}
	if err := checkSteps(e.Harnesses, merged); err != nil {
		return err
	}
	e.State, e.Steps = to, merged
	next := make(map[string]Entry, len(r.entries))
	for k, v := range r.entries {
		next[k] = v
	}
	next[name] = e
	if err := r.write(next); err != nil {
		return err
	}
	r.entries = next
	return nil
}

// guardNames are the OpenCode project configuration paths a clone must not hold unless the operator trusts the project: a directory, file or link of
// either name counts (Lstat, never followed). opencode.jsonc is OpenCode's own second spelling of opencode.json.
var guardNames = []string{".opencode", "opencode.json", "opencode.jsonc"}

// ProjectConfigPresent reports whether <cloneRoot>/<name> holds OpenCode project configuration. It fails closed: a directory or entry that cannot be inspected
// is "present" (with the error), because opening the directory in OpenCode would run whatever it holds (ADR-022 F-2). Only the three names at the top of the
// clone are looked at, through an os.Root so no path component can lead out of the clone.
func ProjectConfigPresent(cloneRoot, name string) (bool, error) {
	if err := ValidName(name); err != nil {
		return true, err
	}
	root, err := os.OpenRoot(filepath.Join(cloneRoot, name))
	if err != nil {
		return true, err
	}
	defer root.Close()
	for _, n := range guardNames {
		_, err := root.Lstat(n)
		switch {
		case err == nil:
			return true, nil
		case errors.Is(err, fs.ErrNotExist):
		default:
			return true, err
		}
	}
	return false, nil
}

// inspectClone is the guard's inspection; a variable only so a test can make it fail after the clone's own verification has passed.
var inspectClone = ProjectConfigPresent

// sessionKey is the idempotency key of the project's one session: derived from the project (name and remote), never from a request key, so every request for
// the project asks the create path the same question and its recorded outcome answers again.
func sessionKey(name, remote string) string {
	sum := sha256.Sum256([]byte("cirak/projects/session\x00" + name + "\x00" + remote))
	return "onboard-" + hex.EncodeToString(sum[:])[:32]
}

// SetSessions wires the session step (ADR-033 S3): sc creates the OpenCode session, claudeReady(dir) tells whether the Claude adapter would admit a session in the
// project directory dir (<clone_root>/<name>): the adapter's own proof (root admission on, inside acl.roots, outside the deny list), never a global switch (review #1058 P2). It tells whether the Claude adapter admits sessions by root
// (nil: the process has no Claude step). Without it the service behaves exactly as in S2 and a cloned project stays "cloned".
func (s *Service) SetSessions(sc SessionCreator, claudeReady func(dir string) bool) {
	s.mu.Lock()
	s.sessions, s.claudeReady = sc, claudeReady
	s.mu.Unlock()
}

func (s *Service) sessionWiring() (SessionCreator, func(dir string) bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessions, s.claudeReady
}

// retryable reports whether a cloned project still has a step this process can try again: nothing was recorded for it, a definite refusal, the guard (which
// the operator may have lifted in the configuration) or a Claude root that was not admitted. A recorded session, a session being created and an unknown outcome
// are never tried again by the Bridge.
func (s *Service) retryable(e Entry) bool {
	sc, claudeReady := s.sessionWiring()
	for _, h := range e.Harnesses {
		step := e.Steps[h]
		switch {
		case h == HarnessOpenCode && sc != nil:
			if step == "" || step == StepSessionFailed || step == StepProjectConfigPresent {
				return true
			}
		case h == HarnessClaude && claudeReady != nil:
			if step == "" || step == StepRootNotAllowed {
				return true
			}
		}
	}
	return false
}

// runSessions does the session step of a cloned project and moves it to session_ready when every harness it asked for is ready. It never panics (an escaped
// panic would end the Bridge, or be taken for a failed clone), never touches the clone, and returns the registry error that stopped it, if any.
func (s *Service) runSessions(ctx context.Context, name string) (rerr *Error) {
	defer func() {
		if p := recover(); p != nil {
			rerr = fail("UNKNOWN_OUTCOME", "internal", "the Bridge failed during the session step; look at the project; it is not retried")
		}
	}()
	sc, claudeReady := s.sessionWiring()
	if sc == nil && claudeReady == nil {
		return nil
	}
	e, ok := s.reg.Get(name)
	if !ok || e.State != StateCloned {
		return nil
	}
	record := func(h, step string) bool {
		if err := s.reg.Update(name, StateCloned, StateCloned, map[string]string{h: step}); err != nil {
			rerr = &Error{Code: "UPSTREAM_FAILURE", Reason: "registry_write", Message: "the project registry could not be written; the session step stopped", Retryable: true}
			return false
		}
		return true
	}
	for _, h := range e.Harnesses {
		switch {
		case h == HarnessClaude && claudeReady != nil:
			if cur := e.Steps[h]; cur == "" || cur == StepRootNotAllowed {
				step := StepRootNotAllowed
				if claudeReady(filepath.Join(s.cfg.CloneRoot, name)) {
					step = StepRootReady
				}
				if !record(h, step) {
					return rerr
				}
			}
		case h == HarnessOpenCode && sc != nil:
			if cur := e.Steps[h]; cur != "" && cur != StepSessionFailed && cur != StepProjectConfigPresent {
				continue
			}
			step := s.openCodeSession(ctx, sc, name, e.Remote, record)
			if step == "" {
				return rerr
			}
		}
	}
	e, ok = s.reg.Get(name)
	if !ok || e.State != StateCloned {
		return rerr
	}
	ready := true
	for _, h := range e.Harnesses {
		switch {
		case h == HarnessOpenCode && sc != nil:
			ready = ready && e.Steps[h] == StepSessionReady
		case h == HarnessClaude && claudeReady != nil:
			ready = ready && e.Steps[h] == StepRootReady
		}
	}
	if ready && len(e.Steps) > 0 {
		if err := s.reg.SetState(name, StateCloned, StateSessionReady); err != nil {
			return &Error{Code: "UPSTREAM_FAILURE", Reason: "registry_write", Message: "the project registry could not be written; the project stays cloned", Retryable: true}
		}
	}
	return rerr
}

// openCodeSession is the OpenCode step: the guard, then the persisted session_creating, then the one create call. It returns the step it recorded, or "" when
// it stopped on a registry write (the caller reports it).
func (s *Service) openCodeSession(ctx context.Context, sc SessionCreator, name, remote string, record func(h, step string) bool) string {
	present, err := inspectClone(s.cfg.CloneRoot, name)
	if err != nil {
		present = true // an inspection that did not complete is never "clean"
	}
	if present && !s.cfg.Trusts(name) {
		if !record(HarnessOpenCode, StepProjectConfigPresent) {
			return ""
		}
		return StepProjectConfigPresent
	}
	if !record(HarnessOpenCode, StepSessionCreating) { // before the call: a crash leaves a trace and nothing here creates a second session
		return ""
	}
	step := StepSessionUnknown
	func() {
		defer func() { _ = recover() }() // a panic in the create path leaves the outcome unknown
		id, err := sc.CreateSession(ctx, name, name, sessionKey(name, remote))
		var pe *Error
		switch {
		case err == nil && id != "":
			step = StepSessionReady
		case errors.As(err, &pe) && pe.Code != "UNKNOWN_OUTCOME":
			step = StepSessionFailed
		}
	}()
	if !record(HarnessOpenCode, step) {
		return "" // the registry keeps session_creating: not retried
	}
	return step
}
