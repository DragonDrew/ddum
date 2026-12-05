package discord

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/DragonDrew/ddum/internal/bot/domain"
	"github.com/DragonDrew/ddum/internal/bot/scheduler"
	"github.com/DragonDrew/ddum/internal/bot/store"
	"github.com/DragonDrew/ddum/internal/protocol"
)

// Purge: /purge run previews what would go and asks first; /purge
// schedule shows a panel of menus that sets when purges run on their own.
// Each run posts one report once every host has finished.

const iconPurge = "🧹"

const (
	actPurge      = "purge"       // confirmed: start a purge now
	actPurgeDraft = "purge_draft" // a schedule menu changed: v1:purge_draft:<freq>:<day>:<hour>:<which>
	actPurgeSave  = "purge_save"  // v1:purge_save:<freq>:<day>:<hour>
)

// purgeRun previews a purge and asks for confirmation.
func (r *Router) purgeRun(ctx context.Context) Response {
	plan, err := r.Store.PurgePlan(ctx)
	if err != nil {
		return r.internalError("plan a purge", err)
	}
	active, err := r.Store.PurgeActive(ctx)
	if err != nil {
		return r.internalError("read purges", err)
	}
	if active {
		return ephemeral("A purge is already running. Its report follows when every host has finished.")
	}
	var rows []string
	total := 0
	for _, ph := range plan {
		switch {
		case len(ph.SnapshotIDs) == 0:
			rows = append(rows, iconHost+" **"+escape(ph.HostName)+"** · nothing to remove")
		case ph.Skipped != "":
			rows = append(rows, iconHeld+" **"+escape(ph.HostName)+"** · "+plural(len(ph.SnapshotIDs), "snapshot")+", skipped: "+ph.Skipped)
		default:
			total += len(ph.SnapshotIDs)
			rows = append(rows, iconHost+" **"+escape(ph.HostName)+"** · "+plural(len(ph.SnapshotIDs), "snapshot")+" ("+
				escape(strings.Join(ph.Stacks, ", "))+")")
		}
	}
	if total == 0 {
		m := notice(iconPurge, "Nothing to purge", "Every rollback image kept can still be used.", colorOK)
		if len(rows) > 0 {
			m.Embeds[0].Description += "\n\n" + lines(rows, 3000, "")
		}
		return reply(m)
	}
	m := notice(iconPurge, "Purge "+plural(total, "rollback snapshot")+"?",
		"These deployments can no longer be rolled back: a later deployment or rollback has started on their stacks. "+
			"Purging removes their rollback images, and the old image itself when no container uses it.\n\n"+
			lines(rows, 3000, ""), colorWarn)
	m.Components = buttonRow(
		button("Purge now", iconPurge, discordgo.DangerButton, customID(actPurge)),
		button("Cancel", "", discordgo.SecondaryButton, customID(actCancel)))
	return reply(m)
}

// purgeConfirmed starts a purge on every host that has something to remove.
func (r *Router) purgeConfirmed(ctx context.Context, it Interaction) Response {
	run, err := r.Store.StartPurge(ctx, r.actor(it), r.Now(), scheduler.PurgeExpiry)
	if errors.Is(err, store.ErrNothingToPurge) {
		return updateCard(iconPurge, "Nothing to purge", "Every rollback image kept can still be used.", colorOK)
	}
	if err != nil {
		return r.internalError("start a purge", err)
	}
	var hosts []string
	for _, op := range run.Operations {
		hosts = append(hosts, escape(op.HostName))
	}
	return updateCard(iconPurge, "Purge started", "On "+strings.Join(hosts, ", ")+
		". The report follows when every host has finished; an offline host is waited for up to "+
		fmt.Sprint(int(scheduler.PurgeExpiry.Hours()))+" hours.", colorInfo)
}

// purgeDraft is the schedule the panel's menus describe, before Set.
type purgeDraft struct {
	freq      string
	day, hour int
}

func (d purgeDraft) args() []string {
	return []string{d.freq, strconv.Itoa(d.day), strconv.Itoa(d.hour)}
}

