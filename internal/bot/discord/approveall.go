package discord

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/bwmarrin/discordgo"

	"github.com/DragonDrew/ddum/internal/bot/domain"
	"github.com/DragonDrew/ddum/internal/bot/store"
	"github.com/DragonDrew/ddum/internal/ids"
	"github.com/DragonDrew/ddum/internal/protocol"
)

// Approve all: everything pending approval, on one host or on all of
// them, after a card that lists it. Each stack and group still gets its own
// deployment, checks and rollback; one card follows them all.

// entityBatch is the discord_messages entity type of an Approve all card. It
// has one row per operation, all naming the same message.
const entityBatch = "batch"

// allHosts stands for every host in a button's ID.
const allHosts = "all"

// batchLines are the updates Approve all would approve in a scope: what its
// own Approve button would, except that nothing snoozed, held or still waiting
// is ever swept along, nor a version that failed or was rolled back before:
// that one needs its own decision.
func batchLines(v scopeView) []updateLine {
	if !v.approvable() || v.skipsWait() {
		return nil
	}
	if v.Kind == "group" {
		if v.Headline == domain.StateSnoozed || v.Headline == domain.StateDeploying {
			return nil
		}
		for _, l := range v.offerLines() {
			if l.U.AutoFailed {
				return nil
			}
		}
		return v.offerLines()
	}
	var out []updateLine
	for _, l := range v.offerLines() {
		if l.State == domain.StatePending && !l.U.AutoFailed {
			out = append(out, l)
		}
	}
	return out
}

func countBatch(views []scopeView) (scopes, updates int) {
	for _, v := range views {
		if n := len(batchLines(v)); n > 0 {
			scopes++
			updates += n
		}
	}
	return scopes, updates
}

// approveAllRow is the Approve all button for these views, or nothing when
// there is nothing to approve. An empty hostID means all hosts.
func approveAllRow(views []scopeView, hostID string) []discordgo.MessageComponent {
	_, n := countBatch(views)
	if n == 0 {
		return nil
	}
	if hostID == "" {
		hostID = allHosts
	}
	return buttonRow(button(fmt.Sprintf("Approve all (%d)", n), "✅", discordgo.SuccessButton, customID(actApproveAll, hostID)))
}

// batchKey identifies exactly what a confirmation showed, so that nothing
// found since is approved unseen.
func batchKey(views []scopeView) string {
	var items []string
	for _, v := range views {
		for _, l := range batchLines(v) {
			items = append(items, l.U.ID+"@"+l.U.TargetDigest)
		}
	}
	sort.Strings(items)
	sum := sha256.Sum256([]byte(strings.Join(items, "\n")))
	return hex.EncodeToString(sum[:8])
}

func (r *Router) batchViews(ctx context.Context, host string) ([]scopeView, *Response) {
	hostID := ""
	if host != allHosts {
		if _, err := ids.Parse(host); err != nil {
			resp := ephemeral("This button is malformed.")
			return nil, &resp
		}
		hostID = host
	}
	views, err := pendingViews(ctx, r.Store, hostID, r.Now())
	if err != nil {
		resp := r.internalError("list updates", err)
		return nil, &resp
	}
	return views, nil
}

// approveAllAsk lists what would be approved, and asks.
func (r *Router) approveAllAsk(ctx context.Context, host, note string) Response {
	views, errResp := r.batchViews(ctx, host)
	if errResp != nil {
		return *errResp
	}
	scopes, n := countBatch(views)
	if n == 0 {
		return updateCard(iconOK, "Nothing to approve", "Nothing is waiting for approval any more.", colorOK)
	}
	var ls, left []string
	hostName := ""
	for _, v := range views {
		batch := batchLines(v)
		if len(batch) > 0 && v.Host.DisplayName != hostName {
			hostName = v.Host.DisplayName
			ls = append(ls, "\n"+iconHost+" **"+escape(hostName)+"**")
		}
		in := map[string]bool{}
		for _, l := range batch {
			in[l.U.ID] = true
			name := escape(l.C.DisplayName)
			if v.Kind == "group" || l.C.DisplayName != v.Stack.DisplayName {
				name += " (" + escape(v.Name()) + ")"
			}
			ls = append(ls, "• "+name+" "+change(l.U.CurrentRef, l.U.CurrentDigest, l.U.TargetRef, l.U.TargetDigest))
		}
		for _, l := range v.Lines {
			if !in[l.U.ID] && l.State != domain.StateDeploying {
				why := strings.ToLower(stateLabel(l.State))
				if l.U.AutoFailed {
					why = "this version failed or was rolled back before"
				}
				left = append(left, stateIcon(l.State)+" "+escape(l.C.DisplayName)+" ("+escape(v.Name())+"): "+why)
			}
		}
	}
	desc := "Each stack is deployed and checked on its own, one at a time per host.\n" + lines(ls, 3000, "/update list")
	if note != "" {
		desc = note + "\n" + desc
	}
	e := &discordgo.MessageEmbed{
		Title:       fmt.Sprintf("%s Approve %s in %s?", iconPending, plural(n, "update"), scopeCount(scopes)),
		Description: desc,
		Color:       colorWarn,
	}
	if len(left) > 0 {
		e.Fields = append(e.Fields, field("Not included", lines(left, maxFieldValue, "/update list"), false))
	}
	back := button("Back", "", discordgo.SecondaryButton, customID(actReview))
	if host != allHosts {
		back = button("Back", "", discordgo.SecondaryButton, customID(actHostView, host))
	}
	return updateTo(Message{Embeds: []*discordgo.MessageEmbed{e}, Components: buttonRow(
		button(fmt.Sprintf("Approve all %d", n), "✅", discordgo.SuccessButton, customID(actApproveAllOK, host, batchKey(views))), back)})
}

