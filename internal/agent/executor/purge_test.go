package executor

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/DragonDrew/ddum/internal/agent/docker"
	"github.com/DragonDrew/ddum/internal/ids"
	"github.com/DragonDrew/ddum/internal/protocol"
)

func purgeCommand(id string, snapshots ...string) protocol.Command {
	p := protocol.PurgePayload{OperationID: id, RunID: ids.V7{}.New(), SnapshotIDs: snapshots,
		ExpiresAt: t0.Add(time.Hour).Format(time.RFC3339)}
	b, _ := json.Marshal(p)
	return protocol.Command{OperationID: id, Type: protocol.CommandPurge, Payload: b}
}

// purgeHarness has deployed nginx 1.27 → 1.28, leaving the old image tagged
// nginx:1.27 and pinned, the way Docker does. Images are 100 MB each.
func purgeHarness(t *testing.T) (*harness, string) {
	t.Helper()
	h := newHarness(t, literalCompose, "")
	_, snap := h.deployLiteral(t)
	h.engine.Update(func(l []docker.Container, imgs map[string]docker.Image) ([]docker.Container, map[string]docker.Image) {
		imgs["nginx:1.27"] = imgs["img-old"]
		return l, imgs
	})
	h.engine.RemoveUntagged = true
	h.engine.Sizes = map[string]int64{"img-old": 100 << 20, "img-db": 100 << 20}
	return h, snap
}

func purgeResult(t *testing.T, evs []protocol.Event) *protocol.PurgeResult {
	t.Helper()
	got := last(evs)
	if got.Type != protocol.EventCompleted || got.Result == nil || got.Result.Purge == nil {
		t.Fatalf("purge: %s %+v", types(evs), got)
	}
	return got.Result.Purge
}

// The pin and the old tag go, so Docker deletes the old image, and the
// space freed is the drop in image disk usage.
func TestPurgeRemovesThePinAndTheUnusedOldImage(t *testing.T) {
	h, snap := purgeHarness(t)
	pr := purgeResult(t, h.run(purgeCommand(ids.V7{}.New(), snap)))
	if len(pr.Purged) != 1 || pr.Purged[0] != snap || pr.PinsRemoved != 1 || pr.TagsRemoved != 1 || pr.ImagesRemoved != 1 {
		t.Fatalf("result = %+v", pr)
	}
	if pr.BytesFreed != 100<<20 {
		t.Errorf("bytes freed = %d, want the old image's 100 MB", pr.BytesFreed)
	}
	if _, err := h.engine.Image(context.Background(), "img-old"); err == nil {
		t.Error("the old image is still there")
	}
	if _, err := os.Stat(h.x.snapshotDir(snap)); !os.IsNotExist(err) {
		t.Errorf("the snapshot directory is still there: %v", err)
	}
	if got := h.x.AvailableSnapshots(context.Background())["compose:app"]; len(got) != 0 {
		t.Errorf("a purged snapshot is still reported: %v", got)
	}
}

// An image a container uses keeps its tag; only the pin goes.
func TestPurgeKeepsAnImageAContainerUses(t *testing.T) {
	h, snap := purgeHarness(t)
	h.engine.Update(func(l []docker.Container, imgs map[string]docker.Image) ([]docker.Container, map[string]docker.Image) {
		return append(l, docker.Container{ID: "other", Name: "other", ImageRef: "nginx:1.27", ImageID: "img-old", State: "exited"}), imgs
	})
	pr := purgeResult(t, h.run(purgeCommand(ids.V7{}.New(), snap)))
	if pr.PinsRemoved != 1 || pr.TagsRemoved != 0 || pr.ImagesRemoved != 0 || pr.BytesFreed != 0 || len(pr.Kept) != 0 {
		t.Fatalf("result = %+v", pr)
	}
	if _, err := h.engine.Image(context.Background(), "nginx:1.27"); err != nil {
		t.Error("the tag a stopped container uses was removed")
	}
}

// A tag that moved on to a newer image (latest) is not the old image's.
func TestPurgeLeavesATagThatMovedOn(t *testing.T) {
	h, snap := purgeHarness(t)
	h.engine.Update(func(l []docker.Container, imgs map[string]docker.Image) ([]docker.Container, map[string]docker.Image) {
		imgs["nginx:1.27"] = imgs["img-db"]
		return l, imgs
	})
	pr := purgeResult(t, h.run(purgeCommand(ids.V7{}.New(), snap)))
	if pr.TagsRemoved != 0 || pr.ImagesRemoved != 1 {
		t.Fatalf("result = %+v (the pin was the old image's last tag, so it goes with the pin)", pr)
	}
	if img, err := h.engine.Image(context.Background(), "nginx:1.27"); err != nil || img.ID != "img-db" {
		t.Error("a tag naming another image was removed")
	}
}

// A snapshot the agent no longer has is reported missing, so the bot stops
// asking for it; a bad ID refuses the whole command.
func TestPurgeReportsMissingSnapshotsAndRefusesBadIDs(t *testing.T) {
	h, snap := purgeHarness(t)
	gone := ids.V7{}.New()
	pr := purgeResult(t, h.run(purgeCommand(ids.V7{}.New(), snap, gone)))
	if len(pr.Missing) != 1 || pr.Missing[0] != gone || len(pr.Purged) != 1 {
		t.Fatalf("result = %+v", pr)
	}
	evs := h.run(purgeCommand(ids.V7{}.New(), "../../etc"))
	if last(evs).Type != protocol.EventRejected || last(evs).Code != protocol.FailUnsafe {
		t.Fatalf("bad ID: %s %+v", types(evs), last(evs))
	}
}
