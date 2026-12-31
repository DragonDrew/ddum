package orchestrator

import (
	"context"
	"testing"
	"time"

	"github.com/DragonDrew/ddum/internal/bot/domain"
	"github.com/DragonDrew/ddum/internal/bot/store"
	"github.com/DragonDrew/ddum/internal/protocol"
)

// TestRolledBackVersionIsNotRedeployed: someone who rolls back an automatic
// update that had succeeded must not get the same version straight back.
func TestRolledBackVersionIsNotRedeployed(t *testing.T) {
	db, a, _ := setup(t)
	ctx := context.Background()
	db.RecordPoll(ctx, store.Poll{AgentID: agentID, HostName: "h", PollInterval: 15, Docker: protocol.DockerInfo{Arch: "amd64"},
		Capabilities: []string{protocol.CapActionDeploy, protocol.CapActionRollback, protocol.CapTagChangeEdit}, At: t0})
	h, _ := db.Hosts(ctx, false)
	op := a.Evaluate(ctx)[0].Operation
	updated := []protocol.ContainerOutcome{{IdentityKey: "app", Outcome: protocol.OutcomeUpdated}}
	db.DispatchCommands(ctx, h[0].ID, 120, t0)
	if _, _, err := db.RecordEvents(ctx, agentID, op.ID, []protocol.Event{{Seq: 1, Type: protocol.EventAccepted},
		{Seq: 2, Type: protocol.EventCompleted, Result: &protocol.Result{Containers: updated,
			Snapshots: []protocol.SnapshotRef{{SnapshotID: "00000000-0000-7000-8000-0000000005a1", StackID: op.ScopeID}}}}}, t0); err != nil {
		t.Fatal(err)
	}
	rb, err := db.CreateRollback(ctx, op.ID, store.Actor{Kind: "user", DiscordID: "1"}, t0, 60)
	if err != nil {
		t.Fatal(err)
	}
	db.DispatchCommands(ctx, h[0].ID, 120, t0)
	if _, tr, err := db.RecordEvents(ctx, agentID, rb.ID, []protocol.Event{{Seq: 1, Type: protocol.EventAccepted},
		{Seq: 2, Type: protocol.EventCompleted, Result: &protocol.Result{Containers: updated}}}, t0); err != nil || tr.Operation.State != protocol.OpSucceeded {
		t.Fatalf("rollback: %+v %v", tr, err)
	}
	if again := a.Evaluate(ctx); len(again) != 0 {
		t.Fatal("the policy engine deployed the version that was just rolled back")
	}
}

// TestAutoDeployWaitsForWaitDays: a version younger than wait_days is left
// alone, and deploys once it is old enough.
func TestAutoDeployWaitsForWaitDays(t *testing.T) {
	db, a, _ := setup(t)
	ctx := context.Background()
	days := 3
	db.SetPolicy(ctx, store.PolicyKey{Level: domain.LevelGlobal}, domain.PolicyFields{WaitDays: &days}, store.Actor{Kind: "user"}, t0)
	now := t0
	a.Now = func() time.Time { return now }
	if out := a.Evaluate(ctx); len(out) != 0 {
		t.Fatal("deployed a version younger than wait_days")
	}
	now = t0.Add(72 * time.Hour)
	if out := a.Evaluate(ctx); len(out) != 1 {
		t.Fatal("not deployed once old enough")
	}
}
