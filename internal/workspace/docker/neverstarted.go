package docker

import (
	"context"
	"net/http"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// NeverStarted answers whether the workspace's container has never run: the daemon says `created` (a container that ran and stopped says `exited`). WP2 (ADR-022 A1 section 5) seeds the
// repository into `work/` only while this is true, and removes a half-made seed only while this is true: after the first start the container user may own and have changed what is there.
// A container the daemon does not know, a record the provider does not know and every error are "not known": false with an error, never a guess.
func (p *Provider) NeverStarted(ctx context.Context, id workspace.ID) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if !workspace.ValidID(string(id)) {
		return false, &workspace.Error{Code: workspace.CodeInvalid, Reason: workspace.ReasonInvalidSpec}
	}
	if _, err := p.cfg.Registry.Get(ctx, id); err != nil {
		return false, err
	}
	if err := p.verify(ctx); err != nil {
		return false, err
	}
	c, err := p.eng.InspectContainer(ctx, ContainerName(id))
	if err != nil {
		if status(err) == http.StatusNotFound {
			return false, unavailable()
		}
		return false, fail(err)
	}
	return c.State.Status == "created", nil
}
