package discord

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/DragonDrew/ddum/internal/bot/domain"
	"github.com/DragonDrew/ddum/internal/bot/store"
	"github.com/DragonDrew/ddum/internal/protocol"
)

func (e *env) set(t *testing.T, opts map[string]string) {
	t.Helper()
	if r := e.do(cmd("policy", "set", opts)); r.Ephemeral {
		t.Fatalf("policy set: %s", text(r))
	}
}

func last(e *env) string { return text(Response{Message: e.gw.Last().Message}) }

func TestWaitDaysHoldsTheMessageUntilOldEnough(t *testing.T) {
	e := newEnv(t)
	e.hostWithStacks(t, "app", "db")
	e.set(t, map[string]string{optScope: "global", optWaitDays: "3"})
	if s := text(e.do(cmd("policy", "show", map[string]string{optScope: "global"}))); !strings.Contains(s, "3 days") || !strings.Contains(s, "24 hours") {
		t.Fatalf("policy:\n%s", s)
	}
	e.gw.Sent = nil
	e.detect(t, "app", "1.28")
	e.notify.NotifyNewUpdates(context.Background())
	// A newer version two days later starts the wait again.
	e.now = e.now.Add(48 * time.Hour)
	e.detect(t, "app", "1.29")
	e.now = e.now.Add(48 * time.Hour)
	e.notify.NotifyNewUpdates(context.Background())
	if e.gw.SentCount() != 0 {
		t.Fatalf("announced a version younger than wait_days:\n%s", last(e))
	}
	if s := text(e.do(cmd("update", "list", nil))); !strings.Contains(s, "1.29") || !strings.Contains(s, "waits, ends") {
		t.Fatalf("list:\n%s", s)
	}
	e.now = e.now.Add(25 * time.Hour)
	e.gw.Sent = nil
	e.notify.NotifyNewUpdates(context.Background())
	if e.gw.SentCount() != 1 || !strings.Contains(last(e), "Pending approval") || !strings.Contains(last(e), "1.29") {
		t.Fatalf("one message for both versions once old enough; got %d", e.gw.SentCount())
	}
}

func TestOneWaitingContainerDoesNotHoldItsStack(t *testing.T) {
	e := newEnv(t)
	e.deployHost(t) // web and a protected proxy
	ctx := context.Background()
	e.set(t, map[string]string{optScope: "stack", optTarget: e.containerNamed(t, "web").StackID, optWaitDays: "3"})
	e.gw.Sent = nil
	e.notify.NotifyNewUpdates(ctx)
	if e.gw.SentCount() != 0 {
		t.Fatal("both wait")
	}
	zero := 0
	e.db.SetPolicy(ctx, store.PolicyKey{Level: domain.LevelContainer, ID: e.containerNamed(t, "proxy").ID},
		domain.PolicyFields{WaitDays: &zero}, store.Actor{Kind: "user"}, e.now)
	e.notify.NotifyNewUpdates(ctx)
	if e.gw.SentCount() != 1 || !strings.Contains(last(e), "**web** is announced") {
		t.Fatalf("the other container is announced, with web shown waiting:\n%s", last(e))
	}
}

func (e *env) containerNamed(t *testing.T, name string) store.Container {
	t.Helper()
	cs, _ := e.db.Containers(context.Background(), store.ContainerFilter{})
	for _, c := range cs {
		if c.IdentityKey == name {
			return c
		}
	}
	t.Fatalf("no container %s", name)
	return store.Container{}
}

// Approve now deploys a waiting update, also where the mode is automatic.
func TestApproveNowSkipsTheWait(t *testing.T) {
	for _, mode := range []string{"manual", "automatic"} {
		t.Run(mode, func(t *testing.T) {
			e := newEnv(t)
			e.deployHost(t)
			e.set(t, map[string]string{optScope: "global", optWaitDays: "3", optMode: mode})
			ups, _ := e.db.Updates(context.Background(), store.UpdateFilter{ContainerID: e.containerNamed(t, "web").ID}, e.now)
			r := e.do(cmd("update", "show", map[string]string{optUpdate: ups[0].ID}))
			if !strings.Contains(text(r), "Approve now") || !strings.Contains(text(r), "Waiting") {
				t.Fatalf("show:\n%s", text(r))
			}
			if r = e.do(click(e.approveID(t, r.Message), "m1")); !strings.Contains(text(r), "Deploy queued") {
				t.Fatalf("approve now:\n%s", text(r))
			}
		})
	}
}

