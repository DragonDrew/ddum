package discord

import (
	"context"

	"github.com/bwmarrin/discordgo"

	"github.com/DragonDrew/ddum/internal/bot/store"
)

// entityWatch is the discord_messages entity type of a message about trouble
// after a deployment; its ID is the operation's.
const entityWatch = "watch"

// TroubleAfterUpdate posts that a deployment's containers became unhealthy or
// keep restarting within their watch_hours.
func (n *Notifier) TroubleAfterUpdate(ctx context.Context, op store.Operation) {
	n.enqueue(ctx, func(ctx context.Context) {
		m, err := n.troubleMessage(ctx, op)
		if err != nil {
			n.Log.Error("load trouble after an update", "operation_id", op.ID, "err", err)
			return
		}
		id, ok := n.post(ctx, "trouble after an update", n.problem(m))
		if !ok {
			return
		}
		if err := n.Store.BindDiscordMessage(ctx, entityWatch, op.ID, n.ChannelID, id, n.Now()); err != nil {
			n.Log.Error("record trouble message", "operation_id", op.ID, "err", err)
		}
	})
}

// LogsArrived adds the log lines an agent sent to the message about its
// containers, unless that has become something else (a rollback, say).
func (n *Notifier) LogsArrived(ctx context.Context, op store.Operation) {
	n.enqueue(ctx, func(ctx context.Context) {
		msgs, err := n.Store.DiscordMessages(ctx, entityWatch, op.ID)
		if err != nil || len(msgs) == 0 {
			return
		}
		m, err := n.troubleMessage(ctx, op)
		if err != nil {
			n.Log.Error("load trouble after an update", "operation_id", op.ID, "err", err)
			return
		}
		last := msgs[len(msgs)-1]
		if err := n.Gateway.Edit(ctx, last.ChannelID, last.MessageID, n.problem(m)); err != nil {
			n.Log.Warn("add logs to a message", "operation_id", op.ID, "err", err)
		}
	})
}

// troubleMessage lists what was reported after a deployment, and offers Roll
// back while that is possible.
func (n *Notifier) troubleMessage(ctx context.Context, op store.Operation) (Message, error) {
	bad, err := n.Store.TroubledBy(ctx, op.ID)
	if err != nil {
		return Message{}, err
	}
	var ls []string
	var logs []containerLog
	for _, t := range bad {
		ls = append(ls, iconFailed+" **"+escape(t.Name)+"** "+t.Problem+" (seen "+relTime(t.Since)+")")
		logs = append(logs, containerLog{t.Name, t.Logs})
	}
	e := &discordgo.MessageEmbed{
		Title:       iconWarning + " Trouble after an update · " + escape(op.StackName),
		Author:      author(op.HostName, ""),
		Description: lines(ls, 1500, "/container list") + "\n\nUpdated " + relTime(op.FinishedAt) + ":\n" + operationTable(op, 1500),
		Color:       colorProblem,
		Timestamp:   stamp(n.Now()),
		Footer:      footer("ddum doesn't roll this back by itself", "reported once per container"),
	}
	m := Message{Embeds: []*discordgo.MessageEmbed{e}, Components: []discordgo.MessageComponent{}}
	m.Embeds = append(m.Embeds, logEmbeds(logs)...)
	if err := n.Store.CanRollBack(ctx, op.ID); err != nil {
		e.Fields = append(e.Fields, field("Roll back", "Not possible: "+rollbackReason(err), false))
		return m, nil
	}
	e.Fields = append(e.Fields, field("Before you roll back", "Check the container's log first. The new version may have changed the app's data "+
		"in a way the old one can't read, and rolling back restores the image, not the data.", false))
	m.Components = buttonRow(button("Roll back", iconRollback, discordgo.DangerButton, customID(actRollback, op.ID)))
	return m, nil
}
