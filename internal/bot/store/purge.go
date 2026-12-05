package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/DragonDrew/ddum/internal/bot/domain"
	"github.com/DragonDrew/ddum/internal/protocol"
)

// Purge removes the rollback images of deployments that can no longer
// be rolled back. The rule is the rollback rule's "a later operation changed
// this", counting only later operations that have started: a queued or
// scheduled one can still be cancelled, which would make the deployment the
// latest again, and a purge cannot be undone.

// PurgeHost is one host's part of a purge: the snapshots it can remove and
// the stacks they belong to, or why it is skipped.
type PurgeHost struct {
	HostID      string
	HostName    string
	SnapshotIDs []string
	Stacks      []string // display names, sorted
	Skipped     string   // non-empty: not purged, and why
}

// PurgeRun is one purge across every host.
type PurgeRun struct {
	ID                 string
	InitiatorKind      string
	InitiatorDiscordID string
	Skipped            []PurgeHost
	CreatedAt          time.Time
	ReportedAt         time.Time
	Operations         []Operation
}

// ErrNothingToPurge is returned when no host has anything to purge.
var ErrNothingToPurge = errors.New("nothing to purge")

// purgeableStates are the finished states of a deployment with snapshots.
const purgeableStates = `'succeeded','failed','partially_failed','interrupted'`

// PurgePlan lists, per host that is not removed, the snapshots a purge would
// remove now. Hosts with nothing to remove are listed too, with no snapshots.
func (s *Store) PurgePlan(ctx context.Context) ([]PurgeHost, error) {
	return purgePlan(ctx, s.r)
}

