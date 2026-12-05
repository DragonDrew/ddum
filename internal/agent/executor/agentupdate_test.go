package executor

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/DragonDrew/ddum/internal/ids"
	"github.com/DragonDrew/ddum/internal/protocol"
)

// agentHarness makes web the agent's own container.
func agentHarness(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t, literalCompose, "")
	h.stacks[0].Containers[0].Self = protocol.SelfAgent
	h.stacks[0].Containers[0].Protected = true
	return h
}

func agentUpdateCommand(id string) protocol.Command {
	p := protocol.DeployPayload{OperationID: id, Scope: protocol.Scope{Kind: "stack", ID: "s1"}, AgentUpdate: true,
		ExpiresAt: t0.Add(time.Hour).Format(time.RFC3339), Verify: protocol.VerifySettings{TimeoutSeconds: 1},
		Targets: []protocol.DeployTarget{{StackID: "s1", StackFingerprint: "compose:app", Services: []protocol.ServiceChange{webChange("1.28", dg("b"))}}}}
	b, _ := json.Marshal(p)
	return protocol.Command{OperationID: id, Type: protocol.CommandDeploy, Payload: b}
}

func active(x *Executor, id string) bool {
	return slices.ContainsFunc(x.Active(), func(a protocol.ActiveOperation) bool { return a.OperationID == id })
}

// The agent hands its update to a helper and leaves the operation open; the
// helper's result becomes its last event, through whichever agent runs then.
func TestAgentUpdateIsHandedToAHelper(t *testing.T) {
	h := agentHarness(t)
	id := ids.V7{}.New()
	evs := h.run(agentUpdateCommand(id))
	if last(evs).Type != protocol.EventProgress || len(h.engine.Helpers) != 1 {
		t.Fatalf("events %s, helpers %v", types(evs), h.engine.Helpers)
	}
	for helper, cmd := range h.engine.Helpers {
		if len(cmd) != 2 || cmd[0] != "agent-update" || cmd[1] != id {
			t.Fatalf("helper command = %v", cmd)
		}
		if e, _, _ := h.x.Journal.Get(id); !e.HandedOver || e.HelperID != helper || e.State != JournalRunning {
			t.Fatalf("journal = %+v", e)
		}
	}
	if !active(h.x, id) {
		t.Fatal("the bot would take a handed-over update for lost")
	}
	// A restart while the helper works must not end it.
	h.x.Recover()
	if last(h.x.Pending()[id]).Type != protocol.EventProgress {
		t.Fatalf("Recover ended the handed-over update: %s", types(h.x.Pending()[id]))
	}
	h.x.checkHandovers(context.Background())
	if last(h.x.Pending()[id]).Type != protocol.EventProgress {
		t.Fatal("ended while the helper still runs")
	}

	done, _ := json.Marshal(protocol.Event{Type: protocol.EventCompleted, Result: &protocol.Result{
		Containers: []protocol.ContainerOutcome{{IdentityKey: "web", Outcome: protocol.OutcomeUpdated}}}})
	os.MkdirAll(h.x.DataDir+"/agent-update", 0o750)
	os.WriteFile(h.x.agentUpdateResult(id), done, 0o640)
	h.x.checkHandovers(context.Background())
	if got := last(h.x.Pending()[id]); got.Type != protocol.EventCompleted || got.Result.Containers[0].Outcome != protocol.OutcomeUpdated {
		t.Fatalf("result: %+v", got)
	}
	if _, err := os.Stat(h.x.agentUpdateResult(id)); !os.IsNotExist(err) {
		t.Error("the result file is still there")
	}
	if active(h.x, id) {
		t.Error("still reported active after its result")
	}
}

// A helper that stops without a result ends the update as interrupted.
func TestAgentUpdateHelperThatDiedIsReported(t *testing.T) {
	h := agentHarness(t)
	id := ids.V7{}.New()
	h.run(agentUpdateCommand(id))
	for helper := range h.engine.Helpers {
		h.engine.Running[helper] = false
	}
	h.x.checkHandovers(context.Background())
	if got := last(h.x.Pending()[id]); got.Type != protocol.EventInterrupted {
		t.Fatalf("got %+v", got)
	}
}

// The helper runs the ordinary deploy of the agent's stack and writes the
// result; ordinary deploys still leave the agent alone.
func TestAgentUpdateHelperDeploysTheAgent(t *testing.T) {
	h := agentHarness(t)
	id := ids.V7{}.New()
	cmd := agentUpdateCommand(id)
	h.x.Journal.Create(&Entry{OperationID: id, Type: cmd.Type, State: JournalRunning, NextSeq: 1, Payload: cmd.Payload, CreatedAt: t0})
	pendingTags["web"] = "docker.io/library/nginx:1.28"
	h.x.Helper = true
	ev := h.x.RunAgentUpdate(context.Background(), id)
	if ev.Type != protocol.EventCompleted || len(ev.Result.Snapshots) != 1 {
		t.Fatalf("helper: %+v", ev)
	}
	if e, _, _ := h.x.Journal.Get(id); len(e.Unacked) != 0 || len(e.SnapshotIDs) != 0 {
		t.Errorf("the helper wrote the journal: %+v", e)
	}
	if _, err := os.Stat(h.x.agentUpdateResult(id)); err != nil {
		t.Errorf("no result file: %v", err)
	}

	h2 := agentHarness(t)
	evs := h2.run(command(ids.V7{}.New(), webChange("1.28", dg("b"))))
	if last(evs).Type != protocol.EventRejected || last(evs).Code != protocol.FailUnsafe {
		t.Fatalf("an ordinary deploy of the agent: %s %+v", types(evs), last(evs))
	}
}
