package discord

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DragonDrew/ddum/internal/bot/store"
	"github.com/DragonDrew/ddum/internal/protocol"
)

// batchHost is a host that can deploy, with an update for each stack.
func (e *env) batchHost(t *testing.T, names ...string) {
	t.Helper()
	e.hostWithStacks(t, names...)
	if _, err := e.db.RecordPoll(context.Background(), store.Poll{AgentID: agentA, HostName: "host-3", PollInterval: 15,
		Capabilities: []string{protocol.CapActionDeploy, protocol.CapActionRollback, protocol.CapTagChangeEdit},
		Docker:       protocol.DockerInfo{Arch: "amd64"}, At: e.now}); err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		e.detect(t, n, "1.28")
	}
}

func (e *env) button(t *testing.T, m Message, action string) string {
	t.Helper()
	for id := range buttons(m) {
		if strings.HasPrefix(id, "v1:"+action) && (len(id) == len("v1:"+action) || id[len("v1:"+action)] == ':') {
			return id
		}
	}
	t.Fatalf("no %s button in %v:\n%s", action, buttons(m), text(Response{Message: m}))
	return ""
}

// finishNext runs the host's next operation to its end.
func (e *env) finishNext(t *testing.T, final protocol.Event) store.Operation {
	t.Helper()
	ctx := context.Background()
	ops, err := e.db.DispatchCommands(ctx, e.hostID(t), 120, e.now)
	if err != nil || len(ops) != 1 {
		t.Fatalf("dispatch: %d %v", len(ops), err)
	}
	final.Seq = 2
	_, tr, err := e.db.RecordEvents(ctx, agentA, ops[0].ID, []protocol.Event{{Seq: 1, Type: protocol.EventAccepted}, final}, e.now)
	if err != nil {
		t.Fatal(err)
	}
	e.notify.OperationFinished(ctx, tr.Operation)
	return tr.Operation
}

func failedEvent(log string) protocol.Event {
	return protocol.Event{Type: protocol.EventFailed, Code: protocol.FailVerify, Message: "web is unhealthy", Result: &protocol.Result{
		Containers: []protocol.ContainerOutcome{{IdentityKey: "web", Outcome: protocol.OutcomeFailed, Message: "unhealthy", Logs: log}}}}
}

func TestApproveAllFromTheList(t *testing.T) {
	e := newEnv(t)
	e.notify.Mention = []string{ownerID}
	e.batchHost(t, "app", "db", "web")
	list := e.do(cmd("update", "list", nil))
	ask := e.do(click(e.button(t, list.Message, actApproveAll), "card"))
	s := text(ask)
	if !strings.Contains(s, "Approve 3 updates in 3 stacks and groups?") || strings.Count(s, "1.28") < 3 {
		t.Fatalf("confirmation:\n%s", s)
	}
	checkLimits(t, ask.Message)
	if ops, _ := e.db.Operations(context.Background(), store.OperationFilter{}); len(ops) != 0 {
		t.Fatal("asking approved something")
	}
	done := e.do(click(e.button(t, ask.Message, actApproveAllOK), "card"))
	if !strings.Contains(text(done), "0 of 3 finished") {
		t.Fatalf("approved:\n%s", text(done))
	}
	// A success shows on the card only; a failure gets its own, with a ping.
	e.gw.Sent = nil
	e.finishNext(t, completedEvent())
	if e.gw.SentCount() != 0 || !strings.Contains(text(Response{Message: e.current("card").Message}), "1 of 3 finished") {
		t.Fatalf("after one: %d messages\n%s", e.gw.SentCount(), text(Response{Message: e.current("card").Message}))
	}
	e.finishNext(t, failedEvent("panic: no database"))
	if e.gw.SentCount() != 1 || !slices.Equal(e.gw.Last().Message.Ping, []string{ownerID}) || !strings.Contains(last(e), "panic: no database") {
		t.Fatalf("failure: %d messages\n%s", e.gw.SentCount(), last(e))
	}
	// The third is cancelled from the card, and is pending again.
	e.do(click(e.button(t, e.current("card").Message, actBatchCancel), "card"))
	r := e.do(cmd("update", "list", nil))
	if !strings.Contains(text(r), "1.28") {
		t.Fatalf("list after the cancel:\n%s", text(r))
	}
	card, err := batchMessage(context.Background(), e.db, mustBatch(t, e, "card"))
	if err != nil || !strings.Contains(text(Response{Message: card}), "1 of 3 deployed, 1 failed") || len(buttons(card)) != 0 {
		t.Fatalf("final card: %v\n%s", err, text(Response{Message: card}))
	}
}

