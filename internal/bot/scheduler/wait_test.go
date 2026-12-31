package scheduler

import (
	"context"
	"testing"
	"time"

	"github.com/DragonDrew/ddum/internal/bot/domain"
	"github.com/DragonDrew/ddum/internal/bot/store"
)

// The end of a wait is acted on within a minute, once, not at the next check.
func TestWaitEndsBetweenChecks(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	old := e.push("app:latest")
	e.deploy(map[string]string{"app": e.host + "/app:latest@" + old}, nil)
	days := 2
	e.db.SetPolicy(ctx, store.PolicyKey{Level: domain.LevelGlobal}, domain.PolicyFields{WaitDays: &days}, owner, e.now)
	deploys := 0
	e.check.AfterCheck = func() { deploys++ }
	cs, _ := e.db.Containers(ctx, store.ContainerFilter{})
	d := "sha256:" + "ab" + old[len("sha256:ab"):]
	if _, err := e.db.RecordDetection(ctx, store.Detection{ContainerID: cs[0].ID, StackID: cs[0].StackID, HostID: cs[0].HostID, Kind: "digest",
		CurrentRef: "app:latest", CurrentDigest: old, TargetRef: "app:latest@" + d, TargetDigest: d}, e.now); err != nil {
		t.Fatal(err)
	}
	e.check.sweepWaits(ctx)
	e.now = e.now.Add(47 * time.Hour)
	e.check.sweepWaits(ctx)
	if e.notes.notify != 0 || deploys != 0 {
		t.Fatal("acted before the wait was over")
	}
	e.now = e.now.Add(time.Hour)
	e.check.sweepWaits(ctx)
	e.check.sweepWaits(ctx)
	if e.notes.notify != 1 || deploys != 1 {
		t.Fatalf("notified %d times, evaluated %d times; want once each", e.notes.notify, deploys)
	}
}
