package console

import "log/slog"

// Access is one console_access journal record (ADR-031 sections 3 and 6). The fields are the
// only content the journal may carry: the operator is the allowlisted login (empty for every
// refusal), the route is the matched template (never the raw URL or query), the outcome is
// allowed, refused, or (rc.6 hotfix) upstream_not_found, the reason is one of the fixed classes (route_not_served for the last), and session_id is present
// only for an allowed session route. No header, query, body or prompt byte is ever a field.
type Access struct {
	Operator  string `json:"operator"`
	Route     string `json:"route"`
	Outcome   string `json:"outcome"`
	Reason    string `json:"reason,omitempty"`
	SessionID string `json:"session_id,omitempty"`
}

// slogAccess writes the one structured line of the gate, in the Bridge's AUDIT-01 shape.
func slogAccess(a Access) {
	attrs := []any{"event", "console_access", "operator", a.Operator, "route", a.Route, "outcome", a.Outcome}
	if a.Reason != "" {
		attrs = append(attrs, "reason", a.Reason)
	}
	if a.SessionID != "" {
		attrs = append(attrs, "session_id", a.SessionID)
	}
	slog.Info("console access", attrs...)
}
