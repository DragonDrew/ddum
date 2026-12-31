package discord

import (
	"context"
	"slices"
	"sort"

	"github.com/bwmarrin/discordgo"

	"github.com/DragonDrew/ddum/internal/bot/domain"
	"github.com/DragonDrew/ddum/internal/bot/store"
)

// NotifyNewUpdates posts notifications for detected updates that no
// notification has covered yet. Up to Limit stacks get one
// message each; more get one summary with a Review button. While maintenance
// mode is on, the updates are marked notified without posting.
func (n *Notifier) NotifyNewUpdates(ctx context.Context) {
	n.enqueue(ctx, n.notifyNewUpdates)
}

func (n *Notifier) notifyNewUpdates(ctx context.Context) {
	now := n.Now()
	fresh, err := n.Store.Updates(ctx, store.UpdateFilter{Statuses: []string{store.StatusDetected}, Visible: true, Unnotified: true}, now)
	if err != nil {
		n.Log.Error("load new updates", "err", err)
		return
	}
	if len(fresh) == 0 {
		return
	}
	if fresh, err = n.dropWaiting(ctx, fresh); err != nil {
		n.Log.Error("apply wait_days", "err", err)
		return
	}
	if len(fresh) == 0 {
		return
	}
	ids := make([]string, 0, len(fresh))
	scopes := map[string]bool{} // stack or group IDs with new, unsnoozed updates
	for _, u := range fresh {
		ids = append(ids, u.ID)
		if u.Snoozed() {
			continue
		}
		if c, err := n.Store.Container(ctx, u.ContainerID); err == nil && c.GroupID != "" {
			scopes[c.GroupID] = true // group members are notified with their group
		} else {
			scopes[u.StackID] = true
		}
	}
	maintenance, err := n.Store.Maintenance(ctx)
	if err != nil {
		n.Log.Error("read maintenance mode", "err", err)
		return
	}
	if maintenance {
		n.Log.Info("maintenance mode: update notifications suppressed", "updates", len(ids))
		n.markNotified(ctx, ids)
		return
	}

	// Bot updates get their own message with a restart confirmation.
	if err := n.notifyBotUpdates(ctx, fresh); err != nil {
		n.Log.Error("notify bot update", "err", err)
	}

	var views []scopeView
	for scopeID := range scopes {
		v, err := loadAnyScope(ctx, n.Store, scopeID, now)
		if err != nil {
			n.Log.Error("load updates", "scope_id", scopeID, "err", err)
			continue
		}
		if len(v.Lines) > 0 {
			views = append(views, v)
		}
	}
	sort.Slice(views, func(i, j int) bool { return views[i].Name() < views[j].Name() })

	limit := n.Limit
	if limit < 1 {
		limit = 5
	}
	if len(views) > limit {
		id, ok := n.post(ctx, "update summary", summaryMessage("Updates available", views))
		if !ok {
			return // retried after the next check
		}
		for _, v := range views {
			n.retire(ctx, scopeEntity(v.Kind), v.ScopeID(), v.Name(), id)
		}
	} else {
		for _, v := range views {
			if !n.postScope(ctx, v) {
				return
			}
		}
	}
	n.markNotified(ctx, ids)
}

// dropWaiting leaves out updates still waiting out their wait_days, and every
// member of a group with one, since a group is announced and deployed as one.
// They stay unnotified, and the checker asks again when a wait ends.
func (n *Notifier) dropWaiting(ctx context.Context, fresh []store.Update) ([]store.Update, error) {
	policies, err := n.Store.Policies(ctx)
	if err != nil {
		return nil, err
	}
	groupOf := map[string]string{} // update ID → group ID
	waiting := map[string]bool{}   // update and group IDs
	for _, u := range fresh {
		c, err := n.Store.Container(ctx, u.ContainerID)
		if err != nil {
			return nil, err
		}
		groupOf[u.ID] = c.GroupID
		eff := domain.ResolvePolicy(store.Chain(policies, c.HostID, c.StackID, c.GroupID, c.ID), domain.LabelIgnore(c.DdumLabels))
		if eff.Mode != domain.ModeIgnore && store.WaitOf(u, c, eff).Waiting {
			waiting[u.ID] = true
			if c.GroupID != "" {
				waiting[c.GroupID] = true
			}
		}
	}
	var out []store.Update
	for _, u := range fresh {
		if g := groupOf[u.ID]; !waiting[u.ID] && (g == "" || !waiting[g]) {
			out = append(out, u)
		}
	}
	return out, nil
}

