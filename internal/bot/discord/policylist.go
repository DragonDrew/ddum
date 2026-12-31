package discord

import (
	"context"
	"sort"
	"strconv"
	"strings"

	"github.com/bwmarrin/discordgo"

	"github.com/DragonDrew/ddum/internal/bot/domain"
	"github.com/DragonDrew/ddum/internal/bot/store"
)

// policyList shows every level that sets something, in the order policies are
// inherited: global, hosts, stacks, groups, containers.
func (r *Router) policyList(ctx context.Context) Response {
	all, err := r.Store.Policies(ctx)
	if err != nil {
		return r.internalError("load policies", err)
	}
	type entry struct{ name, set string }
	byLevel := map[string][]entry{}
	for key, f := range all {
		set := policyText(f)
		if set == "" {
			continue
		}
		name, ok := "everything", true
		if key.Level != domain.LevelGlobal {
			name, ok = r.policyName(ctx, key)
		}
		if ok {
			byLevel[key.Level] = append(byLevel[key.Level], entry{name, set})
		}
	}
	var ls []string
	for _, l := range []struct{ level, title string }{
		{domain.LevelGlobal, "🌐 Global"}, {domain.LevelHost, iconHost + " Hosts"}, {domain.LevelStack, iconUpdates + " Stacks"},
		{domain.LevelGroup, "🔗 Groups"}, {domain.LevelContainer, "🧱 Containers"},
	} {
		es := byLevel[l.level]
		if len(es) == 0 {
			continue
		}
		sort.Slice(es, func(i, j int) bool { return strings.ToLower(es[i].name) < strings.ToLower(es[j].name) })
		ls = append(ls, "\n**"+l.title+"**")
		for _, e := range es {
			ls = append(ls, "• "+e.name+" · "+e.set)
		}
	}
	return reply(Message{Embeds: []*discordgo.MessageEmbed{{
		Title:       iconPolicy + " Policies",
		Description: lines(ls, maxDescription, "/policy show for one of them"),
		Color:       colorInfo,
		Footer:      footer("The most specific level wins", "what applies to one: /policy show"),
	}}})
}

// policyName names what a policy is set on. It reports false for something
// that no longer exists or is on a removed host.
func (r *Router) policyName(ctx context.Context, key store.PolicyKey) (string, bool) {
	switch key.Level {
	case domain.LevelHost:
		h, err := r.Store.Host(ctx, key.ID)
		return "**" + escape(h.DisplayName) + "**", err == nil && !h.Removed()
	case domain.LevelStack:
		s, err := r.Store.Stack(ctx, key.ID)
		return "**" + escape(s.DisplayName) + "** on " + escape(s.HostName), err == nil
	case domain.LevelGroup:
		g, err := r.Store.GetGroup(ctx, key.ID)
		return "**" + escape(g.DisplayName) + "**", err == nil
	case domain.LevelContainer:
		c, err := r.Store.Container(ctx, key.ID)
		return "**" + escape(c.DisplayName) + "** in " + escape(c.StackName) + " on " + escape(c.HostName), err == nil
	}
	return "", false
}

// policyText lists the fields one level sets, or "" for none.
func policyText(f domain.PolicyFields) string {
	var out []string
	add := func(name, value string) { out = append(out, name+" "+value) }
	if f.Mode != nil {
		add(domain.FieldMode, *f.Mode)
	}
	if f.TagTrack != nil {
		add(domain.FieldTagTrack, *f.TagTrack)
	}
	if f.TagPattern != nil {
		add(domain.FieldTagPattern, code(*f.TagPattern))
	}
	if f.AutoRollback != nil {
		add(domain.FieldAutoRollback, strconv.FormatBool(*f.AutoRollback))
	}
	if f.WaitDays != nil {
		add(domain.FieldWaitDays, orOff(*f.WaitDays, "day"))
	}
	if f.WatchHours != nil {
		add(domain.FieldWatchHours, orOff(*f.WatchHours, "hour"))
	}
	if f.VerifyTimeout != nil {
		add(domain.FieldVerifyTimeout, strconv.Itoa(*f.VerifyTimeout)+" s")
	}
	if f.VerifyStable != nil {
		add(domain.FieldVerifyStable, strconv.Itoa(*f.VerifyStable)+" s")
	}
	return strings.ReplaceAll(strings.Join(out, ", "), "_seconds ", " ")
}
