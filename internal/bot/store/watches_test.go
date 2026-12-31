package store

import (
	"testing"
	"time"

	"github.com/DragonDrew/ddum/internal/bot/domain"
	"github.com/DragonDrew/ddum/internal/protocol"
)

// watchEnv is a finished deployment of "web", whose container then reports as
// each test needs.
type watchEnv struct {
	*opEnv
	op  Operation
	now time.Time
}

func newWatchEnv(t *testing.T) *watchEnv {
	t.Helper()
	e := newOpEnv(t)
	w := &watchEnv{opEnv: e, now: t0}
	w.op = e.deployed(t, completedWeb)
	w.now = t0.Add(10 * time.Second)
	w.report(t, func(*protocol.Container) {})
	return w
}

// report applies an inventory in which web runs the new version, changed by f.
func (w *watchEnv) report(t *testing.T, f func(*protocol.Container)) {
	t.Helper()
	c := protocol.Container{IdentityKey: "web", DockerID: "new", ImageRef: "nginx:1.28", State: "running", Health: "healthy",
		RepoDigests: []string{"nginx@" + digest("b")}}
	f(&c)
	st := protocol.Stack{Fingerprint: "compose:app", DisplayName: "app", Provider: compose, Deploy: protocol.Support{Supported: true},
		Containers: []protocol.Container{c}, Rollback: protocol.RollbackInfo{Available: true, SnapshotIDs: []string{"00000000-0000-7000-8000-0000000005a1"}}}
	if _, err := w.s.ApplyInventory(bgCtx, agentA, protocol.Inventory{InventoryHash: "w", Stacks: []protocol.Stack{st}}, w.now); err != nil {
		t.Fatal(err)
	}
}

func (w *watchEnv) sweep(t *testing.T) int {
	t.Helper()
	ops, err := w.s.SweepWatches(bgCtx, w.now)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range ops {
		if id != w.op.ID {
			t.Fatalf("alert for %s, want %s", id, w.op.ID)
		}
	}
	return len(ops)
}

func (w *watchEnv) open(t *testing.T) bool {
	t.Helper()
	until, err := w.s.WatchedUntil(bgCtx, w.op.ID)
	if err != nil {
		t.Fatal(err)
	}
	return !until.IsZero()
}

func TestWatchReportsUnhealthyOnce(t *testing.T) {
	w := newWatchEnv(t)
	if until, _ := w.s.WatchedUntil(bgCtx, w.op.ID); !until.Equal(t0.Add(24 * time.Hour)) {
		t.Fatalf("watched until %s, want a day by default", until)
	}
	if w.sweep(t) != 0 {
		t.Fatal("a healthy container was reported")
	}
	unhealthy := func(c *protocol.Container) { c.Health = "unhealthy" }
	w.now = w.now.Add(time.Hour)
	w.report(t, unhealthy)
	if w.sweep(t) != 0 {
		t.Fatal("reported at once; a blip must pass unreported")
	}
	// It recovers in time, then fails for good: the two minutes start again.
	w.now = w.now.Add(time.Minute)
	w.report(t, func(*protocol.Container) {})
	w.sweep(t)
	w.now = w.now.Add(time.Minute)
	w.report(t, unhealthy)
	if w.sweep(t) != 0 {
		t.Fatal("the time before the recovery was counted")
	}
	w.now = w.now.Add(2 * time.Minute)
	if w.sweep(t) != 1 {
		t.Fatal("not reported after two minutes")
	}
	bad, err := w.s.TroubledBy(bgCtx, w.op.ID)
	if err != nil || len(bad) != 1 || bad[0].Name != "web" || bad[0].Problem != "is unhealthy" {
		t.Fatalf("troubled = %+v %v", bad, err)
	}
	w.now = w.now.Add(time.Hour)
	if w.sweep(t) != 0 || w.open(t) {
		t.Fatal("reported twice")
	}
}

