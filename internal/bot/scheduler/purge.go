package scheduler

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/DragonDrew/ddum/internal/bot/domain"
	"github.com/DragonDrew/ddum/internal/bot/store"
)

// Purge schedule settings.
const (
	PurgeScheduleKey = "purge_schedule"
	PurgeLastRunKey  = "purge_last_run"
	// PurgeExpiry is how long a purge waits for an offline host before that
	// host is reported as not purged.
	PurgeExpiry = 6 * time.Hour
)

// PurgeSchedule is the purge_schedule setting: a cron expression or "off",
// and when it was set. A change counts from then, so a new schedule never
// runs at once for a time that passed before it existed.
type PurgeSchedule struct {
	Cron  string    `json:"cron"`
	Since time.Time `json:"since"`
}

// LoadPurgeSchedule reads the schedule; unset, it is the default (weekly on
// Sunday at 03:00), counted from now, which is when the setting is first
// stored.
func LoadPurgeSchedule(ctx context.Context, db *store.Store, now time.Time) (PurgeSchedule, error) {
	var ps PurgeSchedule
	found, err := db.Setting(ctx, PurgeScheduleKey, &ps)
	if err != nil {
		return ps, err
	}
	if !found || ps.Cron == "" {
		ps = PurgeSchedule{Cron: domain.DefaultPurgeCron, Since: now.UTC()}
		if err := db.SetSetting(ctx, PurgeScheduleKey, ps, now); err != nil {
			return ps, err
		}
	}
	return ps, nil
}

// SetPurgeSchedule stores a new schedule (a cron expression or "off").
func SetPurgeSchedule(ctx context.Context, db *store.Store, expr string, now time.Time) (PurgeSchedule, error) {
	if expr != domain.PurgeOff {
		c, err := domain.ParseCron(expr)
		if err != nil {
			return PurgeSchedule{}, err
		}
		expr = c.String()
	}
	ps := PurgeSchedule{Cron: expr, Since: now.UTC()}
	return ps, db.SetSetting(ctx, PurgeScheduleKey, ps, now)
}

// NextPurges are the next n runs of a schedule after from, in loc. A schedule
// that is off has none.
func NextPurges(expr string, from time.Time, loc *time.Location, n int) []time.Time {
	c, err := domain.ParseCron(expr)
	if err != nil {
		return nil
	}
	var out []time.Time
	t := from.In(loc)
	for range n {
		t = c.Next(t)
		if t.IsZero() {
			break
		}
		out = append(out, t)
	}
	return out
}

// PurgeNotifier posts a finished purge run's report.
type PurgeNotifier interface {
	PurgeReport(ctx context.Context, run store.PurgeRun)
}

// Purger starts scheduled purges and posts each run's report once every
// host has finished.
type Purger struct {
	Store    *store.Store
	Notify   PurgeNotifier
	Log      *slog.Logger
	Now      func() time.Time
	Location *time.Location
	// Tick is how often the schedule is looked at (default one minute), so a
	// changed schedule applies within it.
	Tick time.Duration
}

// Run checks once a minute until ctx ends.
func (p *Purger) Run(ctx context.Context) {
	tick := p.Tick
	if tick <= 0 {
		tick = time.Minute
	}
	for {
		p.Once(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(tick):
		}
	}
}

// Once reports finished runs, then starts a purge if one is due. A run missed
// while the bot was down is due at once, and runs once however many it missed.
func (p *Purger) Once(ctx context.Context) {
	now := p.Now()
	runs, err := p.Store.PurgeRunsToReport(ctx)
	if err != nil {
		p.Log.Error("purge runs to report", "err", err)
	}
	for _, run := range runs {
		p.Notify.PurgeReport(ctx, run)
		if err := p.Store.MarkPurgeReported(ctx, run.ID, now); err != nil {
			p.Log.Error("mark purge reported", "run_id", run.ID, "err", err)
		}
	}
	if !p.due(ctx, now) {
		return
	}
	if err := p.Store.SetSetting(ctx, PurgeLastRunKey, now.UTC(), now); err != nil {
		p.Log.Error("record purge run", "err", err)
		return
	}
	run, err := p.Store.StartPurge(ctx, store.Actor{Kind: "policy"}, now, PurgeExpiry)
	switch {
	case errors.Is(err, store.ErrNothingToPurge):
		p.Log.Info("scheduled purge: nothing to purge")
	case err != nil:
		p.Log.Error("start scheduled purge", "err", err)
	default:
		p.Log.Info("scheduled purge started", "run_id", run.ID, "hosts", len(run.Operations))
	}
}

// due reports whether the schedule's next run after the later of the last
// run and the schedule's change has come, and no purge is still running.
func (p *Purger) due(ctx context.Context, now time.Time) bool {
	ps, err := LoadPurgeSchedule(ctx, p.Store, now)
	if err != nil {
		p.Log.Error("purge schedule", "err", err)
		return false
	}
	if ps.Cron == domain.PurgeOff {
		return false
	}
	c, err := domain.ParseCron(ps.Cron)
	if err != nil {
		p.Log.Error("purge schedule does not parse", "cron", ps.Cron, "err", err)
		return false
	}
	from := ps.Since
	var last time.Time
	if found, err := p.Store.Setting(ctx, PurgeLastRunKey, &last); err == nil && found && last.After(from) {
		from = last
	}
	next := c.Next(from.In(p.Location))
	if next.IsZero() || now.Before(next) {
		return false
	}
	active, err := p.Store.PurgeActive(ctx)
	if err != nil || active {
		return false
	}
	return true
}