func purgePlan(ctx context.Context, q querier) ([]PurgeHost, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+hostColumns+hostFrom+` WHERE h.removed_at IS NULL ORDER BY h.display_name`)
	if err != nil {
		return nil, err
	}
	var hosts []Host
	for rows.Next() {
		h, err := scanHost(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		hosts = append(hosts, h)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	snaps, err := purgeableSnapshots(ctx, q)
	if err != nil {
		return nil, err
	}
	var out []PurgeHost
	for _, h := range hosts {
		ph := PurgeHost{HostID: h.ID, HostName: h.DisplayName}
		stacks := map[string]bool{}
		for _, sn := range snaps {
			if sn.HostID == h.ID {
				ph.SnapshotIDs = append(ph.SnapshotIDs, sn.ID)
				stacks[sn.stackName] = true
			}
		}
		for name := range stacks {
			ph.Stacks = append(ph.Stacks, name)
		}
		sort.Strings(ph.Stacks)
		switch {
		case h.Approval != domain.ApprovalApproved:
			ph.Skipped = "waiting for approval"
		case !slices.Contains(h.Capabilities, protocol.CapActionPurge):
			ph.Skipped = "its agent is too old to purge (update it)"
		}
		out = append(out, ph)
	}
	return out, nil
}

type purgeSnapshot struct {
	Snapshot
	stackName string
}

// purgeableSnapshots are the snapshots, not yet pruned, of finished
// deployments superseded by a later operation that has started.
func purgeableSnapshots(ctx context.Context, q querier) ([]purgeSnapshot, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+opColumns+opFrom+` WHERE o.kind = 'deploy' AND o.state IN (`+purgeableStates+`)
		AND EXISTS (SELECT 1 FROM rollback_snapshots rs WHERE rs.operation_id = o.id AND rs.status <> 'pruned')
		ORDER BY o.created_at, o.id`)
	if err != nil {
		return nil, err
	}
	var ops []Operation
	for rows.Next() {
		op, err := scanOp(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		ops = append(ops, op)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	var out []purgeSnapshot
	for _, op := range ops {
		later, err := laterStarted(ctx, q, op)
		if err != nil {
			return nil, err
		}
		if !later {
			continue
		}
		snaps, err := snapshotsOf(ctx, q, op.ID)
		if err != nil {
			return nil, err
		}
		for _, sn := range snaps {
			if sn.Status == SnapshotPruned {
				continue
			}
			var name string
			if err := q.QueryRowContext(ctx, `SELECT COALESCE((SELECT display_name FROM stacks WHERE id = ?), '')`, sn.StackID).Scan(&name); err != nil {
				return nil, err
			}
			out = append(out, purgeSnapshot{Snapshot: sn, stackName: name})
		}
	}
	return out, nil
}

// laterStarted reports whether a deploy or rollback created after op, on its
// scope or on any stack it touched, has started.
func laterStarted(ctx context.Context, q querier, op Operation) (bool, error) {
	scopes := []any{op.ScopeID}
	for _, t := range op.Payload.Targets {
		scopes = append(scopes, t.StackID)
	}
	in := `(?` + strings.Repeat(",?", len(scopes)-1) + `)`
	args := append(append([]any{op.ID, FormatTime(op.CreatedAt)}, scopes...), scopes...)
	var n int
	err := q.QueryRowContext(ctx, `SELECT count(*) FROM operations o WHERE o.id <> ? AND o.created_at >= ?
		AND o.kind IN ('deploy','rollback') AND o.state NOT IN ('queued','cancelled','expired')
		AND (o.scope_id IN `+in+` OR EXISTS (
			SELECT 1 FROM json_each(o.payload_json, '$.targets') t WHERE json_extract(t.value, '$.stack_id') IN `+in+`))`,
		args...).Scan(&n)
	return n > 0, err
}

// StartPurge records a purge run and queues one purge operation for each host
// that has something to remove and can. The other hosts are kept on
// the run as Skipped, with a reason or with nothing to remove, so the report
// lists every host. It returns ErrNothingToPurge, recording
// nothing, when no host can purge anything.
func (s *Store) StartPurge(ctx context.Context, by Actor, at time.Time, expiry time.Duration) (PurgeRun, error) {
	var run PurgeRun
	err := s.WriteTx(ctx, func(tx *sql.Tx) error {
		plan, err := purgePlan(ctx, tx)
		if err != nil {
			return err
		}
		var start []PurgeHost
		var skipped []PurgeHost
		for _, ph := range plan {
			if len(ph.SnapshotIDs) == 0 || ph.Skipped != "" {
				skipped = append(skipped, ph) // the report lists every host
			} else {
				start = append(start, ph)
			}
		}
		if len(start) == 0 {
			return ErrNothingToPurge
		}
		runID := s.ids.New()
		now := FormatTime(at)
		sj, _ := json.Marshal(skipped)
		if _, err := tx.ExecContext(ctx, `INSERT INTO purge_runs (id, initiator_kind, initiator_discord_id, skipped_json, created_at)
			VALUES (?, ?, ?, ?, ?)`, runID, by.Kind, nullString(by.DiscordID), string(sj), now); err != nil {
			return err
		}
		expires := at.Add(expiry)
		for _, ph := range start {
			host, err := getHost(ctx, tx, `h.id = ?`, ph.HostID)
			if err != nil {
				return err
			}
			id := s.ids.New()
			pj, _ := json.Marshal(protocol.PurgePayload{OperationID: id, RunID: runID, IssuedAt: at.UTC().Format(time.RFC3339),
				ExpiresAt: expires.UTC().Format(time.RFC3339), SnapshotIDs: ph.SnapshotIDs})
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO operations (id, kind, agent_id, host_id, scope_type, scope_id, payload_json, state,
				                        attempt, expires_at, initiator_kind, initiator_discord_id, created_at, updated_at)
				VALUES (?, 'purge', ?, ?, 'host', ?, ?, 'queued', 0, ?, ?, ?, ?, ?)`,
				id, host.AgentID, host.ID, host.ID, string(pj), FormatTime(expires), by.Kind, nullString(by.DiscordID), now, now); err != nil {
				return err
			}
		}
		if err := s.audit(ctx, tx, by, at, "purge.started", "purge_run", runID,
			map[string]any{"hosts": len(start), "skipped": len(skipped)}); err != nil {
			return err
		}
		run, err = getPurgeRun(ctx, tx, runID)
		return err
	})
	return run, err
}

// GetPurgeRun returns a purge run with its operations.
func (s *Store) GetPurgeRun(ctx context.Context, id string) (PurgeRun, error) {
	return getPurgeRun(ctx, s.r, id)
}

func getPurgeRun(ctx context.Context, q querier, id string) (PurgeRun, error) {
	var r PurgeRun
	var discordID, skipped, created, reported string
	err := q.QueryRowContext(ctx, `SELECT id, initiator_kind, COALESCE(initiator_discord_id,''), skipped_json, created_at,
		COALESCE(reported_at,'') FROM purge_runs WHERE id = ?`, id).Scan(&r.ID, &r.InitiatorKind, &discordID, &skipped, &created, &reported)
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	if err != nil {
		return r, err
	}
	r.InitiatorDiscordID = discordID
	json.Unmarshal([]byte(skipped), &r.Skipped)
	r.CreatedAt, r.ReportedAt = parseOpt(created), parseOpt(reported)
	rows, err := q.QueryContext(ctx, `SELECT `+opColumns+opFrom+` WHERE o.kind = 'purge'
		AND json_extract(o.payload_json, '$.run_id') = ? ORDER BY h.display_name`, id)
	if err != nil {
		return r, err
	}
	defer rows.Close()
	for rows.Next() {
		op, err := scanOp(rows)
		if err != nil {
			return r, err
		}
		r.Operations = append(r.Operations, op)
	}
	return r, rows.Err()
}

// PurgeRunsToReport returns runs whose operations have all finished and whose
// report has not been posted yet, oldest first.
func (s *Store) PurgeRunsToReport(ctx context.Context) ([]PurgeRun, error) {
	ids, err := idsWhere(ctx, s.r, `SELECT r.id FROM purge_runs r WHERE r.reported_at IS NULL AND NOT EXISTS (
		SELECT 1 FROM operations o WHERE o.kind = 'purge' AND json_extract(o.payload_json, '$.run_id') = r.id
			AND o.finished_at IS NULL) ORDER BY r.created_at, r.id`)
	if err != nil {
		return nil, err
	}
	var out []PurgeRun
	for _, id := range ids {
		r, err := s.GetPurgeRun(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

// MarkPurgeReported records that a run's report was posted.
func (s *Store) MarkPurgeReported(ctx context.Context, id string, at time.Time) error {
	return s.WriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE purge_runs SET reported_at = ? WHERE id = ?`, FormatTime(at), id)
		return err
	})
}

// PurgeActive reports whether a purge run is still waiting for a host.
func (s *Store) PurgeActive(ctx context.Context) (bool, error) {
	var n int
	err := s.r.QueryRowContext(ctx, `SELECT count(*) FROM operations WHERE kind = 'purge' AND finished_at IS NULL`).Scan(&n)
	return n > 0, err
}

// afterPurge marks the snapshots a purge removed, or found gone, as pruned:
// they will never be available again.
func afterPurge(ctx context.Context, tx *sql.Tx, op Operation, out OperationOutcome) error {
	if out.Result == nil || out.Result.Purge == nil {
		return nil
	}
	for _, id := range append(append([]string{}, out.Result.Purge.Purged...), out.Result.Purge.Missing...) {
		if _, err := tx.ExecContext(ctx, `UPDATE rollback_snapshots SET status = 'pruned' WHERE id = ? AND host_id = ?`, id, op.HostID); err != nil {
			return err
		}
	}
	return nil
}

// Audit records one audit event on its own.
func (s *Store) Audit(ctx context.Context, by Actor, at time.Time, action, targetType, targetID string, details any) error {
	return s.WriteTx(ctx, func(tx *sql.Tx) error {
		return s.audit(ctx, tx, by, at, action, targetType, targetID, details)
	})
}