func mustBatch(t *testing.T, e *env, messageID string) []string {
	t.Helper()
	ids, err := e.db.EntitiesAt(context.Background(), entityBatch, channel, messageID)
	if err != nil || len(ids) == 0 {
		t.Fatalf("batch: %v %v", ids, err)
	}
	return ids
}

// Something found after the card was shown is never approved unseen.
func TestApproveAllShowsAChangedListAgain(t *testing.T) {
	e := newEnv(t)
	e.batchHost(t, "app", "db")
	ask := e.do(click(customID(actApproveAll, allHosts), "card"))
	e.detect(t, "db", "1.29")
	r := e.do(click(e.button(t, ask.Message, actApproveAllOK), "card"))
	if !strings.Contains(text(r), "The list changed") || !strings.Contains(text(r), "1.29") {
		t.Fatalf("changed list:\n%s", text(r))
	}
	if ops, _ := e.db.Operations(context.Background(), store.OperationFilter{}); len(ops) != 0 {
		t.Fatal("approved unseen")
	}
	if r = e.do(click(e.button(t, r.Message, actApproveAllOK), "card")); !strings.Contains(text(r), "0 of 2 finished") {
		t.Fatalf("second try:\n%s", text(r))
	}
}

// Snoozed, waiting, held, automatic and ignored updates are left alone.
func TestApproveAllLeavesTheRestAlone(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	names := []string{"plain", "snoozed", "waits", "auto", "ignored"}
	e.batchHost(t, names...)
	stacks := map[string]store.Stack{}
	cs, _ := e.db.Containers(ctx, store.ContainerFilter{})
	for _, c := range cs {
		stacks[c.StackName], _ = e.db.Stack(ctx, c.StackID)
	}
	for name, opt := range map[string][2]string{"waits": {optWaitDays, "5"}, "auto": {optMode, "automatic"}, "ignored": {optMode, "ignore"}} {
		e.set(t, map[string]string{optScope: "stack", optTarget: stacks[name].ID, opt[0]: opt[1]})
	}
	ups, _ := e.db.Updates(ctx, store.UpdateFilter{StackID: stacks["snoozed"].ID}, e.now)
	e.db.SnoozeUpdates(ctx, []string{ups[0].ID}, e.now.Add(time.Hour), store.Actor{Kind: "user"}, e.now)

	ask := e.do(click(customID(actApproveAll, e.hostID(t)), "card"))
	if !strings.Contains(text(ask), "Approve 1 update in 1 stack or group?") {
		t.Fatalf("confirmation:\n%s", text(ask))
	}
	e.do(click(e.button(t, ask.Message, actApproveAllOK), "card"))
	ops, _ := e.db.Operations(ctx, store.OperationFilter{})
	if len(ops) != 1 || ops[0].StackName != "plain" {
		t.Fatalf("operations = %+v", ops)
	}
}

