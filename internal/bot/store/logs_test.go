package store

import (
	"strings"
	"testing"
	"time"

	"github.com/DragonDrew/ddum/internal/protocol"
)

func TestLogsAreAskedForOnceAfterAReport(t *testing.T) {
	w := newWatchEnv(t)
	h, err := w.s.HostByAgent(bgCtx, agentA)
	if err != nil {
		t.Fatal(err)
	}
	wanted := func() []string {
		t.Helper()
		ids, err := w.s.LogsWanted(bgCtx, h.ID, w.now)
		if err != nil {
			t.Fatal(err)
		}
		return ids
	}
	w.sweep(t)
	log := []protocol.ContainerLog{{DockerID: "new", Text: "boom"}}
	if ops, err := w.s.RecordLogs(bgCtx, agentA, log); err != nil || len(ops) != 0 || len(wanted()) != 0 {
		t.Fatalf("a healthy container's log was asked for or kept: %v %v", ops, err)
	}
	w.now = w.now.Add(time.Minute)
	w.report(t, func(c *protocol.Container) { c.RestartCount = 5 })
	if w.sweep(t) != 1 {
		t.Fatal("not reported")
	}
	if ids := wanted(); len(ids) != 1 || ids[0] != "new" {
		t.Fatalf("wanted = %v", ids)
	}
	if ops, _ := w.s.RecordLogs(bgCtx, "0195f2c4-0000-7000-8000-0000000000ff", log); len(ops) != 0 {
		t.Fatal("another agent's log was accepted")
	}
	log[0].Text = strings.Repeat("é", protocol.MaxLogBytes)
	ops, err := w.s.RecordLogs(bgCtx, agentA, log)
	if err != nil || len(ops) != 1 || ops[0] != w.op.ID {
		t.Fatalf("recorded: %v %v", ops, err)
	}
	bad, err := w.s.TroubledBy(bgCtx, w.op.ID)
	if err != nil || len(bad) != 1 || len(bad[0].Logs) > protocol.MaxLogBytes || strings.Trim(bad[0].Logs, "é") != "" || bad[0].Logs == "" {
		t.Fatalf("troubled: %d %v", len(bad), err)
	}
	if len(wanted()) != 0 {
		t.Fatal("asked for again")
	}
}

func TestLogsOfAReplacedContainerAreNotWanted(t *testing.T) {
	w := newWatchEnv(t)
	w.sweep(t)
	w.now = w.now.Add(time.Minute)
	w.report(t, func(c *protocol.Container) { c.RestartCount = 5 })
	w.sweep(t)
	w.report(t, func(c *protocol.Container) { c.DockerID = "newer" })
	h, _ := w.s.HostByAgent(bgCtx, agentA)
	if ids, _ := w.s.LogsWanted(bgCtx, h.ID, w.now); len(ids) != 0 {
		t.Fatalf("wanted = %v", ids)
	}
}