// postScope posts one scope's update message and records it for editing.
func (n *Notifier) postScope(ctx context.Context, v scopeView) bool {
	offer, err := offerFor(ctx, n.Store, v, "notification", n.Now())
	if err != nil {
		n.Log.Error("create offer", "scope_id", v.ScopeID(), "err", err)
		return false
	}
	id, ok := n.post(ctx, v.Kind+" updates", scopeMessage(v, offer))
	if !ok {
		return false
	}
	n.retire(ctx, scopeEntity(v.Kind), v.ScopeID(), v.Name(), id)
	if err := n.Store.AddDiscordMessage(ctx, scopeEntity(v.Kind), v.ScopeID(), n.ChannelID, id, n.Now()); err != nil {
		n.Log.Error("record update message", "scope_id", v.ScopeID(), "err", err)
	}
	return true
}

// retire marks the earlier update messages of a scope as replaced by a newer
// one, and takes their buttons away. It is a job of its own: Discord
// limits how fast messages are edited, and that must not hold up the caller.
func (n *Notifier) retire(ctx context.Context, entity, id, name, newMessageID string) {
	n.enqueue(ctx, func(ctx context.Context) { n.retireNow(ctx, entity, id, name, newMessageID) })
}

// maxRetired is how many earlier messages are edited. Before 0.15 none were
// ever forgotten, so a stack can have dozens; only the newest are worth it.
const maxRetired = 5

func (n *Notifier) retireNow(ctx context.Context, entity, id, name, newMessageID string) {
	msgs, err := n.Store.DiscordMessages(ctx, entity, id)
	if err != nil {
		n.Log.Error("load earlier update messages", "id", id, "err", err)
		return
	}
	msgs = slices.DeleteFunc(msgs, func(m store.DiscordMessage) bool { return m.MessageID == newMessageID })
	for i, old := range msgs {
		if err := n.Store.ForgetDiscordMessage(ctx, old.ID); err != nil {
			n.Log.Error("forget an update message", "message_id", old.MessageID, "err", err)
			return
		}
		if i < len(msgs)-maxRetired {
			continue
		}
		m := notice(iconReplaced, "Updates for "+escape(name), "Replaced by [a newer message]("+n.link(n.ChannelID, newMessageID)+").", colorMuted)
		m.Components = []discordgo.MessageComponent{}
		if err := n.Gateway.Edit(ctx, old.ChannelID, old.MessageID, m); err != nil {
			n.Log.Warn("mark an update message as replaced", "message_id", old.MessageID, "err", err) // deleted, say
		}
	}
}

func (n *Notifier) markNotified(ctx context.Context, ids []string) {
	if err := n.Store.MarkNotified(ctx, ids, n.Now()); err != nil {
		n.Log.Error("mark updates notified", "err", err)
	}
}

// RefreshStacks edits the latest update message of each stack to show its
// current updates.
func (n *Notifier) RefreshStacks(ctx context.Context, stackIDs []string) {
	if len(stackIDs) == 0 {
		return
	}
	ids := append([]string(nil), stackIDs...)
	n.enqueue(ctx, func(ctx context.Context) {
		groups := map[string]bool{}
		for _, id := range ids {
			n.refreshStack(ctx, id)
			// Groups with members in this stack show its updates too.
			if cs, err := n.Store.Containers(ctx, store.ContainerFilter{StackID: id}); err == nil {
				for _, c := range cs {
					if c.GroupID != "" && !groups[c.GroupID] {
						groups[c.GroupID] = true
						n.refreshStack(ctx, c.GroupID)
					}
				}
			}
		}
	})
}

