package executor

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/DragonDrew/ddum/internal/protocol"
)

// The last log lines of a container that failed. Logs can hold
// secrets, and these go to the bot's database and on to Discord, so what is
// recognised is masked here, on the host. SHARE_LOGS=false sends none.

const (
	maxLogLine       = 300 // runes kept of one line
	maxLogContainers = 5   // containers per operation or request
	logTimeout       = 10 * time.Second
)

var (
	ansiRE = regexp.MustCompile(`\x1b(\[[0-9;?]*[ -/]*[@-~]|\][^\x07\x1b]*(\x07|\x1b\\)|[@-Z\\-_])`)

	// Secrets that show themselves, for what no env file or variable knows.
	logSecretREs = []struct {
		re   *regexp.Regexp
		with string
	}{
		{regexp.MustCompile(`(?i)\b(bearer|basic)\s+[a-z0-9._~+/=-]{8,}`), "$1 ***"},
		{regexp.MustCompile(`://[^\s/@]+@`), "://***@"},
		{regexp.MustCompile(`\beyJ[\w-]{8,}\.[\w-]+(\.[\w-]*)?`), "***"},
		{regexp.MustCompile(`(?i)([\w-]*(?:password|passwd|pwd|passphrase|secret|token|api[_-]?key|private[_-]?key)["']?\s*[:=]\s*)("[^"]*"|'[^']*'|[^\s,;&"']+)`), "$1***"},
	}
)

// tidyLog makes a log fit to show: no colours or control characters, known and
// recognisable secrets masked, and only the last lines.
func tidyLog(s string, values []string) string {
	s = ansiRE.ReplaceAllString(s, "")
	// Masked before anything is cut, so no secret is left half shown.
	s = maskValues(s, values)
	for _, m := range logSecretREs {
		s = m.re.ReplaceAllString(s, m.with)
	}
	var lines []string
	for _, l := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if i := strings.LastIndex(strings.TrimRight(l, "\r"), "\r"); i >= 0 {
			l = l[i+1:] // a progress bar: what a terminal would show
		}
		l = strings.TrimRight(strings.Map(func(r rune) rune {
			switch {
			case r == '\t':
				return ' '
			case r < ' ' || r == 0x7f || r == '\uFFFD':
				return -1
			}
			return r
		}, l), " ")
		if l == "" {
			continue
		}
		if r := []rune(l); len(r) > maxLogLine {
			l = string(r[:maxLogLine]) + "…"
		}
		lines = append(lines, l)
	}
	lines = lines[max(0, len(lines)-protocol.MaxLogLines):]
	for len(lines) > 1 && len(strings.Join(lines, "\n")) > protocol.MaxLogBytes {
		lines = lines[1:]
	}
	return strings.Join(lines, "\n")
}

// containerLog reads and tidies one container's log. values are the secrets
// known already; the container's own environment is added to them.
func (x *Executor) containerLog(ctx context.Context, id string, env, values []string) string {
	raw, err := x.Engine.Logs(ctx, id, protocol.MaxLogLines)
	if err != nil {
		x.Log.Warn("read container logs", "container", id, "err", err) // no log driver, say
		return ""
	}
	seen := map[string]bool{}
	for _, v := range values {
		seen[v] = true
	}
	for _, kv := range env {
		if name, v, ok := strings.Cut(kv, "="); ok {
			addSensitive(seen, name, v)
		}
	}
	return tidyLog(raw, longestFirst(seen))
}

// attachLogs adds the log of every container that failed to its outcome. A
// container that was not replaced is left out: its log is the old version's.
func (x *Executor) attachLogs(ctx context.Context, project string, before map[string]projectContainer, stackID string, outcomes []protocol.ContainerOutcome) {
	if !x.ShareLogs {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 2*logTimeout)
	defer cancel()
	now, err := x.projectContainers(ctx, project)
	if err != nil {
		return
	}
	var values []string
	done := 0
	for i := range outcomes {
		o := &outcomes[i]
		if o.Outcome != protocol.OutcomeFailed || stackID != "" && o.StackID != stackID || done == maxLogContainers {
			continue
		}
		c, ok := now[o.IdentityKey]
		if !ok || c.id == before[o.IdentityKey].id {
			continue
		}
		if done == 0 {
			values = x.sensitiveValues(ctx)
		}
		done++
		o.Logs = x.containerLog(ctx, c.id, c.env, values)
	}
}

// Logs answers the bot's request for the logs of containers in trouble. It
// answers for each one, with no text when there is nothing to show, so the
// bot stops asking. Containers the inventory does not have are refused.
func (x *Executor) Logs(ctx context.Context, dockerIDs []string) []protocol.ContainerLog {
	out := []protocol.ContainerLog{}
	if !x.ShareLogs {
		return out
	}
	ctx, cancel := context.WithTimeout(ctx, 2*logTimeout)
	defer cancel()
	known := map[string]bool{}
	for _, st := range x.Inventory() {
		for _, c := range st.Containers {
			known[c.DockerID] = true
		}
	}
	list, err := x.Engine.Containers(ctx)
	if err != nil {
		return out
	}
	env := map[string][]string{}
	for _, c := range list {
		env[c.ID] = c.Env
	}
	values := x.sensitiveValues(ctx)
	for _, id := range dockerIDs[:min(len(dockerIDs), maxLogContainers)] {
		l := protocol.ContainerLog{DockerID: id}
		if _, exists := env[id]; exists && known[id] {
			l.Text = x.containerLog(ctx, id, env[id], values)
		}
		out = append(out, l)
	}
	return out
}