// A version rolled back once is not swept back in with the rest.
func TestApproveAllSkipsARolledBackVersion(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.batchHost(t, "bad", "good")
	bad := e.detect(t, "bad", "1.28")
	if err := e.db.WriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE updates SET auto_failed_at = ? WHERE id = ?`, store.FormatTime(e.now), bad.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	ask := e.do(click(customID(actApproveAll, allHosts), "card"))
	if s := text(ask); !strings.Contains(s, "Approve 1 update in 1 stack or group?") || !strings.Contains(s, "failed or was rolled back before") {
		t.Fatalf("confirmation:\n%s", s)
	}
	e.do(click(e.button(t, ask.Message, actApproveAllOK), "card"))
	if ops, _ := e.db.Operations(ctx, store.OperationFilter{}); len(ops) != 1 || ops[0].StackName != "good" {
		t.Fatalf("operations = %+v", ops)
	}
}

func TestApproveAllTakesAGroupWhole(t *testing.T) {
	e := newEnv(t)
	e.groupHost(t)
	ask := e.do(click(customID(actApproveAll, allHosts), "card"))
	if !strings.Contains(text(ask), "Approve 3 updates in 2 stacks and groups?") {
		t.Fatalf("confirmation:\n%s", text(ask))
	}
	e.do(click(e.button(t, ask.Message, actApproveAllOK), "card"))
	if ops, _ := e.db.Operations(context.Background(), store.OperationFilter{}); len(ops) != 2 {
		t.Fatalf("%d operations, want the group's and the lone stack's", len(ops))
	}
}

// Pressed on a card only the user sees, the progress goes to the channel.
func TestApproveAllFromAPrivateCard(t *testing.T) {
	e := newEnv(t)
	e.batchHost(t, "app")
	ask := e.do(click(customID(actApproveAll, allHosts), "eph"))
	it := click(e.button(t, ask.Message, actApproveAllOK), "eph")
	it.Ephemeral = true
	if r := e.do(it); !strings.Contains(text(r), "<#"+channel+">") || len(buttons(r.Message)) != 0 {
		t.Fatalf("private card:\n%s", text(r))
	}
	id := e.gw.Last().MessageID
	e.finishNext(t, completedEvent())
	if s := text(Response{Message: e.current(id).Message}); !strings.Contains(s, "Deployed 1 stack or group") {
		t.Fatalf("channel card:\n%s", s)
	}
}

func TestANewerVersionReplacesTheOldCard(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.notify.GuildID = guild
	e.batchHost(t, "app")
	e.notify.NotifyNewUpdates(ctx)
	old := e.gw.Last().MessageID
	e.detect(t, "app", "1.29")
	e.notify.NotifyNewUpdates(ctx)
	fresh := e.gw.Last().MessageID
	card := e.current(old).Message
	if s := text(Response{Message: card}); fresh == old || len(buttons(card)) != 0 || !strings.Contains(s, "/channels/"+guild+"/"+channel+"/"+fresh) {
		t.Fatalf("old card:\n%s", s)
	}
	e.approveID(t, e.current(fresh).Message)
	// Later news edits the new card only.
	e.gw.Edits = nil
	e.notify.RefreshStacks(ctx, []string{e.containerNamed(t, "web").StackID})
	if len(e.gw.Edits) != 1 || e.gw.Edits[0].MessageID != fresh {
		t.Fatalf("edits = %+v", e.gw.Edits)
	}
}

// A database from before 0.15 has every message ever posted.
func TestOnlyTheNewestOldCardsAreEdited(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.batchHost(t, "app")
	stack := e.containerNamed(t, "web").StackID
	for i := range 30 {
		e.now = e.now.Add(time.Minute)
		if err := e.db.AddDiscordMessage(ctx, entityStackUpdates, stack, channel, fmt.Sprintf("old-%02d", i), e.now); err != nil {
			t.Fatal(err)
		}
	}
	e.notify.NotifyNewUpdates(ctx)
	if len(e.gw.Edits) != maxRetired || e.gw.Edits[0].MessageID != "old-25" {
		t.Fatalf("%d edits, first %+v", len(e.gw.Edits), e.gw.Edits[0].MessageID)
	}
	if msgs, _ := e.db.DiscordMessages(ctx, entityStackUpdates, stack); len(msgs) != 1 || msgs[0].MessageID != e.gw.Last().MessageID {
		t.Fatalf("still tracked: %+v", msgs)
	}
}

func TestProblemsPing(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.notify.Mention, e.notify.GuildID = []string{ownerID}, guild
	e.deployHost(t)
	e.notify.NotifyNewUpdates(ctx)
	if e.gw.Last().Message.Ping != nil {
		t.Fatal("a new update is no problem")
	}
	// The result edits the card it was approved on, which notifies nobody, so
	// a message with a link follows.
	op := e.finishedDeploy(t, failedEvent(""))
	e.gw.Sent = nil
	e.notify.OperationFinished(ctx, op)
	m := e.gw.Last().Message
	if e.gw.SentCount() != 1 || !slices.Equal(m.Ping, []string{ownerID}) || !strings.Contains(m.Content, "<@"+ownerID+">") ||
		!strings.Contains(m.Content, "https://discord.com/channels/"+guild+"/") {
		t.Fatalf("%d messages, last %+v", e.gw.SentCount(), m)
	}
	h, _ := e.db.Host(ctx, e.hostID(t))
	e.notify.HostOffline(ctx, h)
	if e.gw.Last().Message.Ping == nil {
		t.Fatal("offline host")
	}
	e.notify.HostOnline(ctx, h)
	if e.gw.Last().Message.Ping != nil {
		t.Fatal("back online is good news")
	}
	e.do(cmd("maintenance", "on", nil))
	e.notify.HostOffline(ctx, h)
	if e.gw.Last().Message.Ping != nil {
		t.Fatal("offline during maintenance")
	}
}

func TestSuccessDoesNotPing(t *testing.T) {
	e := newEnv(t)
	e.notify.Mention = []string{ownerID}
	e.deployHost(t)
	e.gw.Sent = nil
	e.notify.OperationFinished(context.Background(), e.finishedDeploy(t, completedEvent()))
	for _, m := range e.gw.Sent {
		if m.Message.Ping != nil {
			t.Fatalf("pinged: %s", text(Response{Message: m.Message}))
		}
	}
}

func TestLogsOnTheCards(t *testing.T) {
	e := newEnv(t)
	e.deployHost(t)
	ctx := context.Background()
	op := e.finishedDeploy(t, failedEvent("line one\n```fence\n"+strings.Repeat("z", 3000)+"\nthe end"))
	e.notify.OperationFinished(ctx, op)
	m := e.opCard(t, op.ID).Message
	if s := text(Response{Message: m}); !strings.Contains(s, "Last log lines · web") || !strings.Contains(s, "the end") || strings.Contains(s, "```fence") {
		t.Fatalf("result card:\n%s", s)
	}
	checkLimits(t, fitLimits(m))
	if s := text(e.do(cmd("history", "show", map[string]string{optOperation: op.ID}))); !strings.Contains(s, "the end") {
		t.Fatalf("history:\n%s", s)
	}
}