func TestWatchCountsRestartsSinceTheUpdate(t *testing.T) {
	w := newWatchEnv(t)
	restarts := func(n int, id string) {
		w.now = w.now.Add(5 * time.Minute)
		w.report(t, func(c *protocol.Container) { c.RestartCount, c.DockerID = n, id })
	}
	w.sweep(t) // starts from 0
	restarts(2, "new")
	if w.sweep(t) != 0 {
		t.Fatal("two restarts were reported")
	}
	// Recreated outside ddum with the same version: count from there.
	restarts(4, "recreated")
	if w.sweep(t) != 0 {
		t.Fatal("restarts of another container were counted")
	}
	restarts(7, "recreated")
	if w.sweep(t) != 1 {
		t.Fatal("three restarts were not reported")
	}
	if bad, _ := w.s.TroubledBy(bgCtx, w.op.ID); len(bad) != 1 || bad[0].Problem != "has restarted 3 times since the update" {
		t.Fatalf("troubled = %+v", bad)
	}
}

func TestWatchEnds(t *testing.T) {
	bad := func(c *protocol.Container) { c.RestartCount = 9 }
	t.Run("when its time is up", func(t *testing.T) {
		w := newWatchEnv(t)
		w.sweep(t)
		w.now = t0.Add(24 * time.Hour)
		w.report(t, bad)
		if w.sweep(t) != 0 || w.open(t) {
			t.Fatal("still watching after watch_hours")
		}
	})
	t.Run("when the version is replaced outside ddum", func(t *testing.T) {
		w := newWatchEnv(t)
		w.sweep(t)
		w.report(t, func(c *protocol.Container) { bad(c); c.RepoDigests = []string{"nginx@" + digest("c")} })
		if w.sweep(t) != 0 || w.open(t) {
			t.Fatal("blamed the update for another version")
		}
	})
	t.Run("when it is rolled back", func(t *testing.T) {
		w := newWatchEnv(t)
		w.sweep(t)
		w.report(t, bad)
		rb, err := w.s.CreateRollback(bgCtx, w.op.ID, owner, w.now, 60)
		if err != nil {
			t.Fatal(err)
		}
		if w.sweep(t) != 0 {
			t.Fatal("reported while a rollback is on its way")
		}
		w.s.DispatchCommands(bgCtx, w.host.ID, 120, w.now)
		w.s.RecordEvents(bgCtx, agentA, rb.ID, []protocol.Event{{Seq: 1, Type: protocol.EventAccepted},
			{Seq: 2, Type: protocol.EventCompleted, Result: &protocol.Result{Containers: []protocol.ContainerOutcome{
				{IdentityKey: "web", Outcome: protocol.OutcomeUpdated}}}}}, w.now)
		if w.open(t) {
			t.Fatal("still watching a version that is gone")
		}
	})
}

// An offline host's last report says nothing about now.
func TestWatchWaitsForAnOfflineHost(t *testing.T) {
	w := newWatchEnv(t)
	w.sweep(t)
	w.report(t, func(c *protocol.Container) { c.RestartCount = 9 })
	w.now = w.now.Add(time.Hour)
	if hosts, _ := w.s.MarkOfflineHosts(bgCtx, w.now); len(hosts) != 1 {
		t.Fatal("the host should be offline")
	}
	if w.sweep(t) != 0 || !w.open(t) {
		t.Fatal("an offline host was judged")
	}
}

func TestNothingWatchedWhenOffOrFailed(t *testing.T) {
	e := newOpEnv(t)
	off := 0
	if err := e.s.SetPolicy(bgCtx, PolicyKey{Level: domain.LevelGlobal}, domain.PolicyFields{WatchHours: &off}, owner, t0); err != nil {
		t.Fatal(err)
	}
	if until, _ := e.s.WatchedUntil(bgCtx, e.deployed(t, completedWeb).ID); !until.IsZero() {
		t.Fatal("watched with watch_hours 0")
	}
	e = newOpEnv(t)
	op := e.deployed(t, protocol.Event{Type: protocol.EventFailed, Code: protocol.FailVerify})
	if until, _ := e.s.WatchedUntil(bgCtx, op.ID); !until.IsZero() {
		t.Fatal("watched a failed deployment")
	}
}
