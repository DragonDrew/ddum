package orchestrator

import (
	"context"
	"log/slog"
	"time"

	"github.com/DragonDrew/ddum/internal/bot/store"
)

// WatchNotifier posts trouble seen after a deployment.
type WatchNotifier interface {
	TroubleAfterUpdate(ctx context.Context, op store.Operation)
}

// Watcher looks after updated containers for their watch_hours and reports the
// ones that become unhealthy or keep restarting. It never rolls back:
// the app may have changed its data by then, which is for a person to judge.
type Watcher struct {
	Store  *store.Store
	Notify WatchNotifier
	Log    *slog.Logger
	Now    func() time.Time
	Every  time.Duration
}

// Run sweeps until ctx ends.
func (w *Watcher) Run(ctx context.Context) {
	t := time.NewTicker(w.Every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			w.Sweep(ctx)
		}
	}
}

// Sweep runs once.
func (w *Watcher) Sweep(ctx context.Context) {
	ops, err := w.Store.SweepWatches(ctx, w.Now())
	if err != nil {
		if ctx.Err() == nil {
			w.Log.Error("sweep watches", "err", err)
		}
		return
	}
	for _, id := range ops {
		op, err := w.Store.GetOperation(ctx, id)
		if err != nil {
			w.Log.Error("load the watched operation", "operation_id", id, "err", err)
			continue
		}
		w.Log.Warn("trouble after an update", "operation_id", id, "scope_id", op.ScopeID)
		if w.Notify != nil {
			w.Notify.TroubleAfterUpdate(ctx, op)
		}
	}
}
