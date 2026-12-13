package docker

import (
	"context"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// Attached counts the exec instances of a running workspace's container that the runner did not start (ADR-038 6.1, an attached human). STUB.
func (p *Provider) Attached(ctx context.Context, id workspace.ID) (n int, reliable bool, err error) {
	return 0, true, nil
}