func (d purgeDraft) cron() (string, error) {
	if d.freq == domain.PurgeOff {
		return domain.PurgeOff, nil
	}
	return domain.PresetCron(d.freq, d.day, d.hour)
}

// draftOf turns a stored schedule into the menus' starting point. A custom
// cron expression starts from the default.
func draftOf(expr string) (purgeDraft, bool) {
	d := purgeDraft{freq: domain.PurgeWeekly, day: 0, hour: 3}
	if expr == domain.PurgeOff {
		return purgeDraft{freq: domain.PurgeOff, hour: 3}, true
	}
	f := strings.Fields(expr)
	if len(f) != 5 || f[0] != "0" || f[3] != "*" {
		return d, false
	}
	hour, err := strconv.Atoi(f[1])
	if err != nil || hour < 0 || hour > 23 {
		return d, false
	}
	switch {
	case f[2] == "*" && f[4] == "*":
		return purgeDraft{freq: domain.PurgeDaily, hour: hour}, true
	case f[2] == "*":
		if day, err := strconv.Atoi(f[4]); err == nil && day >= 0 && day <= 7 {
			return purgeDraft{freq: domain.PurgeWeekly, day: day % 7, hour: hour}, true
		}
	case f[4] == "*":
		if day, err := strconv.Atoi(f[2]); err == nil && day >= 1 && day <= 28 {
			return purgeDraft{freq: domain.PurgeMonthly, day: day, hour: hour}, true
		}
	}
	return d, false
}

// purgeSchedule shows the schedule panel, or sets a cron expression given as
// the command's option.
func (r *Router) purgeSchedule(ctx context.Context, it Interaction) Response {
	if expr := strings.TrimSpace(it.Options[optCron]); expr != "" {
		if strings.EqualFold(expr, domain.PurgeOff) {
			expr = domain.PurgeOff
		}
		ps, err := scheduler.SetPurgeSchedule(ctx, r.Store, expr, r.Now())
		if err != nil {
			return ephemeral("That schedule doesn't work: " + err.Error())
		}
		r.auditSchedule(ctx, it, ps.Cron)
		return reply(r.purgePanel(ctx, ps.Cron, purgeDraft{}, true))
	}
	ps, err := scheduler.LoadPurgeSchedule(ctx, r.Store, r.Now())
	if err != nil {
		return r.internalError("read the purge schedule", err)
	}
	d, _ := draftOf(ps.Cron)
	return reply(r.purgePanel(ctx, ps.Cron, d, false))
}

// purgePanel is the schedule card: the schedule in force, its next runs, and
// menus for frequency, day and hour with a Set button. saved: it was just set.
func (r *Router) purgePanel(ctx context.Context, current string, d purgeDraft, saved bool) Message {
	loc := r.Location
	if loc == nil {
		loc = time.UTC
	}
	desc := "**Now:** " + domain.DescribeCron(current) + nextRuns(current, r.Now(), loc)
	var last time.Time
	if found, err := r.Store.Setting(ctx, scheduler.PurgeLastRunKey, &last); err == nil && found {
		desc += "\nLast purge started " + discordTime(last) + "."
	}
	if d.freq == "" {
		d, _ = draftOf(current)
	}
	draft, err := d.cron()
	switch {
	case saved:
	case err != nil:
		desc += "\n\n" + iconWarning + " " + err.Error()
	case draft != current:
		desc += "\n\n**With Set:** " + domain.DescribeCron(draft) + nextRuns(draft, r.Now(), loc)
	}
	desc += "\n\nTimes are in " + loc.String() + ". For anything else, `/purge schedule cron:` takes a five-field cron expression."
	title := "Purge schedule"
	color := colorInfo
	if saved {
		title, color = "Purge schedule set", colorOK
	}
	m := notice(iconPurge, title, desc, color)
	if saved {
		return m
	}
	m.Components = purgeMenus(d)
	return m
}

func nextRuns(expr string, now time.Time, loc *time.Location) string {
	runs := scheduler.NextPurges(expr, now, loc, 3)
	if len(runs) == 0 {
		return ""
	}
	var s []string
	for _, t := range runs {
		s = append(s, fmt.Sprintf("<t:%d:f>", t.Unix()))
	}
	return "\nNext: " + strings.Join(s, " · ")
}

