package domain

import (
	"strings"
	"testing"
)

// immich's database image puts two component versions in one tag, so the
// usual rules see a new stem every release and never offer one.
var immichTags = []string{
	"14-vectorchord0.4.2-pgvectors0.2.0",
	"14-vectorchord0.4.3-pgvectors0.2.0",
	"14-vectorchord0.5.0-pgvectors0.2.0",
	"14-vectorchord0.5.1-pgvectors0.3.0",
	"15-vectorchord0.6.0-pgvectors0.3.0",
	"14-vectorchord0.6.0-rc1-pgvectors0.3.0",
	"latest",
}

const immichCurrent = "14-vectorchord0.4.3-pgvectors0.2.0"

func TestTagPatternFollowsOneComponent(t *testing.T) {
	if got, ok := SelectVersion(immichCurrent, immichTags, TrackAny, false); ok {
		t.Fatalf("without a pattern nothing is comparable, got %q", got)
	}
	fixed, err := ParseTagPattern(`14-vectorchord(?P<version>[0-9.]+)-pgvectors0\.2\.0`)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := SelectVersionWith(fixed, immichCurrent, immichTags, TrackAny, false); !ok || got != "14-vectorchord0.5.0-pgvectors0.2.0" {
		t.Errorf("pgvectors fixed: %q %v", got, ok)
	}
	loose, _ := ParseTagPattern(`14-vectorchord(?P<version>[0-9.]+)-pgvectors[0-9.]+`)
	if got, ok := SelectVersionWith(loose, immichCurrent, immichTags, TrackAny, false); !ok || got != "14-vectorchord0.5.1-pgvectors0.3.0" {
		t.Errorf("pgvectors free: %q %v", got, ok)
	}
	if got, ok := SelectVersionWith(loose, immichCurrent, immichTags, TrackSameMinor, false); ok {
		t.Errorf("same-minor keeps vectorchord at 0.4: got %q", got)
	}
	tr := ClassifyTracking("ghcr.io/immich-app/postgres:"+immichCurrent, []string{"ghcr.io/immich-app/postgres@sha256:" + strings.Repeat("a", 64)}, false, loose)
	if tr.Mode != TrackingVersion {
		t.Errorf("tracking = %+v", tr)
	}
}

func TestParseTagPatternRefusesUnusablePatterns(t *testing.T) {
	for _, p := range []string{`14-(.*)`, `(?P<version>\d+)-(?P<version>\d+)`, `(?P<version>[0-9.]+`, strings.Repeat("a", MaxTagPattern+1)} {
		if _, err := ParseTagPattern(p); err == nil {
			t.Errorf("%q parsed", p)
		}
	}
	if p, err := ParseTagPattern(""); err != nil || !p.IsZero() {
		t.Error("empty is no pattern")
	}
	// Anchored to the whole tag: a pattern for part of it doesn't match.
	p, _ := ParseTagPattern(`vectorchord(?P<version>[0-9.]+)`)
	if _, ok := p.Parse(immichCurrent); ok {
		t.Error("the pattern matched part of the tag")
	}
}
