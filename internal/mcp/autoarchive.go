package mcp

import (
	"context"
	"time"
)

// AutoArchiveResult is what one auto-archive pass did.
type AutoArchiveResult struct {
	Considered int
	Archived   int
	Refused    int
	Stopped    bool
}

// AutoArchiveIdle is one auto-archive pass (ADR-036 S3). Not built yet.
func (s *Server) AutoArchiveIdle(ctx context.Context, now time.Time) AutoArchiveResult {
	return AutoArchiveResult{}
}
