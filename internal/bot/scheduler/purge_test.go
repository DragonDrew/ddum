package scheduler

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/DragonDrew/ddum/internal/bot/domain"
	"github.com/DragonDrew/ddum/internal/bot/store"
	"github.com/DragonDrew/ddum/internal/ids"
)

type reports struct{ runs []store.PurgeRun }

func (r *reports) PurgeReport(_ context.Context, run store.PurgeRun) { r.runs = append(r.runs, run) }

func purger(t *testing.T, now *time.Time) (*Purger, *store.Store) {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "ddum.db"), ids.V7{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	loc := time.FixedZone("UTC+10", 10*3600)
	return &Purger{Store: db, Notify: &reports{}, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now: func() time.Time { return *now }, Location: loc}, db
}

func lastRun(t *testing.T, db *store.Store) time.Time {
	t.Helper()
	var last time.Time
	db.Setting(context.Background(), PurgeLastRunKey, &last)
	return last
}

// A new install waits for the first Sunday 03:00; the run happens once,
// however late the bot comes back, and not again until the next one.
func TestPurgerRunsOnScheduleAndCatchesUpOnce(t *testing.T) {
	ctx := context.Background()
	loc := time.FixedZone("UTC+10", 10*3600)
	now := time.Date(2026, 12, 4, 21, 0, 0, 0, loc) // Friday
	p, db := purger(t, &now)
	p.Once(ctx)
	if !lastRun(t, db).IsZero() {
		t.Fatal("a new install purged straight away")
	}
	ps, _ := LoadPurgeSchedule(ctx, db, now)
	if ps.Cron != domain.DefaultPurgeCron {
		t.Fatalf("default schedule = %q", ps.Cron)
	}
	now = time.Date(2026, 12, 6, 2, 59, 0, 0, loc)
	p.Once(ctx)
	if !lastRun(t, db).IsZero() {
		t.Fatal("ran before Sunday 03:00")
	}
	now = time.Date(2026, 12, 9, 12, 0, 0, 0, loc) // the bot was down over Sunday
	p.Once(ctx)
	if !lastRun(t, db).Equal(now.UTC()) {
		t.Fatalf("missed run not caught up: last = %v", lastRun(t, db))
	}
	now = now.Add(time.Hour)
	p.Once(ctx)
	if !lastRun(t, db).Equal(now.Add(-time.Hour).UTC()) {
		t.Fatal("ran again before the next Sunday")
	}
}

// A changed schedule counts from the change: it never runs at once for a time
// that passed before it was set. Off never runs.
func TestPurgerScheduleChangesApplyFromNow(t *testing.T) {
	ctx := context.Background()
	loc := time.FixedZone("UTC+10", 10*3600)
	now := time.Date(2026, 12, 4, 21, 0, 0, 0, loc)
	p, db := purger(t, &now)
	if _, err := SetPurgeSchedule(ctx, db, "0 3 * * *", now); err != nil {
		t.Fatal(err)
	}
	p.Once(ctx)
	if !lastRun(t, db).IsZero() {
		t.Fatal("a daily schedule set at 21:00 ran at once")
	}
	now = time.Date(2026, 12, 5, 3, 0, 0, 0, loc)
	p.Once(ctx)
	if lastRun(t, db).IsZero() {
		t.Fatal("daily run at 03:00 did not happen")
	}
	SetPurgeSchedule(ctx, db, domain.PurgeOff, now)
	before := lastRun(t, db)
	now = now.AddDate(0, 0, 3)
	p.Once(ctx)
	if !lastRun(t, db).Equal(before) {
		t.Fatal("ran while off")
	}
	if _, err := SetPurgeSchedule(ctx, db, "61 * * * *", now); err == nil {
		t.Error("a bad cron expression was stored")
	}
}

func TestNextPurges(t *testing.T) {
	loc := time.FixedZone("UTC+10", 10*3600)
	from := time.Date(2026, 12, 4, 21, 0, 0, 0, loc)
	got := NextPurges(domain.DefaultPurgeCron, from, loc, 3)
	if len(got) != 3 || got[0].Day() != 6 || got[1].Day() != 13 || got[2].Day() != 20 {
		t.Fatalf("next = %v", got)
	}
	if NextPurges(domain.PurgeOff, from, loc, 3) != nil {
		t.Error("off has runs")
	}
}
