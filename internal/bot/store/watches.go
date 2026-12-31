package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/DragonDrew/ddum/internal/bot/domain"
	"github.com/DragonDrew/ddum/internal/protocol"
)

// Watching updated containers after their deployment has passed its checks.
// The agents already report health, state and restart counts, so this
// needs nothing from them.
const (
	// watchRestarts is how many restarts since the update are reported.
	watchRestarts = 3
	// watchSettle is how long a container must stay unhealthy or restarting
	// before it is reported, so a short blip isn't.
	watchSettle = 2 * time.Minute
)

// Troubled is a watched container that was reported.
type Troubled struct {
	ContainerID string
	Name        string
	Problem     string // "is unhealthy"
	Since       time.Time
	Logs        string // its last log lines, once the agent has sent them
}

// syncWatches runs when a deployment or rollback finishes. Whatever it touched
// is no longer watched for an earlier one, and a successful deployment starts
// watching its containers for their watch_hours.
func (s *Store) syncWatches(ctx context.Context, tx *sql.Tx, op Operation, state string, out OperationOutcome, at time.Time) error {
	if ChangedNothing(state, out.Code) {
		return nil
	}
	// ddum can't roll back an agent update, and an agent that doesn't come up
	// has already been put back or is reported offline.
	watch := op.Kind == protocol.CommandDeploy && state == protocol.OpSucceeded && !op.Payload.AgentUpdate
	policies, err := policiesTx(ctx, tx)
	if err != nil {
		return err
	}
	for _, t := range op.Payload.Targets {
		for _, svc := range t.Services {
			if _, err := tx.ExecContext(ctx, `UPDATE watches SET ended_at = ? WHERE container_id = ? AND ended_at IS NULL`,
				FormatTime(at), svc.ContainerID); err != nil {
				return err
			}
			if !watch {
				continue
			}
			c, err := scanContainer(tx.QueryRowContext(ctx, `SELECT `+containerColumns+containerFrom+` WHERE c.id = ?`, svc.ContainerID))
			if err != nil {
				return err
			}
			hours := domain.ResolvePolicy(Chain(policies, c.HostID, c.StackID, c.GroupID, c.ID), domain.LabelIgnore(c.DdumLabels)).WatchHours
			if hours <= 0 {
				continue
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO watches (id, operation_id, container_id, started_at, until) VALUES (?, ?, ?, ?, ?)`,
				s.ids.New(), op.ID, c.ID, FormatTime(at), FormatTime(at.Add(time.Duration(hours)*time.Hour))); err != nil {
				return err
			}
		}
	}
	return nil
}

// watchRow is an open watch with what its container's host last reported.
type watchRow struct {
	id, opID, containerID, dockerID, problem, problemSince, until string
	base, restarts                                                int
	nowDockerID, state, health, running, wanted                   string
	reported                                                      bool // the host answers and has reported since the update
	busy                                                          bool // another operation is changing the container
}

// SweepWatches looks at every watched container and returns the deployments
// with newly reported trouble. Each container is reported once per deployment;
// its watch then ends, as it does when its time is up or when something else
// replaced the version it was started for.
func (s *Store) SweepWatches(ctx context.Context, at time.Time) ([]string, error) {
	var ops []string
	err := s.WriteTx(ctx, func(tx *sql.Tx) error {
		ops = nil
		rows, err := tx.QueryContext(ctx, `SELECT w.id, w.operation_id, w.container_id, COALESCE(w.docker_id,''), w.base_restarts,
				COALESCE(w.problem,''), COALESCE(w.problem_since,''), w.until,
				COALESCE(c.docker_id,''), c.restart_count, COALESCE(c.runtime_state,''), COALESCE(c.health,''), c.running_digests_json,
				COALESCE((SELECT image_digest FROM desired_states d WHERE d.operation_id = w.operation_id AND d.container_id = w.container_id LIMIT 1),''),
				c.presence = 'present' AND h.connectivity = 'online' AND h.removed_at IS NULL AND COALESCE(h.last_inventory_at,'') > w.started_at,
				EXISTS (SELECT 1 FROM desired_states d WHERE d.container_id = w.container_id AND d.status = 'pending')
			FROM watches w JOIN containers c ON c.id = w.container_id JOIN stacks s ON s.id = c.stack_id JOIN hosts h ON h.id = s.host_id
			WHERE w.ended_at IS NULL ORDER BY w.started_at, w.id`)
		if err != nil {
			return err
		}
		var ws []watchRow
		for rows.Next() {
			var w watchRow
			if err := rows.Scan(&w.id, &w.opID, &w.containerID, &w.dockerID, &w.base, &w.problem, &w.problemSince, &w.until,
				&w.nowDockerID, &w.restarts, &w.state, &w.health, &w.running, &w.wanted, &w.reported, &w.busy); err != nil {
				rows.Close()
				return err
			}
			ws = append(ws, w)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		for _, w := range ws {
			alert, err := s.sweepWatch(ctx, tx, w, at)
			if err != nil {
				return err
			}
			if alert && !slices.Contains(ops, w.opID) {
				ops = append(ops, w.opID)
			}
		}
		return nil
	})
	return ops, err
}

func (s *Store) sweepWatch(ctx context.Context, tx *sql.Tx, w watchRow, at time.Time) (alert bool, err error) {
	now := FormatTime(at)
	end := func() error {
		_, err := tx.ExecContext(ctx, `UPDATE watches SET ended_at = ? WHERE id = ?`, now, w.id)
		return err
	}
	if w.until <= now {
		return false, end()
	}
	if !w.reported || w.busy {
		return false, nil // what is stored may be out of date
	}
	var running []string
	if json.Unmarshal([]byte(w.running), &running) == nil && len(running) > 0 && w.wanted != "" && !runsDigest(running, w.wanted) {
		return false, end() // changed outside ddum since; that is reported as drift
	}
	was, wasSince := w.problem, w.problemSince
	switch {
	case w.dockerID != w.nowDockerID:
		// The first report, or the same version recreated: count from here.
		w.dockerID, w.base, was, wasSince = w.nowDockerID, w.restarts, "", ""
	case w.restarts < w.base:
		w.base = w.restarts // Docker starts again from 0 after a manual start
	}
	problem, settle := "", watchSettle
	switch n := w.restarts - w.base; {
	case n >= watchRestarts:
		problem, settle = fmt.Sprintf("has restarted %d times since the update", n), 0
	case w.health == "unhealthy":
		problem = "is unhealthy"
	case w.state == "restarting":
		problem = "keeps restarting"
	}
	since := wasSince
	if problem == "" {
		since = ""
	} else if was == "" {
		since = now
	}
	if problem != "" && since <= FormatTime(at.Add(-settle)) {
		alert = true
	}
	var alerted any
	if alert {
		alerted = now
		if err := s.audit(ctx, tx, Actor{Kind: "system"}, at, "watch.alerted", "container", w.containerID,
			map[string]any{"operation_id": w.opID, "problem": problem}); err != nil {
			return false, err
		}
	}
	_, err = tx.ExecContext(ctx, `UPDATE watches SET docker_id = ?, base_restarts = ?, problem = ?, problem_since = ?,
		alerted_at = ?5, ended_at = ?5 WHERE id = ?6`, nullString(w.dockerID), w.base, nullString(problem), nullString(since), alerted, w.id)
	return alert, err
}

// TroubledBy returns the containers reported after a deployment.
func (s *Store) TroubledBy(ctx context.Context, opID string) ([]Troubled, error) {
	rows, err := s.r.QueryContext(ctx, `SELECT w.container_id, c.display_name, w.problem, w.problem_since, COALESCE(w.logs,'') FROM watches w
		JOIN containers c ON c.id = w.container_id WHERE w.operation_id = ? AND w.alerted_at IS NOT NULL
		ORDER BY c.display_name COLLATE NOCASE`, opID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Troubled
	for rows.Next() {
		var t Troubled
		var since string
		if err := rows.Scan(&t.ContainerID, &t.Name, &t.Problem, &since, &t.Logs); err != nil {
			return nil, err
		}
		t.Since = parseOpt(since)
		out = append(out, t)
	}
	return out, rows.Err()
}

// logsWantedFor is how long after a report the agent is asked for the log.
const logsWantedFor = time.Hour

// LogsWanted lists the Docker IDs of a host's containers that were reported
// after a deployment and whose log has not arrived. A container replaced since
// is left out: its log is gone.
func (s *Store) LogsWanted(ctx context.Context, hostID string, at time.Time) ([]string, error) {
	rows, err := s.r.QueryContext(ctx, `SELECT DISTINCT w.docker_id FROM watches w JOIN containers c ON c.id = w.container_id
		JOIN stacks s ON s.id = c.stack_id WHERE w.alerted_at IS NOT NULL AND w.logs IS NULL AND w.alerted_at > ?
		AND s.host_id = ? AND w.docker_id = c.docker_id LIMIT 5`, FormatTime(at.Add(-logsWantedFor)), hostID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// RecordLogs stores the logs an agent sent for its own host's containers, and
// returns the deployments that now have some to show. Anything not asked for
// is ignored.
func (s *Store) RecordLogs(ctx context.Context, agentID string, logs []protocol.ContainerLog) ([]string, error) {
	var ops []string
	err := s.WriteTx(ctx, func(tx *sql.Tx) error {
		ops = nil
		for _, l := range logs {
			rows, err := tx.QueryContext(ctx, `UPDATE watches SET logs = ? WHERE docker_id = ? AND alerted_at IS NOT NULL AND logs IS NULL
				AND container_id IN (SELECT c.id FROM containers c JOIN stacks s ON s.id = c.stack_id
					JOIN hosts h ON h.id = s.host_id WHERE h.agent_id = ?) RETURNING operation_id`,
				lastText(l.Text, protocol.MaxLogBytes), l.DockerID, agentID)
			if err != nil {
				return err
			}
			for rows.Next() {
				var id string
				if err := rows.Scan(&id); err != nil {
					rows.Close()
					return err
				}
				if l.Text != "" && !slices.Contains(ops, id) {
					ops = append(ops, id)
				}
			}
			err = rows.Err()
			rows.Close()
			if err != nil {
				return err
			}
		}
		return nil
	})
	return ops, err
}

// lastText is the end of s, at most n bytes, cut between characters.
func lastText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[len(s)-n:], "")
}

// WatchedUntil is when the last of a deployment's running watches ends, or
// zero when nothing is watched for it.
func (s *Store) WatchedUntil(ctx context.Context, opID string) (time.Time, error) {
	var until string
	err := s.r.QueryRowContext(ctx, `SELECT COALESCE(MAX(until),'') FROM watches WHERE operation_id = ? AND ended_at IS NULL`, opID).Scan(&until)
	return parseOpt(until), err
}