// purgeMenus are the frequency, day and hour menus and the Set button. Each
// carries the whole draft in its custom ID, so the panel needs no state.
func purgeMenus(d purgeDraft) []discordgo.MessageComponent {
	menu := func(which, placeholder string, opts []discordgo.SelectMenuOption) discordgo.ActionsRow {
		return discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{
			CustomID: customID(actPurgeDraft, append(d.args(), which)...), Placeholder: placeholder, Options: opts}}}
	}
	opt := func(label, value string, selected bool) discordgo.SelectMenuOption {
		return discordgo.SelectMenuOption{Label: label, Value: value, Default: selected}
	}
	var freqs []discordgo.SelectMenuOption
	for _, f := range []struct{ value, label string }{{domain.PurgeDaily, "Daily"}, {domain.PurgeWeekly, "Weekly"},
		{domain.PurgeMonthly, "Monthly"}, {domain.PurgeOff, "Off: purge only with /purge run"}} {
		freqs = append(freqs, opt(f.label, f.value, d.freq == f.value))
	}
	rows := []discordgo.MessageComponent{menu("freq", "How often", freqs)}
	switch d.freq {
	case domain.PurgeWeekly:
		var days []discordgo.SelectMenuOption
		for i := range 7 {
			days = append(days, opt(time.Weekday(i).String(), strconv.Itoa(i), d.day == i))
		}
		rows = append(rows, menu("day", "Day", days))
	case domain.PurgeMonthly:
		var days []discordgo.SelectMenuOption
		for i := 1; i <= 25; i++ { // a menu holds 25; later days through cron:
			days = append(days, opt("Day "+strconv.Itoa(i), strconv.Itoa(i), d.day == i))
		}
		rows = append(rows, menu("day", "Day of the month", days))
	}
	if d.freq != domain.PurgeOff {
		var hours []discordgo.SelectMenuOption
		for i := range 24 {
			hours = append(hours, opt(fmt.Sprintf("%02d:00", i), strconv.Itoa(i), d.hour == i))
		}
		rows = append(rows, menu("hour", "Time", hours))
	}
	rows = append(rows, buttonRow(button("Set", "", discordgo.SuccessButton, customID(actPurgeSave, d.args()...)),
		button("Cancel", "", discordgo.SecondaryButton, customID(actCancel)))...)
	return rows
}

// parseDraft reads a draft from custom ID parts.
func parseDraft(freq, day, hour string) (purgeDraft, bool) {
	d := purgeDraft{freq: freq}
	var err1, err2 error
	d.day, err1 = strconv.Atoi(day)
	d.hour, err2 = strconv.Atoi(hour)
	switch freq {
	case domain.PurgeDaily, domain.PurgeWeekly, domain.PurgeMonthly, domain.PurgeOff:
	default:
		return d, false
	}
	return d, err1 == nil && err2 == nil && d.hour >= 0 && d.hour <= 23
}

// purgeDraftChanged re-renders the panel with one menu's new value.
func (r *Router) purgeDraftChanged(ctx context.Context, it Interaction, freq, day, hour, which string) Response {
	d, ok := parseDraft(freq, day, hour)
	if !ok || len(it.Values) != 1 {
		return ephemeral("This panel is out of date. Run /purge schedule again.")
	}
	v := it.Values[0]
	switch which {
	case "freq":
		d.freq = v
		switch v {
		case domain.PurgeWeekly:
			d.day = 0
		case domain.PurgeMonthly:
			d.day = 1
		}
	case "day":
		d.day, _ = strconv.Atoi(v)
	case "hour":
		d.hour, _ = strconv.Atoi(v)
	}
	if _, ok := parseDraft(d.freq, strconv.Itoa(d.day), strconv.Itoa(d.hour)); !ok {
		return ephemeral("This panel is out of date. Run /purge schedule again.")
	}
	ps, err := scheduler.LoadPurgeSchedule(ctx, r.Store, r.Now())
	if err != nil {
		return r.internalError("read the purge schedule", err)
	}
	return updateTo(r.purgePanel(ctx, ps.Cron, d, false))
}

