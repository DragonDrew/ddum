package executor

import (
	"context"
	"strings"
	"testing"

	"github.com/DragonDrew/ddum/internal/agent/docker"
	"github.com/DragonDrew/ddum/internal/ids"
	"github.com/DragonDrew/ddum/internal/protocol"
)

func TestTidyLogMasksSecrets(t *testing.T) {
	in := strings.Join([]string{
		"\x1b[31mERROR\x1b[0m cannot connect",
		"dsn postgres://app:pa55word@db:5432/app",
		"Authorization: Bearer abcdef0123456789",
		`{"level":"info","api_key":"k-1234567890","port":8080}`,
		"Generated admin password: Zx9-plain",
		"session eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.c2ln",
		"known value topsecretvalue here",
		"10%\r50%\r100% done",
		"",
	}, "\n")
	got := tidyLog(in, []string{"topsecretvalue"})
	for _, bad := range []string{"\x1b", "pa55word", "abcdef0123456789", "k-1234567890", "Zx9-plain", "eyJ", "topsecretvalue", "50%"} {
		if strings.Contains(got, bad) {
			t.Errorf("%q is still there", bad)
		}
	}
	for _, want := range []string{"ERROR cannot connect", "@db:5432/app", `"port":8080`, "Generated admin password: ***", "known value *** here", "100% done"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q is missing", want)
		}
	}
	if t.Failed() {
		t.Log(got)
	}
}

func TestTidyLogKeepsTheEnd(t *testing.T) {
	got := tidyLog(strings.Repeat("old\n", 50)+strings.Repeat("x", 5000)+"\nlast\n", nil)
	ls := strings.Split(got, "\n")
	if len(ls) != protocol.MaxLogLines || ls[len(ls)-1] != "last" || len([]rune(ls[len(ls)-2])) != maxLogLine+1 {
		t.Fatalf("%d lines, ending %q", len(ls), ls[len(ls)-1])
	}
	if got := tidyLog(strings.Repeat(strings.Repeat("y", 299)+"\n", 20), nil); len(got) > protocol.MaxLogBytes {
		t.Fatalf("%d bytes", len(got))
	}
}

func TestSensitiveValues(t *testing.T) {
	seen := map[string]bool{}
	for _, kv := range [][2]string{{"DB_PASSWORD", "hunter2"}, {"PASSWORD_AUTH", "true"}, {"APP_VERSION", "1.2.3-build4"}, {"TZ", "UTC"},
		{"PIN_SECRET", "12345678"}, {"DATABASE_URL", "mysql://u:short1@db/x"}, {"PORT", "8080"}} {
		addSensitive(seen, kv[0], kv[1])
	}
	for v, want := range map[string]bool{"hunter2": true, "true": false, "1.2.3-build4": false, "UTC": false, "12345678": true, "short1": true, "8080": false} {
		if seen[v] != want {
			t.Errorf("%s masked = %v, want %v", v, seen[v], want)
		}
	}
}

// A failed update carries the new container's log, with the secrets of the
// env file and of the container itself masked.
func TestFailedUpdateCarriesTheLog(t *testing.T) {
	for _, share := range []bool{true, false} {
		h := newHarness(t, literalCompose, "UNUSED=fromenvfile1\n")
		h.x.ShareLogs = share
		h.runner.badImage = "img-bbbbbbbb"
		h.engine.Output = map[string]string{"old-web": "old version", "new-web-1": "boom fromenvfile1 literalinfile\n", "old-db": "db log"}
		h.engine.Update(func(l []docker.Container, i map[string]docker.Image) ([]docker.Container, map[string]docker.Image) {
			for n := range l {
				l[n].Env = []string{"X=literalinfile"}
			}
			return l, i
		})
		pendingTags["web"] = "docker.io/library/nginx:1.27"
		got := last(h.run(command(ids.V7{}.New(), webChange("1.27", dg("b")))))
		if got.Type != protocol.EventFailed || got.Code != protocol.FailVerify {
			t.Fatalf("last = %+v", got)
		}
		want := ""
		if share {
			want = "boom *** ***"
		}
		if log := got.Result.Containers[0].Logs; log != want {
			t.Errorf("share %v: log = %q, want %q", share, log, want)
		}
	}
}

func TestLogsAnswersOnlyForKnownContainers(t *testing.T) {
	h := newHarness(t, literalCompose, "")
	h.x.ShareLogs = true
	h.engine.Output = map[string]string{"old-web": "hello", "other": "not in the inventory"}
	got := h.x.Logs(context.Background(), []string{"old-web", "other", "old-db"})
	if len(got) != 3 || got[0].Text != "hello" || got[1].Text != "" || got[2].Text != "" {
		t.Fatalf("logs = %+v", got)
	}
	h.x.ShareLogs = false
	if got := h.x.Logs(context.Background(), []string{"old-web"}); len(got) != 0 {
		t.Fatalf("sent with SHARE_LOGS=false: %+v", got)
	}
}
