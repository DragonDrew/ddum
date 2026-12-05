package executor

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"

	"github.com/DragonDrew/ddum/internal/agent/docker"
	"github.com/DragonDrew/ddum/internal/ids"
	"github.com/DragonDrew/ddum/internal/protocol"
)

// purge removes snapshots the bot found can no longer be rolled back:
// each one's pin tags, then the old tag a deploy left behind when no container
// uses that image any more, so Docker deletes the image. The space freed is
// the drop in Docker's image disk usage, which counts shared layers once.
func (x *Executor) purge(ctx context.Context, p protocol.PurgePayload, progress func(step, msg string)) (*protocol.Result, error) {
	res := &protocol.PurgeResult{Purged: []string{}}
	before, beforeErr := x.Engine.ImageDiskUsage(ctx)
	containers, err := x.Engine.Containers(ctx)
	if err != nil {
		return nil, &stepError{code: protocol.FailInternal, msg: "list containers: " + err.Error()}
	}
	used := map[string]bool{}
	for _, c := range containers {
		used[c.ImageID] = true
	}
	progress(protocol.StepDeploying, "removing old rollback images")
	for _, id := range p.SnapshotIDs {
		m, err := x.loadSnapshot(id)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				res.Missing = append(res.Missing, id)
				continue
			}
			x.Log.Warn("purge: unreadable snapshot", "snapshot_id", id, "err", err)
			continue
		}
		if x.purgeSnapshot(ctx, m, used, res) {
			res.Purged = append(res.Purged, id)
		}
	}
	if beforeErr == nil {
		if after, err := x.Engine.ImageDiskUsage(ctx); err == nil && after < before {
			res.BytesFreed = before - after
		}
	}
	x.Log.Info("purge finished", "purged", len(res.Purged), "missing", len(res.Missing), "pins", res.PinsRemoved,
		"tags", res.TagsRemoved, "images", res.ImagesRemoved, "bytes_freed", res.BytesFreed)
	return &protocol.Result{Containers: []protocol.ContainerOutcome{}, Purge: res}, nil
}

// purgeSnapshot removes one snapshot's pins and unused old tags, then its
// directory. It reports false, keeping the snapshot, if a pin could not be
// removed: the next purge tries again.
func (x *Executor) purgeSnapshot(ctx context.Context, m *snapshotMeta, used map[string]bool, res *protocol.PurgeResult) bool {
	ok := true
	for _, s := range m.Services {
		if s.Pin != "" {
			if _, err := x.Engine.Image(ctx, s.Pin); err == nil {
				if err := x.Engine.Untag(ctx, s.Pin); err != nil {
					x.Log.Warn("purge: remove pin", "tag", s.Pin, "err", err)
					ok = false
					continue
				}
				res.PinsRemoved++
			}
		}
		if s.ImageID == "" {
			continue
		}
		if used[s.ImageID] {
			continue // running again, after a rollback for one: expected, so not listed
		}
		// The old tag goes only while it still names the image this snapshot
		// pinned: a tag that moved to a newer image (latest) is left alone.
		if old := oldTag(s.ImageRef); old != "" {
			if img, err := x.Engine.Image(ctx, old); err == nil && img.ID == s.ImageID {
				if err := x.Engine.Untag(ctx, old); err != nil {
					x.Log.Warn("purge: remove old tag", "tag", old, "err", err)
				} else {
					res.TagsRemoved++
				}
			}
		}
		img, err := x.Engine.Image(ctx, s.ImageID)
		switch {
		case errors.Is(err, docker.ErrNotFound):
			res.ImagesRemoved++
		case err == nil && len(img.RepoTags) > 0:
			// Pins of rollbacks that can still be used are expected; other tags
			// are someone's, so the report names them.
			var others []string
			for _, t := range img.RepoTags {
				if !strings.HasPrefix(t, "ddum-rollback/") {
					others = append(others, t)
				}
			}
			if len(others) > 0 {
				res.Kept = appendKept(res.Kept, s.ImageRef+" (also tagged "+strings.Join(others, ", ")+")")
			}
		}
	}
	if !ok {
		return false
	}
	if err := os.RemoveAll(x.snapshotDir(m.SnapshotID)); err != nil {
		x.Log.Warn("purge: remove snapshot", "snapshot_id", m.SnapshotID, "err", err)
		return false
	}
	x.Log.Info("snapshot purged", "snapshot_id", m.SnapshotID, "stack", m.StackFingerprint)
	return true
}

// oldTag is the tag reference a service ran before the deploy, or "" for a
// digest reference (repo@sha256:…), which has no tag to remove.
func oldTag(ref string) string {
	if ref == "" || strings.Contains(ref, "@") {
		return ""
	}
	return ref
}

func appendKept(kept []string, s string) []string {
	if slices.Contains(kept, s) || len(kept) >= 20 {
		return kept
	}
	return append(kept, s)
}

// checkPurge validates a purge payload before it is accepted.
func checkPurge(p protocol.PurgePayload) error {
	for _, id := range p.SnapshotIDs {
		if _, err := ids.Parse(id); err != nil {
			return errors.New("snapshot ID " + id + " is not a UUID")
		}
	}
	return nil
}
