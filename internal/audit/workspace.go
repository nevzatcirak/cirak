package audit

// ADR-038 section 6.2 (W5): every workspace transition (stop, start, dormant, wake, export) writes lines through this writer: one intent line before the transition (phase=attempt,
// fail closed: no transition runs when it cannot be written) and one outcome line after it (phase=result), or one refusal (phase=refused). Same writer, journal, lock and latch as the
// permission and delete lines. No path, title, message text or error text can reach a line: every value has a closed shape.

import (
	"fmt"
	"strconv"
)

const workspaceTool = "workspace_transition"

var workspaceMessages = map[string]string{PhaseAttempt: "workspace transition attempt", PhaseResult: "workspace transition result", PhaseRefused: "workspace transition refused"}

var workspaceOrder = []string{"tool", "transition", "outcome", "reason", "workspace_id", "files", "bytes"}

var workspaceFields = map[string]field{
	"tool":         s(workspaceTool, true),
	"transition":   s(`stop|start|dormant|wake|export|delete|clear_cache|archive_agent`, true),
	"outcome":      s(`done|failed|refused`, false),
	"reason":       s(`[a-z0-9_]{1,48}`, true),
	"workspace_id": s(`ws_[a-z2-7]{26}`, true),
	"files":        n(5),
	"bytes":        n(12),
}

func (f Fields) workspaceAttrs(phase string) ([]any, error) {
	if phase != PhaseAttempt && phase != PhaseResult && phase != PhaseRefused {
		return nil, fmt.Errorf("%w: unknown phase", ErrInvalid)
	}
	for k, v := range f {
		fd, ok := workspaceFields[k]
		if !ok {
			return nil, fmt.Errorf("%w: %q is not an allowlisted workspace_transition attribute", ErrInvalid, k)
		}
		if !fd.re.MatchString(v) {
			return nil, fmt.Errorf("%w: %q is outside its closed shape", ErrInvalid, k)
		}
	}
	for _, k := range []string{"tool", "transition", "reason", "workspace_id"} {
		if _, ok := f[k]; !ok {
			return nil, fmt.Errorf("%w: %q is required", ErrInvalid, k)
		}
	}
	bad := func(m string) error { return fmt.Errorf("%w: %s", ErrInvalid, m) }
	o := f["outcome"]
	switch phase {
	case PhaseAttempt:
		if o != "" || f["files"] != "" || f["bytes"] != "" {
			return nil, bad("an intent line carries no outcome and no counts")
		}
	case PhaseResult:
		if o != "done" && o != "failed" {
			return nil, bad("a result is done or failed")
		}
	case PhaseRefused:
		if o != "refused" || f["files"] != "" || f["bytes"] != "" {
			return nil, bad("a refusal is outcome=refused and carries no counts")
		}
	}
	attrs := []any{"event", "workspace_transition"}
	for _, k := range workspaceOrder {
		v, ok := f[k]
		if k == "tool" {
			attrs = append(attrs, "tool", v, "phase", phase)
			continue
		}
		if !ok {
			continue
		}
		if workspaceFields[k].kind == 'i' {
			x, _ := strconv.ParseInt(v, 10, 64)
			attrs = append(attrs, k, x)
			continue
		}
		attrs = append(attrs, k, v)
	}
	return attrs, nil
}
