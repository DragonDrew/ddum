package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/DragonDrew/ddum/internal/protocol"
)

var purgeCaps = append(append([]string{}, rollbackCaps...), protocol.CapActionPurge)

const snapID = "00000000-0000-7000-8000-0000000005a1" // the snapshot deployed() records

func (e *opEnv) canPurge(t *testing.T, caps []string) {
	t.Helper()
	if _, err := e.s.RecordPoll(bgCtx, Poll{AgentID: agentA, HostName: "h", PollInterval: 15, Capabilities: caps, Docker: amd64, At: t0}); err != nil {
		t.Fatal(err)
	}
}

func planSnapshots(t *testing.T, s *Store) []string {
	t.Helper()
	plan, err := s.PurgePlan(bgCtx)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, ph := range plan {
		out = append(out, ph.SnapshotIDs...)
	}
	return out
}

// The latest deployment keeps its snapshot; a later operation that has only
// been queued does not count, since cancelling it would make the deployment
// the latest again; once that operation has started, the snapshot goes.
func TestPurgeTakesOnlySnapshotsALaterStartedOperationSuperseded(t *testing.T) {
	e := newOpEnv(t)
	orig := e.deployed(t, completedWeb)
	e.canPurge(t, purgeCaps)
	if got := planSnapshots(t, e.s); len(got) != 0 {
		t.Fatalf("the latest deployment can still be rolled back, so nothing goes: %v", got)
	}
	rb, err := e.s.CreateRollback(bgCtx, orig.ID, owner, t0, 60)
	if err != nil {
		t.Fatal(err)
	}
	if got := planSnapshots(t, e.s); len(got) != 0 {
		t.Fatalf("a queued rollback can be cancelled, so nothing goes yet: %v", got)
	}
	if ops, _ := e.s.DispatchCommands(bgCtx, e.host.ID, 120, t0); len(ops) != 1 || ops[0].ID != rb.ID {
		t.Fatalf("dispatched %+v", ops)
	}
	if got := planSnapshots(t, e.s); len(got) != 1 || got[0] != snapID {
		t.Fatalf("plan = %v, want the superseded snapshot", got)
	}
}

func TestPurgeRunLifecycle(t *testing.T) {
	e := newOpEnv(t)
	orig := e.deployed(t, completedWeb)
	e.canPurge(t, purgeCaps)
	rb, _ := e.s.CreateRollback(bgCtx, orig.ID, owner, t0, 60)
	e.s.DispatchCommands(bgCtx, e.host.ID, 120, t0)
	e.s.RecordEvents(bgCtx, agentA, rb.ID, []protocol.Event{{Seq: 1, Type: protocol.EventAccepted},
		{Seq: 2, Type: protocol.EventCompleted, Result: &protocol.Result{}}}, t0)

	run, err := e.s.StartPurge(bgCtx, owner, t0, time.Hour)
	if err != nil || len(run.Operations) != 1 {
		t.Fatalf("run = %+v, %v", run, err)
	}
	op := run.Operations[0]
	if op.Kind != protocol.CommandPurge || op.ScopeType != "host" || op.HostName != "h" {
		t.Fatalf("operation = %+v", op)
	}
	if active, _ := e.s.PurgeActive(bgCtx); !active {
		t.Error("the run is active until its operation finishes")
	}
	if runs, _ := e.s.PurgeRunsToReport(bgCtx); len(runs) != 0 {
		t.Fatal("nothing to report while a host is still purging")
	}
	if ops, _ := e.s.Operations(bgCtx, OperationFilter{}); len(ops) != 2 {
		t.Errorf("history lists deploys and rollbacks only, got %d", len(ops))
	}
	// A purge is never a "later operation" for the rollback rule.
	if err := e.s.CanRollBack(bgCtx, rb.ID); errors.Is(err, ErrNotLatest) {
		t.Error("the purge made the rollback look superseded")
	}

	cmds, _ := e.s.DispatchCommands(bgCtx, e.host.ID, 120, t0)
	if len(cmds) != 1 || cmds[0].ID != op.ID {
		t.Fatalf("dispatched %+v", cmds)
	}
	pr := &protocol.PurgeResult{Purged: []string{snapID}, PinsRemoved: 1, ImagesRemoved: 1, BytesFreed: 1 << 30}
	if _, _, err := e.s.RecordEvents(bgCtx, agentA, op.ID, []protocol.Event{{Seq: 1, Type: protocol.EventAccepted},
		{Seq: 2, Type: protocol.EventCompleted, Result: &protocol.Result{Purge: pr}}}, t0); err != nil {
		t.Fatal(err)
	}
	snaps, _ := e.s.Snapshots(bgCtx, orig.ID)
	if snaps[0].Status != SnapshotPruned {
		t.Fatalf("snapshot = %s, want pruned", snaps[0].Status)
	}
	runs, _ := e.s.PurgeRunsToReport(bgCtx)
	if len(runs) != 1 || runs[0].Operations[0].Outcome.Result.Purge.BytesFreed != 1<<30 {
		t.Fatalf("runs to report = %+v", runs)
	}
	e.s.MarkPurgeReported(bgCtx, run.ID, t0)
	if runs, _ := e.s.PurgeRunsToReport(bgCtx); len(runs) != 0 {
		t.Error("reported twice")
	}
	if got := planSnapshots(t, e.s); len(got) != 0 {
		t.Errorf("a pruned snapshot is planned again: %v", got)
	}
	if _, err := e.s.StartPurge(bgCtx, owner, t0, time.Hour); !errors.Is(err, ErrNothingToPurge) {
		t.Errorf("second purge: %v", err)
	}
}