func TestPolicyList(t *testing.T) {
	e := newEnv(t)
	e.batchHost(t, "app", "db")
	if s := text(e.do(cmd("policy", "list", nil))); !strings.Contains(s, "Global") || !strings.Contains(s, "mode manual") || strings.Contains(s, "Stacks") {
		t.Fatalf("defaults:\n%s", s)
	}
	cs, _ := e.db.Containers(context.Background(), store.ContainerFilter{})
	e.set(t, map[string]string{optScope: "host", optTarget: e.hostID(t), optWaitDays: "3", optWatchHours: "0"})
	e.set(t, map[string]string{optScope: "stack", optTarget: cs[0].StackID, optMode: "automatic", optAutoRollback: "true"})
	e.set(t, map[string]string{optScope: "container", optTarget: cs[1].ID, optTagTrack: "pinned"})
	r := e.do(cmd("policy", "list", nil))
	s := text(r)
	for _, want := range []string{"**host-3** · wait\\_days 3 days, watch\\_hours off", "on host-3 · mode automatic, auto\\_rollback true", "**web** in", "tag\\_track pinned"} {
		if !strings.Contains(strings.ReplaceAll(s, "\\", ""), strings.ReplaceAll(want, "\\", "")) {
			t.Errorf("list lacks %q:\n%s", want, s)
		}
	}
	checkLimits(t, r.Message)
	// A level with everything cleared is not listed.
	e.do(cmd("policy", "clear", map[string]string{optScope: "stack", optTarget: cs[0].StackID}))
	if s := text(e.do(cmd("policy", "list", nil))); strings.Contains(s, "Stacks") {
		t.Errorf("cleared stack still listed:\n%s", s)
	}
}
