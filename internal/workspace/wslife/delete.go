package wslife

import (
	"context"
	"errors"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// Deleter is the provider's delete.
type Deleter interface {
	Delete(ctx context.Context, id workspace.ID, r workspace.Receipt) error
}

// Delete is the operator's explicit delete of a dormant workspace. STUB.
func (m *Manager) Delete(ctx context.Context, id workspace.ID) error { return errors.New("stub") }