// An agent without action:purge is skipped, and with no host able to purge
// nothing is recorded.
func TestPurgeSkipsAnAgentThatCannotPurge(t *testing.T) {
	e := newOpEnv(t)
	orig := e.deployed(t, completedWeb)
	rb, _ := e.s.CreateRollback(bgCtx, orig.ID, owner, t0, 60)
	if ops, _ := e.s.DispatchCommands(bgCtx, e.host.ID, 120, t0); len(ops) != 1 || ops[0].ID != rb.ID {
		t.Fatalf("dispatched %+v", ops)
	}
	plan, _ := e.s.PurgePlan(bgCtx)
	if len(plan) != 1 || len(plan[0].SnapshotIDs) != 1 || plan[0].Skipped == "" {
		t.Fatalf("plan = %+v", plan)
	}
	if _, err := e.s.StartPurge(bgCtx, owner, t0, time.Hour); !errors.Is(err, ErrNothingToPurge) {
		t.Fatalf("start = %v", err)
	}
}

// Migration 9 rebuilds operations: every row and every reference to it
// survives, and a purge can be stored.
func TestMigration9KeepsOperations(t *testing.T) {
	// A database with operations, events and snapshots, as before migration 9.
	path := filepath.Join(t.TempDir(), "ddum.db")
	s, err := Open(context.Background(), path, &seqIDs{})
	if err != nil {
		t.Fatal(err)
	}
	orig := setupOpEnv(t, s).deployed(t, completedWeb)
	s.Close()
	db, err := sql.Open("sqlite", dsn(path, false))
	if err != nil {
		t.Fatal(err)
	}
	var opsBefore, eventsBefore int
	db.QueryRow(`SELECT count(*) FROM operations`).Scan(&opsBefore)
	db.QueryRow(`SELECT count(*) FROM operation_events`).Scan(&eventsBefore)
	for _, q := range []string{`DELETE FROM goose_db_version WHERE version_id >= 9`, `DROP TABLE purge_runs`,
		`ALTER TABLE policies DROP COLUMN tag_pattern`,
		`DROP TABLE watches`,
		`ALTER TABLE policies DROP COLUMN wait_days`,
		`ALTER TABLE policies DROP COLUMN watch_hours`,
		`ALTER TABLE updates DROP COLUMN wait_since`,
		`ALTER TABLE containers DROP COLUMN restart_count`} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	s, err = Open(context.Background(), path, &seqIDs{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var opsAfter, eventsAfter, bad int
	s.Reader().QueryRow(`SELECT count(*) FROM operations`).Scan(&opsAfter)
	s.Reader().QueryRow(`SELECT count(*) FROM operation_events`).Scan(&eventsAfter)
	rows, err := s.Reader().Query(`PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		bad++
	}
	rows.Close()
	if opsAfter != opsBefore || eventsAfter != eventsBefore || opsBefore == 0 || bad != 0 {
		t.Fatalf("operations %d → %d, events %d → %d, foreign key problems %d", opsBefore, opsAfter, eventsBefore, eventsAfter, bad)
	}
	if op, err := s.GetOperation(bgCtx, orig.ID); err != nil || op.State != protocol.OpSucceeded {
		t.Fatalf("operation after migration = %+v, %v", op, err)
	}
	var fk int
	if err := s.w.QueryRow(`PRAGMA foreign_keys`).Scan(&fk); err != nil || fk != 1 {
		t.Errorf("foreign keys are %d after the migration, want on (%v)", fk, err)
	}
	var indexes int
	s.Reader().QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'index' AND tbl_name = 'operations' AND name LIKE 'operations_%'`).Scan(&indexes)
	if indexes != 2 {
		t.Errorf("operations has %d of its 2 indexes", indexes)
	}
}
