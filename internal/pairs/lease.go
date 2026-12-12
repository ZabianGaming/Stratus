package pairs

import (
	"context"

	"pcloudsync/internal/lease"
)

// ManagerLeaser adapts internal/lease to the Leaser interface.
type ManagerLeaser struct{ M *lease.Manager }

func (m ManagerLeaser) Acquire(ctx context.Context, tree string) (Held, error) {
	l, err := m.M.Acquire(ctx, tree)
	if err != nil {
		return nil, err
	}
	return l, nil
}