func scopeCount(n int) string {
	if n == 1 {
		return "1 stack or group"
	}
	return fmt.Sprintf("%d stacks and groups", n)
}

// approveAllConfirmed approves what the card showed. If anything changed
// since, it approves nothing and shows the new list.
func (r *Router) approveAllConfirmed(ctx context.Context, it Interaction, host, key string) Response {
	views, errResp := r.batchViews(ctx, host)
	if errResp != nil {
		return *errResp
	}
	if _, n := countBatch(views); n > 0 && batchKey(views) != key {
		return r.approveAllAsk(ctx, host, iconWarning+" The list changed since it was shown, so nothing was approved. This is the current one.")
	}
	var opIDs, scopeIDs, refused []string
	for _, v := range views {
		if len(batchLines(v)) == 0 {
			continue
		}
		var res store.ApproveResult
		var items []store.OfferItem
		for _, l := range batchLines(v) {
			items = append(items, store.OfferItem{UpdateID: l.U.ID, TargetDigest: l.U.TargetDigest})
		}
		offer, err := r.Store.CreateOffer(ctx, v.Kind, v.ScopeID(), items, "command", r.Now())
		if err == nil {
			res, err = r.Store.Approve(ctx, store.ApproveRequest{OfferID: offer, By: r.actor(it), At: r.Now(), ExpiryMinutes: r.ExpiryMinutes})
		}
		if err != nil {
			why := "something went wrong; the error has been logged"
			var nothing *store.NothingError
			switch {
			case errors.Is(err, store.ErrStaleOffer):
				why = "it changed just now"
			case errors.As(err, &nothing) && len(nothing.Skipped) > 0:
				why = nothing.Skipped[0].Reason
			default:
				r.Log.Error("approve all", "scope_id", v.ScopeID(), "err", err)
			}
			refused = append(refused, "• "+escape(v.Name())+": "+why)
			continue
		}
		r.Log.Info("operation approved", "operation_id", res.Operation.ID, "by", it.UserID, "updates", len(res.Approved), "approve_all", true)
		opIDs = append(opIDs, res.Operation.ID)
		scopeIDs = append(scopeIDs, v.ScopeID())
	}
	if len(opIDs) == 0 {
		msg := "Nothing is waiting for approval any more."
		if len(refused) > 0 {
			msg = "Nothing could be approved:\n" + lines(refused, 3000, "")
		}
		return updateCard(iconWarning, "Nothing approved", msg, colorWarn)
	}
	// The approvals stand whatever happens to the time left for this reply.
	ctx = context.WithoutCancel(ctx)
	m, err := batchMessage(ctx, r.Store, opIDs)
	if err != nil {
		return r.internalError("load operations", err)
	}
	if len(refused) > 0 {
		m.Embeds[0].Fields = append(m.Embeds[0].Fields, field(iconHeld+" Not approved", lines(refused, maxFieldValue, ""), false))
	}
	if it.Ephemeral {
		// The bot can't edit a private card later, so the channel gets one.
		if r.Notify != nil {
			r.Notify.postBatch(ctx, opIDs)
		}
		m.Components = []discordgo.MessageComponent{}
		m.Embeds[0].Footer = nil
		m.Embeds[0].Description += "\n\nFollow it in <#" + r.ChannelID + ">."
	} else if err := r.Store.BindBatch(ctx, entityBatch, opIDs, it.ChannelID, it.MessageID, r.Now()); err != nil {
		r.Log.Warn("bind card", "entity", entityBatch, "err", err)
	}
	if r.Notify != nil {
		for _, id := range scopeIDs {
			r.Notify.RefreshStacks(ctx, []string{id}) // each on its own: Discord limits edits
		}
	}
	return updateTo(m)
}

