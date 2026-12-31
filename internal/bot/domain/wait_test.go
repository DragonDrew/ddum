package domain

import (
	"testing"
	"time"
)

func TestUpdateWait(t *testing.T) {
	day := 24 * time.Hour
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name            string
		days            int
		detected, since time.Duration // after t0
		now             time.Duration
		tooNew, waiting bool
		until           time.Duration
	}{
		{"off", 0, 0, 0, 0, false, false, -1},
		{"fresh", 3, 0, 0, 0, true, true, 3 * day},
		{"just before", 3, 0, 0, 3*day - time.Second, true, true, 3 * day},
		{"old enough", 3, 0, 0, 3 * day, false, false, 3 * day},
		{"a newer version starts again", 3, 2 * day, 0, 4 * day, true, true, 5 * day},
		{"but not past three waits", 3, 8 * day, 0, 8 * day, true, true, 9 * day},
		{"then it asks, and stays too new to deploy", 3, 8 * day, 0, 9 * day, true, false, 9 * day},
		{"until it is old enough after all", 3, 8 * day, 0, 11 * day, false, false, 11 * day},
	} {
		w := UpdateWait(tc.days, t0.Add(tc.detected), t0.Add(tc.since), t0.Add(tc.now))
		if w.TooNew != tc.tooNew || w.Waiting != tc.waiting || (tc.until >= 0 && !w.Until.Equal(t0.Add(tc.until))) {
			t.Errorf("%s: %+v", tc.name, w)
		}
	}
}

func TestWaitingStates(t *testing.T) {
	f := UpdateFacts{Kind: "digest", Mode: ModeAutomatic, DeploySupported: true, HostApproved: true, HostOnline: true}
	for _, tc := range []struct {
		wait    Wait
		snoozed bool
		want    string
	}{
		{Wait{}, false, StateAutomatic},
		{Wait{TooNew: true, Waiting: true}, false, StateWaiting},
		{Wait{TooNew: true, Waiting: true}, true, StateSnoozed},
		{Wait{TooNew: true}, false, StatePending}, // ddum asks rather than deploying it
	} {
		f.Wait, f.Snoozed = tc.wait, tc.snoozed
		if got, _ := UpdateState(f); got != tc.want {
			t.Errorf("%+v snoozed=%v: %s, want %s", tc.wait, tc.snoozed, got, tc.want)
		}
	}
	for _, tc := range []struct {
		states []string
		want   string
	}{
		{[]string{StateWaiting, StatePending}, StatePending},
		{[]string{StateWaiting, StateSnoozed}, StateWaiting},
		{[]string{StateWaiting, StateHeld}, StateHeld},
	} {
		if got := ScopeState(tc.states); got != tc.want {
			t.Errorf("%v: %s, want %s", tc.states, got, tc.want)
		}
	}
	m := MemberFacts{Name: "a", Mode: ModeAutomatic, HostID: "h"}
	young := m
	young.Wait = Wait{TooNew: true, Waiting: true}
	if ev := EvaluateGroup([]MemberFacts{m, young}); ev.AutoDeploy || !ev.Waiting || !ev.ManualApprovalAllowed() {
		t.Fatalf("a waiting member holds the group's automatic deployment only: %+v", ev)
	}
}