func TestMaintenanceDoesNotSwallowAWaitingUpdate(t *testing.T) {
	e := newEnv(t)
	e.hostWithStacks(t, "app")
	e.set(t, map[string]string{optScope: "global", optWaitDays: "3"})
	e.do(cmd("maintenance", "on", nil))
	e.detect(t, "app", "1.28")
	e.notify.NotifyNewUpdates(context.Background())
	e.do(cmd("maintenance", "off", nil))
	if !strings.Contains(last(e), "No updates are pending") {
		t.Fatalf("summary:\n%s", last(e))
	}
	e.now = e.now.Add(73 * time.Hour)
	e.gw.Sent = nil
	e.notify.NotifyNewUpdates(context.Background())
	if e.gw.SentCount() != 1 {
		t.Fatal("the update was never announced")
	}
}

func TestTroubleAfterAnUpdate(t *testing.T) {
	e := newEnv(t)
	e.deployHost(t)
	ctx := context.Background()
	op := e.finishedDeploy(t, completedEvent())
	e.notify.OperationFinished(ctx, op)
	if s := text(Response{Message: e.opCard(t, op.ID).Message}); !strings.Contains(s, "Watched for trouble until") {
		t.Fatalf("result card:\n%s", s)
	}
	report := func(restarts int) {
		e.now = e.now.Add(time.Minute)
		st := protocol.Stack{Fingerprint: "compose:app", DisplayName: "app", Provider: "compose", Deploy: protocol.Support{Supported: true},
			Rollback: protocol.RollbackInfo{Available: true, SnapshotIDs: []string{"00000000-0000-7000-8000-0000000005a1"}},
			Containers: []protocol.Container{{IdentityKey: "web", DockerID: "n", ImageRef: "nginx:1.28", State: "running", RestartCount: restarts,
				RepoDigests: []string{"nginx@sha256:" + strings.Repeat("8", 64)}}}}
		if _, err := e.db.ApplyInventory(ctx, agentA, protocol.Inventory{InventoryHash: "r", Stacks: []protocol.Stack{st}}, e.now); err != nil {
			t.Fatal(err)
		}
	}
	report(0)
	e.db.SweepWatches(ctx, e.now)
	report(5)
	if ops, err := e.db.SweepWatches(ctx, e.now); err != nil || len(ops) != 1 {
		t.Fatalf("sweep: %v %v", ops, err)
	}
	e.notify.TroubleAfterUpdate(ctx, op)
	alert := e.gw.Last()
	s := text(Response{Message: alert.Message})
	for _, want := range []string{"Trouble after an update · app", "**web** has restarted 5 times", "doesn't roll this back by itself"} {
		if !strings.Contains(s, want) {
			t.Fatalf("alert lacks %q:\n%s", want, s)
		}
	}
	// The agent answers with the log, which joins the same message.
	if _, err := e.db.RecordLogs(ctx, agentA, []protocol.ContainerLog{{DockerID: "n", Text: "bad config"}}); err != nil {
		t.Fatal(err)
	}
	e.notify.LogsArrived(ctx, op)
	if s := text(Response{Message: e.current(alert.MessageID).Message}); !strings.Contains(s, "bad config") || !strings.Contains(s, "Trouble after") {
		t.Fatalf("alert with its log:\n%s", s)
	}
	// Roll back asks first, and Keep brings the alert back, not the result.
	r := e.do(click(customID(actRollback, op.ID), alert.MessageID))
	if !strings.Contains(text(r), "Roll back app?") {
		t.Fatalf("confirmation:\n%s", text(r))
	}
	if r = e.do(click(customID(actResultBack, op.ID), alert.MessageID)); !strings.Contains(text(r), "Trouble after an update") {
		t.Fatalf("keep:\n%s", text(r))
	}
	if r = e.do(click(customID(actRollbackConfirm, op.ID), alert.MessageID)); !strings.Contains(text(r), "Rollback queued") {
		t.Fatalf("confirmed:\n%s", text(r))
	}
}