// batchMessage is the card that follows the operations of one Approve all.
func batchMessage(ctx context.Context, db *store.Store, opIDs []string) (Message, error) {
	var ls []string
	var by string
	total, ended, done, failed, waiting := 0, 0, 0, 0, 0
	hostName := ""
	for _, id := range opIDs {
		op, err := db.GetOperation(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			continue // past its retention
		}
		if err != nil {
			return Message{}, err
		}
		by = op.InitiatorDiscordID
		total++
		if op.Terminal() {
			ended++
		}
		if op.HostName != hostName {
			hostName = op.HostName
			ls = append(ls, "\n"+iconHost+" **"+escape(hostName)+"**")
		}
		services := 0
		for _, t := range op.Payload.Targets {
			services += len(t.Services)
		}
		icon, word := opIcon(op), strings.ReplaceAll(op.State, "_", " ")
		switch op.State {
		case protocol.OpSucceeded:
			done++
			word = "deployed"
		case protocol.OpQueued, protocol.OpDispatched:
			waiting++
			icon, word = iconWaiting, "waiting its turn"
		case protocol.OpFailed, protocol.OpPartiallyFailed, protocol.OpInterrupted:
			failed++
		}
		ls = append(ls, fmt.Sprintf("%s %s · %s · %s", icon, escape(op.StackName), plural(services, "update"), word))
	}
	e := &discordgo.MessageEmbed{
		Title:       fmt.Sprintf("%s Deploying %s · %d of %d finished", iconDeploying, scopeCount(total), ended, total),
		Description: "Approved by <@" + by + ">.\n" + lines(ls, 3500, "/history list"),
		Color:       colorInfo,
		Footer:      footer("This card follows them", "a failure gets its own card"),
	}
	switch {
	case ended == total && failed > 0:
		e.Title, e.Color = fmt.Sprintf("%s %d of %d deployed, %d failed", iconWarning, done, total, failed), colorProblem
	case ended == total && done == total:
		e.Title, e.Color = iconOK+" Deployed "+scopeCount(total), colorOK
	case ended == total:
		e.Title, e.Color = fmt.Sprintf("%s %d of %d deployed", iconOK, done, total), colorMuted
	}
	if ended == total {
		e.Footer = footer("Undo one with /rollback run")
	}
	m := Message{Embeds: []*discordgo.MessageEmbed{e}, Components: []discordgo.MessageComponent{}}
	if waiting > 0 {
		m.Components = buttonRow(button(fmt.Sprintf("Cancel the %d not started", waiting), "", discordgo.SecondaryButton, customID(actBatchCancel)))
	}
	return m, nil
}

// batchCancel cancels the operations of a card that have not started.
func (r *Router) batchCancel(ctx context.Context, it Interaction) Response {
	opIDs, err := r.Store.EntitiesAt(ctx, entityBatch, it.ChannelID, it.MessageID)
	if err != nil {
		return r.internalError("load operations", err)
	}
	if len(opIDs) == 0 {
		return ephemeral("This card no longer follows anything. Use /history list.")
	}
	var scopeIDs []string
	for _, id := range opIDs {
		op, err := r.Store.CancelOperation(ctx, id, r.actor(it), r.Now())
		switch {
		case err == nil:
			scopeIDs = append(scopeIDs, op.ScopeID)
		case !errors.Is(err, store.ErrNotCancellable) && !errors.Is(err, store.ErrNotFound):
			return r.internalError("cancel", err)
		}
	}
	if r.Notify != nil {
		for _, id := range scopeIDs {
			r.Notify.RefreshStacks(ctx, []string{id}) // each on its own: Discord limits edits
		}
	}
	m, err := batchMessage(ctx, r.Store, opIDs)
	if err != nil {
		return r.internalError("load operations", err)
	}
	return updateTo(m)
}

// postBatch posts a card that follows opIDs in the notification channel.
func (n *Notifier) postBatch(ctx context.Context, opIDs []string) {
	n.enqueue(ctx, func(ctx context.Context) {
		m, err := batchMessage(ctx, n.Store, opIDs)
		if err != nil {
			n.Log.Error("load approved operations", "err", err)
			return
		}
		id, ok := n.post(ctx, "approve all", m)
		if !ok {
			return
		}
		if err := n.Store.BindBatch(ctx, entityBatch, opIDs, n.ChannelID, id, n.Now()); err != nil {
			n.Log.Error("record approve all message", "err", err)
		}
	})
}

// batched reports whether an Approve all card follows an operation.
func (n *Notifier) batched(ctx context.Context, opID string) bool {
	msgs, err := n.Store.DiscordMessages(ctx, entityBatch, opID)
	return err == nil && len(msgs) > 0
}

// RefreshBatch edits the Approve all card that follows an operation, if any.
func (n *Notifier) RefreshBatch(ctx context.Context, opID string) {
	n.enqueue(ctx, func(ctx context.Context) { n.refreshBatch(ctx, opID) })
}

func (n *Notifier) refreshBatch(ctx context.Context, opID string) {
	msgs, err := n.Store.DiscordMessages(ctx, entityBatch, opID)
	if err != nil {
		n.Log.Error("load approve all message", "operation_id", opID, "err", err)
		return
	}
	for _, card := range msgs {
		opIDs, err := n.Store.EntitiesAt(ctx, entityBatch, card.ChannelID, card.MessageID)
		if err != nil {
			n.Log.Error("load approve all message", "operation_id", opID, "err", err)
			continue
		}
		m, err := batchMessage(ctx, n.Store, opIDs)
		if err != nil {
			n.Log.Error("load approved operations", "err", err)
			continue
		}
		if err := n.Gateway.Edit(ctx, card.ChannelID, card.MessageID, m); err != nil {
			n.Log.Warn("edit approve all message", "message_id", card.MessageID, "err", err)
		}
	}
}
