package discord

import (
	"context"
	"strings"
	"testing"

	"github.com/bwmarrin/discordgo"

	"github.com/DragonDrew/ddum/internal/bot/domain"
	"github.com/DragonDrew/ddum/internal/bot/scheduler"
	"github.com/DragonDrew/ddum/internal/bot/store"
	"github.com/DragonDrew/ddum/internal/protocol"
)

// menus returns a message's select menus by their custom ID's last part.
func menus(m Message) map[string]discordgo.SelectMenu {
	out := map[string]discordgo.SelectMenu{}
	for _, row := range m.Components {
		if ar, ok := row.(discordgo.ActionsRow); ok {
			for _, c := range ar.Components {
				if menu, ok := c.(discordgo.SelectMenu); ok {
					parts := strings.Split(menu.CustomID, ":")
					out[parts[len(parts)-1]] = menu
				}
			}
		}
	}
	return out
}

func pick(customID string, value string) Interaction {
	it := click(customID, "panel")
	it.Values = []string{value}
	return it
}

// The panel shows the default schedule and its next runs; the menus change a
// draft that shows what Set would do, and Set stores it.
func TestPurgeSchedulePanel(t *testing.T) {
	e := newEnv(t)
	r := e.do(cmd("purge", "schedule", nil))
	s := text(r)
	if !strings.Contains(s, "Weekly on Sunday at 03:00") || !strings.Contains(s, "Next: <t:") {
		t.Fatalf("panel:\n%s", s)
	}
	m := menus(r.Message)
	if len(m) != 3 || len(m["day"].Options) != 7 || len(m["hour"].Options) != 24 {
		t.Fatalf("menus = %v", m)
	}

	r = e.do(pick(m["freq"].CustomID, domain.PurgeMonthly))
	if r.Kind != RespUpdate || !strings.Contains(text(r), "With Set:** Monthly on the 1st at 03:00") {
		t.Fatalf("draft:\n%s", text(r))
	}
	m = menus(r.Message)
	if len(m["day"].Options) != 25 {
		t.Fatalf("monthly days = %d", len(m["day"].Options))
	}
	r = e.do(pick(m["hour"].CustomID, "22"))
	if !strings.Contains(text(r), "Monthly on the 1st at 22:00") {
		t.Fatalf("hour:\n%s", text(r))
	}
	ps, _ := scheduler.LoadPurgeSchedule(context.Background(), e.db, e.now)
	if ps.Cron != domain.DefaultPurgeCron {
		t.Fatal("a menu change saved the schedule before Set")
	}
	var save string
	for id := range buttons(r.Message) {
		if strings.HasPrefix(id, customID(actPurgeSave)) {
			save = id
		}
	}
	r = e.do(click(save, "panel"))
	if !strings.Contains(text(r), "Purge schedule set") || len(r.Message.Components) != 0 {
		t.Fatalf("saved:\n%s", text(r))
	}
	ps, _ = scheduler.LoadPurgeSchedule(context.Background(), e.db, e.now)
	if ps.Cron != "0 22 1 * *" {
		t.Fatalf("stored %q", ps.Cron)
	}

	r = e.do(pick(m["freq"].CustomID, domain.PurgeOff))
	if m := menus(r.Message); len(m) != 1 {
		t.Errorf("off needs no day or time menus: %v", m)
	}
}

func TestPurgeScheduleTakesCron(t *testing.T) {
	e := newEnv(t)
	if r := e.do(cmd("purge", "schedule", map[string]string{optCron: "*/30  2-4 * * *"})); !strings.Contains(text(r), "Purge schedule set") {
		t.Fatalf("cron:\n%s", text(r))
	}
	ps, _ := scheduler.LoadPurgeSchedule(context.Background(), e.db, e.now)
	if ps.Cron != "*/30 2-4 * * *" {
		t.Fatalf("stored %q", ps.Cron)
	}
	if r := e.do(cmd("purge", "schedule", map[string]string{optCron: "every sunday"})); !r.Ephemeral || !strings.Contains(text(r), "doesn't work") {
		t.Fatalf("bad cron: %+v", r)
	}
	e.do(cmd("purge", "schedule", map[string]string{optCron: "OFF"}))
	if ps, _ := scheduler.LoadPurgeSchedule(context.Background(), e.db, e.now); ps.Cron != domain.PurgeOff {
		t.Fatalf("off stored as %q", ps.Cron)
	}
}

func TestPurgeRunWithNothingToPurge(t *testing.T) {
	e := newEnv(t)
	if r := e.do(cmd("purge", "run", nil)); !strings.Contains(text(r), "Nothing to purge") || len(buttons(r.Message)) != 0 {
		t.Fatalf("run:\n%s", text(r))
	}
}

// The report lists every host: what each removed and freed, one that was
// offline, one whose agent is too old, and one with nothing to remove.
func TestPurgeReport(t *testing.T) {
	ok := store.Operation{HostName: "host-a", State: protocol.OpSucceeded, Outcome: store.OperationOutcome{Result: &protocol.Result{
		Purge: &protocol.PurgeResult{Purged: []string{"a", "b"}, PinsRemoved: 3, ImagesRemoved: 2, BytesFreed: 3 << 29,
			Kept: []string{"postgres:16 (also tagged postgres:stable)"}}}}}
	offline := store.Operation{HostName: "host-b", State: protocol.OpExpired}
	run := store.PurgeRun{InitiatorKind: "policy", Operations: []store.Operation{ok, offline},
		Skipped: []store.PurgeHost{{HostName: "host-c", Skipped: "its agent is too old to purge (update it)", SnapshotIDs: []string{"c"}},
			{HostName: "host-d"}}}
	s := text(Response{Message: purgeReport(run)})
	for _, want := range []string{"Freed **1.5 GB**: 2 snapshots and 2 images removed", "host-a: 2 snapshots · 3 pins · 2 images removed · **1.5 GB** freed",
		"Kept: postgres:16", "host-b: 🔴 offline", "host-c: ⛔ skipped: its agent is too old", "host-d: nothing to remove", "Scheduled"} {
		if !strings.Contains(s, want) {
			t.Errorf("report lacks %q:\n%s", want, s)
		}
	}
}

func TestBytesText(t *testing.T) {
	for n, want := range map[int64]string{0: "0 B", 1023: "1023 B", 1536: "1.5 KB", 5 << 20: "5.0 MB", 3 << 29: "1.5 GB"} {
		if got := bytesText(n); got != want {
			t.Errorf("%d = %q, want %q", n, got, want)
		}
	}
}
