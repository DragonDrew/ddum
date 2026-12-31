package discord

import (
	"strings"

	"github.com/bwmarrin/discordgo"

	"github.com/DragonDrew/ddum/internal/bot/store"
	"github.com/DragonDrew/ddum/internal/protocol"
)

// containerLog is the end of one container's log, as its agent sent it.
type containerLog struct{ name, text string }

const (
	maxLogEmbeds = 3
	logBudget    = 2400 // bytes of log on one card, which Discord limits to 6000 in all
)

// outcomeLogs shows the logs of the containers an operation failed on.
func outcomeLogs(op store.Operation) []*discordgo.MessageEmbed {
	if op.Outcome.Result == nil {
		return nil
	}
	var logs []containerLog
	for _, c := range op.Outcome.Result.Containers {
		if c.Outcome == protocol.OutcomeFailed {
			logs = append(logs, containerLog{c.IdentityKey, c.Logs})
		}
	}
	return logEmbeds(logs)
}

// logEmbeds shows the end of each log that has any text.
func logEmbeds(logs []containerLog) []*discordgo.MessageEmbed {
	var with []containerLog
	for _, l := range logs {
		if strings.TrimSpace(l.text) != "" && len(with) < maxLogEmbeds {
			with = append(with, l)
		}
	}
	var out []*discordgo.MessageEmbed
	for _, l := range with {
		out = append(out, &discordgo.MessageEmbed{
			Title:       iconLog + " Last log lines · " + escape(l.name),
			Description: "```\n" + lastLines(strings.ReplaceAll(l.text, "```", "'''"), logBudget/len(with)) + "\n```",
			Color:       colorProblem,
		})
	}
	return out
}

// lastLines is the end of s in whole lines, within n bytes. A single line
// longer than that keeps its start, where the message is.
func lastLines(s string, n int) string {
	for len(s) > n {
		_, rest, more := strings.Cut(s, "\n")
		if !more {
			return truncate(s, n)
		}
		s = rest
	}
	return s
}
