package audit

// ADR-036 S1 guard 11: the session_delete field set of the attempt writer. The writer is generalised per tool: a message table, a
// field allowlist, an attribute order and a required-field set for each tool. The permission-reply entries (attempt.go) are
// unchanged and stay byte-identical. Same writer, same journal, same lock and the same process-wide latch: a failed delete line
// stops reply_permission and the reverse (one journal, one latch, ADR-024 4.2 step 9).
//
// Phase mapping (ADR-036 guard 11): the intent line before the DELETE is phase=attempt ("session delete attempt"); the outcome of a
// call that sent it is phase=result ("session delete result", outcome deleted or unknown); a refusal before any intent line is
// phase=refused ("session delete refused"). No title, no message text and no path can reach a line: every value has a closed shape.

import (
	"fmt"
	"regexp"
	"strconv"
)

const deleteTool = "delete_session"

var deleteMessages = map[string]string{PhaseAttempt: "session delete attempt", PhaseResult: "session delete result", PhaseRefused: "session delete refused"}

var deleteOrder = []string{"tool", "outcome", "error_code", "reason", "session_id", "root_id", "tree_size", "still_present", "archived_hours", "key_hash", "principal"}

func n(maxDigits int) field {
	return field{re: regexp.MustCompile(fmt.Sprintf(`^[0-9]{1,%d}$`, maxDigits)), kind: 'i'}
}

var deleteFields = map[string]field{
	"tool":           s(deleteTool, true),
	"outcome":        s(`deleted|unknown|refused`, false),
	"error_code":     s(`[A-Z_]{1,32}`, false),
	"reason":         s(`[a-z0-9_]{1,48}`, false),
	"session_id":     s(`opencode:ses[A-Za-z0-9_-]{1,253}|claudecode:[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`, false), // ADR-036 S2: the canonical Claude id
	"root_id":        n(2),
	"tree_size":      n(3),
	"still_present":  n(3),
	"archived_hours": n(6),
	"key_hash":       s(`[0-9a-f]{16}`, false),
	"principal":      s(`[A-Za-z0-9._:=@-]{1,64}`, false),
}

var deleteRequired = map[string][]string{
	PhaseAttempt: {"tool", "session_id", "root_id", "tree_size", "archived_hours", "key_hash"},
	PhaseResult:  {"tool", "session_id", "root_id", "tree_size", "archived_hours", "key_hash", "outcome"},
	PhaseRefused: {"tool", "outcome", "error_code"},
}

func (f Fields) deleteAttrs(phase string) ([]any, error) {
	req, ok := deleteRequired[phase]
	if !ok {
		return nil, fmt.Errorf("%w: unknown phase", ErrInvalid)
	}
	for k, v := range f {
		fd, ok := deleteFields[k]
		if !ok {
			return nil, fmt.Errorf("%w: %q is not an allowlisted session_delete attribute", ErrInvalid, k)
		}
		if !fd.re.MatchString(v) {
			return nil, fmt.Errorf("%w: %q is outside its closed shape", ErrInvalid, k)
		}
	}
	for _, k := range req {
		if _, ok := f[k]; !ok {
			return nil, fmt.Errorf("%w: %q is required", ErrInvalid, k)
		}
	}
	bad := func(m string) error { return fmt.Errorf("%w: %s", ErrInvalid, m) }
	_, hasCode := f["error_code"]
	_, hasStill := f["still_present"]
	switch phase {
	case PhaseAttempt:
		if f["outcome"] != "" || hasCode || hasStill {
			return nil, bad("an intent line carries no outcome")
		}
	case PhaseResult:
		switch f["outcome"] {
		case "deleted":
			if hasCode || hasStill {
				return nil, bad("a deleted result carries no error")
			}
		case "unknown":
			if f["error_code"] != "UNKNOWN_OUTCOME" {
				return nil, bad("an unknown result is UNKNOWN_OUTCOME")
			}
		default:
			return nil, bad("result outcome is deleted or unknown")
		}
	case PhaseRefused:
		if f["outcome"] != "refused" || hasStill {
			return nil, bad("a refused line is outcome=refused")
		}
	}
	attrs := []any{"event", "session_delete"}
	for _, k := range deleteOrder {
		v, ok := f[k]
		if k == "tool" {
			attrs = append(attrs, "tool", v, "phase", phase)
			continue
		}
		if !ok {
			continue
		}
		if deleteFields[k].kind == 'i' {
			x, _ := strconv.Atoi(v)
			attrs = append(attrs, k, x)
			continue
		}
		attrs = append(attrs, k, v)
	}
	return append(attrs, "human_verified", false), nil
}
