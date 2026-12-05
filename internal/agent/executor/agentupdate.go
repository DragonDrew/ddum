package executor

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/DragonDrew/ddum/internal/protocol"
)

// Agent updates. The agent can't replace its own container: the
// recreate would stop it halfway. So it hands the operation to a helper, a
// container started from its own image (code that already runs on this host)
// with its environment and volumes, outside its Compose project. The helper
// runs the ordinary deploy against the agent's stack: pull by digest, pin the
// old image, edit the tag, recreate, and verify that the new agent is healthy.
// If that fails after anything changed, it restores the snapshot, as a failed
// bot update does. It reports by writing one file, which the agent
// running afterwards, new or restored, turns into the operation's last event.
// Only that agent writes the journal.

// HelperLabel marks the helper container; discovery ignores it (ddum.ignore).
const HelperLabel = "ddum.helper"

func (x *Executor) agentUpdateResult(id string) string {
	return filepath.Join(x.DataDir, "agent-update", id+".json")
}

// handOver starts the helper for an agent update. It returns an error, and
// changes nothing, if the update can't be planned or the helper can't start.
func (x *Executor) handOver(ctx context.Context, id string, p protocol.DeployPayload) error {
	plans, err := x.plan(p)
	if err != nil {
		return err
	}
	self := plans[0].services[0].container.DockerID
	if self == "" {
		return fail(protocol.FailIneligible, "the agent can't find its own container")
	}
	if err := os.MkdirAll(filepath.Dir(x.agentUpdateResult(id)), 0o750); err != nil {
		return fail(protocol.FailInternal, "prepare the update: %v", err)
	}
	helper, err := x.Engine.StartHelper(ctx, self, []string{"agent-update", id},
		map[string]string{HelperLabel: "agent-update", "ddum.ignore": "true", "ddum.operation": id})
	if err != nil {
		return fail(protocol.FailInternal, "start the update helper: %v", err)
	}
	if _, err := x.Journal.Update(id, func(e *Entry) { e.HandedOver, e.HelperID = true, helper }); err != nil {
		return fail(protocol.FailInternal, "journal: %v", err)
	}
	x.Log.Info("agent update handed to the helper", "operation_id", id, "helper", helper)
	return nil
}

// checkHandovers turns each finished helper's result into its operation's
// last event. A helper that stopped without a result is reported as an
// interruption: nothing else would ever end the operation.
func (x *Executor) checkHandovers(ctx context.Context) {
	entries, err := x.Journal.List()
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.State != JournalRunning || !e.HandedOver {
			continue
		}
		if x.takeAgentUpdateResult(e.OperationID) {
			continue
		}
		running, err := x.Engine.ContainerRunning(ctx, e.HelperID)
		if err != nil || running {
			continue
		}
		if x.takeAgentUpdateResult(e.OperationID) { // it may have finished just now
			continue
		}
		x.Log.Warn("the agent update helper stopped without a result", "operation_id", e.OperationID)
		x.emit(e.OperationID, protocol.Event{Type: protocol.EventInterrupted, Code: protocol.FailInterrupted,
			Message: "the agent update helper stopped without reporting; check the agent's stack and its image tag"})
		x.needInventory.Store(true)
	}
}

// takeAgentUpdateResult emits a helper's result, if there is one, and removes it.
func (x *Executor) takeAgentUpdateResult(id string) bool {
	path := x.agentUpdateResult(id)
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	var ev protocol.Event
	if err != nil || json.Unmarshal(b, &ev) != nil || !protocol.IsTerminalEvent(ev.Type) {
		ev = protocol.Event{Type: protocol.EventFailed, Code: protocol.FailInternal, Message: "the agent update helper left an unreadable result"}
	}
	ev.Seq, ev.At = 0, ""
	x.emit(id, ev)
	x.needInventory.Store(true)
	if err := os.Remove(path); err != nil {
		x.Log.Warn("remove the agent update result", "operation_id", id, "err", err)
	}
	x.Log.Info("agent update finished", "operation_id", id, "result", ev.Type)
	return true
}

// handedOver lists the agent updates a helper is carrying out.
func (x *Executor) handedOver() []string {
	entries, err := x.Journal.List()
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.State == JournalRunning && e.HandedOver {
			out = append(out, e.OperationID)
		}
	}
	return out
}

// RunAgentUpdate is the helper's whole job: carry out the agent update id,
// restore the snapshot if it failed after changing anything, and write the
// result for the next agent to report. It returns that event.
func (x *Executor) RunAgentUpdate(ctx context.Context, id string) protocol.Event {
	x.init()
	ev := x.agentUpdate(ctx, id)
	b, _ := json.Marshal(ev)
	if err := os.MkdirAll(filepath.Dir(x.agentUpdateResult(id)), 0o750); err != nil {
		x.Log.Error("prepare the agent update result", "operation_id", id, "err", err)
	}
	if err := WriteFileAtomic(x.agentUpdateResult(id), b, 0o640); err != nil {
		x.Log.Error("write the agent update result", "operation_id", id, "err", err)
	}
	return ev
}

func (x *Executor) agentUpdate(ctx context.Context, id string) protocol.Event {
	e, ok, err := x.Journal.Get(id)
	if err != nil || !ok {
		return protocol.Event{Type: protocol.EventFailed, Code: protocol.FailInternal, Message: "the agent update is not in the journal"}
	}
	var p protocol.DeployPayload
	if err := json.Unmarshal(e.Payload, &p); err != nil || !p.AgentUpdate {
		return protocol.Event{Type: protocol.EventFailed, Code: protocol.FailUnsafe, Message: "not an agent update"}
	}
	progress := func(step, msg string) {
		x.Log.Info("agent update step", "operation_id", id, "step", step, "message", msg)
	}
	result, err := x.deploy(ctx, p, progress)
	if err == nil {
		return protocol.Event{Type: protocol.EventCompleted, Result: result}
	}
	var se *stepError
	if !errors.As(err, &se) {
		se = &stepError{code: protocol.FailInternal, msg: err.Error()}
	}
	values := x.sensitiveValues(ctx)
	se.msg, se.output = maskValues(se.msg, values), maskValues(se.output, values)
	if result != nil && len(result.Snapshots) > 0 && changedSomething(se.code) {
		x.Log.Warn("agent update failed; restoring the previous agent", "code", se.code)
		if rerr := x.rollbackLocally(ctx, result.Snapshots[0].SnapshotID, p.Verify, progress); rerr != nil {
			se.msg += "; restoring the previous agent ALSO failed: " + rerr.Error()
		} else {
			result.RolledBack = true
			se.msg += "; the helper restored the previous agent"
		}
	}
	ev := protocol.Event{Type: protocol.EventFailed, Code: se.code, Message: se.msg, Result: result}
	if se.output != "" {
		ev.OutputTail = tail(se.output, protocol.MaxOutputTail)
	}
	return ev
}