// refreshStack edits the latest update message of a stack or group.
func (n *Notifier) refreshStack(ctx context.Context, stackID string) {
	kind := "stack"
	if _, err := n.Store.GetGroup(ctx, stackID); err == nil {
		kind = "group"
	}
	msgs, err := n.Store.DiscordMessages(ctx, scopeEntity(kind), stackID)
	if err != nil || len(msgs) == 0 {
		return
	}
	v, err := loadAnyScope(ctx, n.Store, stackID, n.Now())
	if err != nil {
		n.Log.Error("load stack updates", "stack_id", stackID, "err", err)
		return
	}
	offer, err := offerFor(ctx, n.Store, v, "notification", n.Now())
	if err != nil {
		n.Log.Error("create offer", "stack_id", stackID, "err", err)
		return
	}
	last := msgs[len(msgs)-1]
	if err := n.Gateway.Edit(ctx, last.ChannelID, last.MessageID, scopeMessage(v, offer)); err != nil {
		n.Log.Warn("edit update message", "stack_id", stackID, "message_id", last.MessageID, "err", err)
	}
}

// MaintenanceSummary posts one concise summary of the currently actionable
// updates when maintenance mode ends.
func (n *Notifier) MaintenanceSummary(ctx context.Context) {
	n.enqueue(ctx, func(ctx context.Context) {
		lines, err := loadLines(ctx, n.Store, store.UpdateFilter{}, n.Now())
		if err != nil {
			n.Log.Error("load updates", "err", err)
			return
		}
		scopes := map[string]bool{}
		for _, l := range lines {
			if !l.U.Snoozed() && l.State != domain.StateWaiting {
				scopes[scopeOf(l)] = true
			}
		}
		var views []scopeView
		for id := range scopes {
			if v, err := loadAnyScope(ctx, n.Store, id, n.Now()); err == nil && len(v.Lines) > 0 {
				views = append(views, v)
			}
		}
		if len(views) == 0 {
			n.post(ctx, "maintenance summary", notice(iconOK, "Maintenance mode is off", "No updates are pending.", colorOK))
			return
		}
		n.post(ctx, "maintenance summary", summaryMessage("Maintenance is over · pending updates", views))
	})
}

// notifyBotUpdates posts one message per new, unsnoozed bot or agent update.
func (n *Notifier) notifyBotUpdates(ctx context.Context, fresh []store.Update) error {
	policies, err := n.Store.Policies(ctx)
	if err != nil {
		return err
	}
	for _, u := range fresh {
		if u.Snoozed() {
			continue
		}
		c, err := n.Store.Container(ctx, u.ContainerID)
		if err != nil || !isSelf(c) {
			continue
		}
		h, err := n.Store.Host(ctx, c.HostID)
		if err != nil {
			return err
		}
		l := lineFor(u, c, policies)
		if l.State == domain.StateIgnored {
			continue
		}
		offer, err := n.Store.CreateSelfUpdateOffer(ctx, u, n.Now())
		if err != nil {
			return err
		}
		id, ok := n.post(ctx, "self update", selfUpdateMessage(l, h, offer))
		if !ok {
			continue
		}
		n.retire(ctx, entitySelfUpdate, c.ID, c.DisplayName, id)
		if err := n.Store.AddDiscordMessage(ctx, entitySelfUpdate, c.ID, n.ChannelID, id, n.Now()); err != nil {
			n.Log.Error("record self update message", "container_id", c.ID, "err", err)
		}
	}
	return nil
}

// entityGroupUpdates is the discord_messages entity type of a group's
// update message.
const entityGroupUpdates = "group_updates"

// entitySelfUpdate is the entity type of a message offering an update of the
// bot or an agent; its ID is the container's.
const entitySelfUpdate = "self_update"

func scopeEntity(kind string) string {
	if kind == "group" {
		return entityGroupUpdates
	}
	return entityStackUpdates
}
