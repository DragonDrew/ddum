package domain

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Cron is a parsed five-field cron expression: minute, hour, day of month,
// month, day of week, in the bot's time zone. Each field allows *,
// numbers, ranges (1-5), lists (1,15) and steps (*/15, 1-5/2). Day of week is
// 0-7, Sunday being 0 or 7. As in cron, when both day fields are restricted a
// day matching either one runs.
type Cron struct {
	expr                         string
	minute, hour, dom, month, dw [64]bool
	domAny, dowAny               bool
}

// Purge schedule presets.
const (
	PurgeOff     = "off"
	PurgeDaily   = "daily"
	PurgeWeekly  = "weekly"
	PurgeMonthly = "monthly"
	// DefaultPurgeCron is weekly on Sunday at 03:00 (owner, 2026-12-04).
	DefaultPurgeCron = "0 3 * * 0"
)

// ParseCron parses a five-field cron expression.
func ParseCron(expr string) (Cron, error) {
	f := strings.Fields(expr)
	if len(f) != 5 {
		return Cron{}, errors.New("a schedule has five fields: minute hour day-of-month month day-of-week")
	}
	c := Cron{expr: strings.Join(f, " ")}
	specs := []struct {
		name     string
		set      *[64]bool
		min, max int
	}{
		{"minute", &c.minute, 0, 59}, {"hour", &c.hour, 0, 23}, {"day of month", &c.dom, 1, 31},
		{"month", &c.month, 1, 12}, {"day of week", &c.dw, 0, 7},
	}
	for i, s := range specs {
		if err := parseField(f[i], s.set, s.min, s.max); err != nil {
			return Cron{}, fmt.Errorf("%s: %w", s.name, err)
		}
	}
	if c.dw[7] {
		c.dw[0] = true
	}
	c.domAny, c.dowAny = f[2] == "*", f[4] == "*"
	return c, nil
}

func parseField(s string, set *[64]bool, min, max int) error {
	for _, part := range strings.Split(s, ",") {
		rng, stepText, hasStep := strings.Cut(part, "/")
		step := 1
		if hasStep {
			n, err := strconv.Atoi(stepText)
			if err != nil || n < 1 {
				return fmt.Errorf("bad step %q", stepText)
			}
			step = n
		}
		lo, hi := min, max
		if rng != "*" {
			a, b, isRange := strings.Cut(rng, "-")
			var err error
			if lo, err = strconv.Atoi(a); err != nil {
				return fmt.Errorf("bad value %q", a)
			}
			hi = lo
			if isRange {
				if hi, err = strconv.Atoi(b); err != nil {
					return fmt.Errorf("bad value %q", b)
				}
			} else if hasStep {
				hi = max
			}
		}
		if lo < min || hi > max || lo > hi {
			return fmt.Errorf("%q is outside %d-%d", part, min, max)
		}
		for v := lo; v <= hi; v += step {
			set[v] = true
		}
	}
	return nil
}

// String is the expression, with single spaces.
func (c Cron) String() string { return c.expr }

func (c Cron) dayMatches(t time.Time) bool {
	dom, dow := c.dom[t.Day()], c.dw[int(t.Weekday())]
	switch {
	case c.domAny && c.dowAny:
		return true
	case c.domAny:
		return dow
	case c.dowAny:
		return dom
	}
	return dom || dow
}

// Next is the first time after t that the schedule runs, in t's location, or
// the zero time if it never does within five years (such as 0 0 31 2 *).
func (c Cron) Next(t time.Time) time.Time {
	t = t.Truncate(time.Minute).Add(time.Minute)
	limit := t.AddDate(5, 0, 0)
	for t.Before(limit) {
		if !c.month[int(t.Month())] {
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, t.Location())
			continue
		}
		if !c.dayMatches(t) {
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, t.Location())
			continue
		}
		if !c.hour[t.Hour()] {
			t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour()+1, 0, 0, 0, t.Location())
			continue
		}
		if !c.minute[t.Minute()] {
			t = t.Add(time.Minute)
			continue
		}
		return t
	}
	return time.Time{}
}

// PresetCron is the expression for a preset: daily at hour, weekly on
// weekday (0 Sunday-6) at hour, or monthly on day (1-28) at hour.
func PresetCron(frequency string, day, hour int) (string, error) {
	if hour < 0 || hour > 23 {
		return "", errors.New("the hour must be 0-23")
	}
	switch frequency {
	case PurgeDaily:
		return fmt.Sprintf("0 %d * * *", hour), nil
	case PurgeWeekly:
		if day < 0 || day > 6 {
			return "", errors.New("the weekday must be 0 (Sunday) to 6")
		}
		return fmt.Sprintf("0 %d * * %d", hour, day), nil
	case PurgeMonthly:
		if day < 1 || day > 28 {
			return "", errors.New("the day of the month must be 1-28, so every month has it")
		}
		return fmt.Sprintf("0 %d %d * *", hour, day), nil
	}
	return "", fmt.Errorf("unknown frequency %q", frequency)
}

// DescribeCron says a schedule in words when it is one of the presets, and
// otherwise returns the expression itself.
func DescribeCron(expr string) string {
	if expr == "" || expr == PurgeOff {
		return "Off"
	}
	f := strings.Fields(expr)
	if len(f) != 5 || f[0] != "0" || f[3] != "*" {
		return "`" + expr + "`"
	}
	hour, err := strconv.Atoi(f[1])
	if err != nil {
		return "`" + expr + "`"
	}
	at := fmt.Sprintf("%02d:00", hour)
	switch {
	case f[2] == "*" && f[4] == "*":
		return "Daily at " + at
	case f[2] == "*":
		if d, err := strconv.Atoi(f[4]); err == nil && d >= 0 && d <= 7 {
			return "Weekly on " + time.Weekday(d%7).String() + " at " + at
		}
	case f[4] == "*":
		if d, err := strconv.Atoi(f[2]); err == nil {
			return "Monthly on the " + ordinal(d) + " at " + at
		}
	}
	return "`" + expr + "`"
}

func ordinal(n int) string {
	suffix := "th"
	switch {
	case n%100 >= 11 && n%100 <= 13:
	case n%10 == 1:
		suffix = "st"
	case n%10 == 2:
		suffix = "nd"
	case n%10 == 3:
		suffix = "rd"
	}
	return strconv.Itoa(n) + suffix
}
