package discord

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// The card that cut 3.1.0.5790 and 3.1.0.5813 to the same "3.1.0.579…"
// (owner, 2026-12-04): each version now gets its own line's width.
func TestChangeListKeepsVersionsThatDifferNearTheEnd(t *testing.T) {
	s := changeList(sameWord([]changeRow{
		{"plex", "latest", "new build", "OK"},
		{"prowlarr", "3.1.0.5790", "3.1.0.5813", "OK"},
	}), 1800)
	if !hasChange(s, "prowlarr", "3.1.0.5790", "3.1.0.5813") || !hasChange(s, "plex", "latest", "new build") {
		t.Fatalf("versions:\n%s", s)
	}
	if strings.Contains(s, "OK") {
		t.Errorf("every container succeeded, which the title says, so no result word:\n%s", s)
	}
	for _, line := range strings.Split(s, "\n") {
		if n := utf8.RuneCountInString(line); n > 40 {
			t.Errorf("line of %d columns is wider than a phone: %q", n, line)
		}
	}
}

func TestChangeListShowsResultsWhenTheyDiffer(t *testing.T) {
	s := changeList(sameWord([]changeRow{
		{"web", "1.27", "1.28", "OK"},
		{"database-primary", "16.4", "16.5", "Failed"},
	}), 1800)
	if !hasChange(s, "web", "1.27", "1.28", "OK") || !hasChange(s, "database-primary", "16.4", "16.5", "Failed") {
		t.Fatalf("results:\n%s", s)
	}
	if !strings.Contains(s, "web               OK") {
		t.Errorf("result words line up after the longest name:\n%s", s)
	}
}

func TestChangeListKeepsAResultNoneSucceeded(t *testing.T) {
	s := changeList(sameWord([]changeRow{{"web", "1.27", "1.28", "Failed"}}, "Failed", "Skipped"), 1800)
	if !hasChange(s, "web", "1.27", "1.28", "Failed") {
		t.Fatalf("a lone failure keeps its word:\n%s", s)
	}
}

func TestMiddleCutKeepsTheStartAndTheDifferingEnd(t *testing.T) {
	from := middleCut("version-2026.11.28-build.4410", maxChangeVersion)
	to := middleCut("version-2026.12.02-build.4471", maxChangeVersion)
	if utf8.RuneCountInString(from) != maxChangeVersion || !strings.Contains(from, "…") {
		t.Fatalf("cut = %q", from)
	}
	if from == to || !strings.HasSuffix(to, "4471") {
		t.Errorf("the ends differ, so the cut versions must too: %q, %q", from, to)
	}
	if got := middleCut("1.2.3", maxChangeVersion); got != "1.2.3" {
		t.Errorf("short versions stay whole: %q", got)
	}
}

func TestChangeListSaysHowManyWereLeftOut(t *testing.T) {
	var rows []changeRow
	for range 100 {
		rows = append(rows, changeRow{"service-with-a-long-name", "1.0.0", "1.0.1", ""})
	}
	s := changeList(rows, 500)
	if len(s) > 500 || !strings.Contains(s, "more") {
		t.Fatalf("len %d:\n%s", len(s), s)
	}
}
