package domain

import (
	"testing"
	"time"
)

func TestCronNext(t *testing.T) {
	zone := time.FixedZone("UTC+10", 10*3600)
	from := time.Date(2026, 12, 4, 21, 30, 0, 0, zone) // a Friday
	for _, tc := range []struct{ expr, want string }{
		{DefaultPurgeCron, "2026-12-06 03:00"},   // Sunday
		{"0 3 * * 7", "2026-12-06 03:00"},        // 7 is Sunday too
		{"0 3 * * *", "2026-12-05 03:00"},        // daily
		{"0 3 1 * *", "2027-01-01 03:00"},        // monthly
		{"*/15 * * * *", "2026-12-04 21:45"},     // steps
		{"0 9-17/4 * * 1-5", "2026-12-07 09:00"}, // weekdays 9, 13, 17
		{"30 21 4 12 *", "2027-12-04 21:30"},     // not the same minute again
		{"0 0 13 * 5", "2026-12-11 00:00"},       // either day field matches
	} {
		c, err := ParseCron(tc.expr)
		if err != nil {
			t.Fatalf("%s: %v", tc.expr, err)
		}
		if got := c.Next(from).Format("2006-01-02 15:04"); got != tc.want {
			t.Errorf("%s: next = %s, want %s", tc.expr, got, tc.want)
		}
	}
	never, _ := ParseCron("0 0 31 2 *")
	if !never.Next(from).IsZero() {
		t.Error("February 31st never comes")
	}
}

func TestParseCronRefusesBadExpressions(t *testing.T) {
	for _, expr := range []string{"", "0 3 * *", "60 * * * *", "* 24 * * *", "* * 0 * *", "* * * 13 *", "* * * * 8",
		"*/0 * * * *", "5-1 * * * *", "a * * * *", "0 3 * * * *"} {
		if _, err := ParseCron(expr); err == nil {
			t.Errorf("%q parsed", expr)
		}
	}
}

func TestPresetsAndDescriptions(t *testing.T) {
	for _, tc := range []struct {
		freq      string
		day, hour int
		expr, say string
	}{
		{PurgeDaily, 0, 3, "0 3 * * *", "Daily at 03:00"},
		{PurgeWeekly, 0, 3, "0 3 * * 0", "Weekly on Sunday at 03:00"},
		{PurgeWeekly, 3, 22, "0 22 * * 3", "Weekly on Wednesday at 22:00"},
		{PurgeMonthly, 1, 4, "0 4 1 * *", "Monthly on the 1st at 04:00"},
		{PurgeMonthly, 22, 4, "0 4 22 * *", "Monthly on the 22nd at 04:00"},
	} {
		expr, err := PresetCron(tc.freq, tc.day, tc.hour)
		if err != nil || expr != tc.expr {
			t.Errorf("%s %d %d = %q, %v; want %q", tc.freq, tc.day, tc.hour, expr, err, tc.expr)
		}
		if got := DescribeCron(expr); got != tc.say {
			t.Errorf("%s says %q, want %q", expr, got, tc.say)
		}
	}
	if _, err := PresetCron(PurgeMonthly, 31, 3); err == nil {
		t.Error("day 31 is not in every month")
	}
	if got := DescribeCron("*/30 * * * *"); got != "`*/30 * * * *`" {
		t.Errorf("custom = %q", got)
	}
	if DescribeCron(PurgeOff) != "Off" {
		t.Error("off")
	}
}
