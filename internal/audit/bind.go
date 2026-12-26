package audit

// ADR-022 A1 WP1 (HOTFIX #1930 part B): the workspace_bind line, written before a project's workspace is made (create_session{project}). One line, phase=attempt, fail closed: a bind
// that cannot be written is not made. It carries the registry name of the project, the template and who asked (chat or console), never a path, a URL, a remote or a value. It was
// written through the writer with no such tool, which refused it (ErrInvalid) before anything was made: no project's workspace could ever be created on a real host.

import "fmt"

const bindTool = "workspace_bindx"

var bindMessages = map[string]string{PhaseAttempt: "workspace bind attempt"}

var bindOrder = []string{"tool", "project", "template", "origin"}

var bindFields = map[string]field{
	"tool":     s(bindTool, true),
	"project":  s(`[a-z0-9][a-z0-9._-]{0,63}`, true),
	"template": s(`[a-z][a-z0-9_-]{0,31}`, true),
	"origin":   s(`chat|console`, true),
}

func (f Fields) bindAttrs(phase string) ([]any, error) {
	if phase != PhaseAttempt {
		return nil, fmt.Errorf("%w: a workspace_bind line is an intent line only", ErrInvalid)
	}
	for k, v := range f {
		fd, ok := bindFields[k]
		if !ok {
			return nil, fmt.Errorf("%w: %q is not an allowlisted workspace_bind attribute", ErrInvalid, k)
		}
		if !fd.re.MatchString(v) {
			return nil, fmt.Errorf("%w: %q is outside its closed shape", ErrInvalid, k)
		}
	}
	attrs := []any{"event", "workspace_bind"}
	for _, k := range bindOrder {
		v, ok := f[k]
		if !ok {
			return nil, fmt.Errorf("%w: %q is required", ErrInvalid, k)
		}
		if k == "tool" {
			attrs = append(attrs, "tool", v, "phase", phase)
			continue
		}
		attrs = append(attrs, k, v)
	}
	return attrs, nil
}