// purgeSave stores the panel's schedule.
func (r *Router) purgeSave(ctx context.Context, it Interaction, freq, day, hour string) Response {
	d, ok := parseDraft(freq, day, hour)
	if !ok {
		return ephemeral("This panel is out of date. Run /purge schedule again.")
	}
	expr, err := d.cron()
	if err != nil {
		return ephemeral(err.Error())
	}
	ps, err := scheduler.SetPurgeSchedule(ctx, r.Store, expr, r.Now())
	if err != nil {
		return r.internalError("set the purge schedule", err)
	}
	r.auditSchedule(ctx, it, ps.Cron)
	return updateTo(r.purgePanel(ctx, ps.Cron, d, true))
}

func (r *Router) auditSchedule(ctx context.Context, it Interaction, expr string) {
	if err := r.Store.Audit(ctx, r.actor(it), r.Now(), "purge.schedule_set", "setting", scheduler.PurgeScheduleKey, map[string]any{"cron": expr}); err != nil {
		r.Log.Warn("audit purge schedule", "err", err)
	}
}

// PurgeReport posts a finished run's report: per host what went and the space
// freed, then the total. Hosts skipped or with nothing to remove are listed
// too, so a host that never purges is noticed.
func (n *Notifier) PurgeReport(ctx context.Context, run store.PurgeRun) {
	n.enqueue(ctx, func(ctx context.Context) { n.post(ctx, "purge report", purgeReport(run)) })
}

func purgeReport(run store.PurgeRun) Message {
	var total int64
	var images, purged int
	e := &discordgo.MessageEmbed{Title: iconPurge + " Purge finished", Color: colorOK}
	for _, op := range run.Operations {
		value := ""
		switch {
		case op.State == protocol.OpExpired:
			value = iconOffline + " offline, not purged; the next purge tries again"
			e.Color = colorWarn
		case op.Outcome.Result != nil && op.Outcome.Result.Purge != nil:
			pr := op.Outcome.Result.Purge
			total += pr.BytesFreed
			images += pr.ImagesRemoved
			purged += len(pr.Purged)
			value = fmt.Sprintf("%s · %s · %s removed · **%s** freed", plural(len(pr.Purged), "snapshot"),
				plural(pr.PinsRemoved, "pin"), plural(pr.ImagesRemoved, "image"), bytesText(pr.BytesFreed))
			if len(pr.Missing) > 0 {
				value += "\n" + plural(len(pr.Missing), "snapshot") + " already gone from the agent"
			}
			if len(pr.Kept) > 0 {
				value += "\nKept: " + escape(truncate(strings.Join(pr.Kept, "; "), 300))
			}
		default:
			value = iconFailed + " " + escape(truncate(op.Outcome.Message, 300))
			if value == iconFailed+" " {
				value += op.State
			}
			e.Color = colorWarn
		}
		e.Fields = append(e.Fields, field(iconHost+" "+escape(op.HostName), value, false))
	}
	for _, ph := range run.Skipped {
		value := "nothing to remove"
		if ph.Skipped != "" {
			value = iconHeld + " skipped: " + ph.Skipped
		}
		e.Fields = append(e.Fields, field(iconHost+" "+escape(ph.HostName), value, false))
	}
	e.Description = fmt.Sprintf("Freed **%s**: %s and %s removed.", bytesText(total), plural(purged, "snapshot"), plural(images, "image"))
	by := "Scheduled"
	if run.InitiatorKind == "user" && run.InitiatorDiscordID != "" {
		by = "Started by <@" + run.InitiatorDiscordID + ">"
	}
	e.Footer = footer(by, "/purge schedule")
	return Message{Embeds: []*discordgo.MessageEmbed{e}}
}

// bytesText is a size in the largest unit that keeps it at least 1, with
// binary units as Docker shows them.
func bytesText(n int64) string {
	units := []string{"B", "KB", "MB", "GB", "TB"}
	f := float64(n)
	i := 0
	for f >= 1024 && i < len(units)-1 {
		f /= 1024
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%d B", n)
	}
	return fmt.Sprintf("%.1f %s", f, units[i])
}
