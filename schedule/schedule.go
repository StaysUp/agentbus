// Package schedule reads when a thing is due: every, an interval, or cron with a
// timezone, five fields read in that zone. It is the one reader of both: a
// timer (queue/timer.go) is due by it, and a program's file is checked with it
// (packages/program.go), so a file that passes is a timer that can be made. It
// uses nothing of the module.
//
// Written here, not taken from a library, for summer time (DESIGN_programs.md,
// section 5): a time the clock skips is due once, at the next minute that
// exists, and a time it repeats is due once, the first time. robfig/cron, the
// usual Go reader, does not run a job in a skipped hour.
package schedule

import (
	"regexp"
	"strconv"
	"strings"
	"time"

	// The zones, for a control in a container that has none.
	_ "time/tzdata"
)

// The bounds of every, and of a cron line in bytes.
const (
	minEvery = time.Minute
	maxEvery = 365 * 24 * time.Hour
	// maxCron holds a line that lists every value of every field.
	maxCron = 512
)

// Why a field is refused, in words that follow its name. Fixed wording.
const (
	whyEvery  = "must be a whole number and m, h or d, such as 30m, 2h or 1d: at least 1m, at most 365d"
	whyCron   = "must be five fields: minute (0-59), hour (0-23), day of the month (1-31), month (1-12) and day of the week (0-7, 0 and 7 are Sunday), each a *, a number, a range such as 1-5, a step such as */15, or a list of those with commas"
	whyNever  = "names a day that never comes"
	whyNoZone = "is required with cron: an IANA zone, such as Europe/Belgrade or UTC"
	whyZone   = "must be an IANA zone, such as Europe/Belgrade or UTC"
	whyNoCron = "goes with cron only"
)

// Error is why a schedule is refused, in words fit for the caller: the field,
// every, cron or timezone, and what is wrong with it.
type Error struct{ Field, Why string }

func (e *Error) Error() string { return e.Field + " " + e.Why }

// Schedule says when a thing is due after a time: from is when it was made,
// which an interval counts from.
type Schedule interface {
	Next(from, after time.Time) time.Time
}

// Of reads a schedule: every, or cron with zone. Its error is an *Error.
func Of(every, cron, zone string) (Schedule, error) {
	if cron == "" {
		if zone != "" {
			return nil, &Error{"timezone", whyNoCron}
		}
		if why := EveryWhy(every); why != "" {
			return nil, &Error{"every", why}
		}
		d, _ := readEvery(every)
		return interval(d), nil
	}
	if why := ZoneWhy(zone); why != "" {
		return nil, &Error{"timezone", why}
	}
	if why := CronWhy(cron); why != "" {
		return nil, &Error{"cron", why}
	}
	c, _ := readCron(cron)
	c.loc, _ = time.LoadLocation(zone)
	return c, nil
}

// EveryWhy says what is wrong with s as an interval, or "".
func EveryWhy(s string) string {
	if _, ok := readEvery(s); !ok {
		return whyEvery
	}
	return ""
}

// CronWhy says what is wrong with line as cron's five fields, or "".
func CronWhy(line string) string {
	c, ok := readCron(line)
	switch {
	case !ok:
		return whyCron
	case !c.comes():
		return whyNever
	}
	return ""
}

// ZoneWhy says what is wrong with zone as the zone of a cron line, or "".
func ZoneWhy(zone string) string {
	// LoadLocation reads "" as UTC and "Local" as the machine's own: neither
	// names a zone.
	if zone == "" {
		return whyNoZone
	}
	if _, err := time.LoadLocation(zone); err != nil || zone == "Local" {
		return whyZone
	}
	return ""
}

var everyShape = regexp.MustCompile(`^([1-9][0-9]{0,5})([mhd])$`)

func readEvery(s string) (time.Duration, bool) {
	m := everyShape.FindStringSubmatch(s)
	if m == nil {
		return 0, false
	}
	n, _ := strconv.Atoi(m[1])
	unit := map[string]time.Duration{"m": time.Minute, "h": time.Hour, "d": 24 * time.Hour}[m[2]]
	if time.Duration(n) > maxEvery/unit { // before the product, which could overflow
		return 0, false
	}
	d := time.Duration(n) * unit
	return d, d >= minEvery
}

// interval is due at each whole number of itself after the timer was made.
type interval time.Duration

func (i interval) Next(from, after time.Time) time.Time {
	d := time.Duration(i)
	if after.Before(from) {
		return from.Add(d)
	}
	return from.Add((after.Sub(from)/d + 1) * d)
}

// cronTimes is a cron line: the values each field allows, one bit each.
type cronTimes struct {
	minute, hour, day, month, weekday uint64
	// anyDay: the day of the month or of the week starts with *, so a day must
	// match both. With both named, a day matches either, as cron has it.
	anyDay bool
	loc    *time.Location
}

func readCron(line string) (cronTimes, bool) {
	f := strings.Fields(line)
	if len(f) != 5 || len(line) > maxCron {
		return cronTimes{}, false
	}
	var c cronTimes
	for i, x := range []struct {
		to       *uint64
		min, max int
	}{{&c.minute, 0, 59}, {&c.hour, 0, 23}, {&c.day, 1, 31}, {&c.month, 1, 12}, {&c.weekday, 0, 7}} {
		var ok bool
		if *x.to, ok = readField(f[i], x.min, x.max); !ok {
			return cronTimes{}, false
		}
	}
	if c.weekday&(1<<7) != 0 {
		c.weekday |= 1 // 7 is Sunday too
	}
	c.anyDay = f[2][0] == '*' || f[4][0] == '*'
	return c, true
}

// readField reads one field: a list of *, a number or a range, the first and
// the last with a step.
func readField(s string, lowest, highest int) (bits uint64, ok bool) {
	number := func(s string) (int, bool) {
		if s == "" || len(s) > 2 || strings.Trim(s, "0123456789") != "" {
			return 0, false
		}
		n, err := strconv.Atoi(s)
		return n, err == nil
	}
	for _, part := range strings.Split(s, ",") {
		span, by, stepped := strings.Cut(part, "/")
		from, to, step := lowest, highest, 1
		if span != "*" {
			a, b, ranged := strings.Cut(span, "-")
			if from, ok = number(a); !ok {
				return 0, false
			}
			to = from
			if ranged {
				if to, ok = number(b); !ok {
					return 0, false
				}
			} else if stepped {
				return 0, false // 5/15: cron's readers differ on it
			}
		}
		if stepped {
			if step, ok = number(by); !ok || step == 0 {
				return 0, false
			}
		}
		if from < lowest || to > highest || from > to {
			return 0, false
		}
		for n := from; n <= to; n += step {
			bits |= 1 << n
		}
	}
	return bits, true
}

// comes says a day c names comes at all: 30 February does not. In 41 years each
// date there is falls on each day of the week, 29 February too, over a century
// that has no leap day.
func (c cronTimes) comes() bool {
	for i := range 41 * 366 {
		if c.onDay(time.Date(2096, 3, 1+i, 0, 0, 0, 0, time.UTC)) {
			return true
		}
	}
	return false
}

// Next is the first due time after after. It walks the zone's own clock, day
// by day, and asks of each time on it when that is (instant). It ends, as a day
// c names comes (comes).
func (c cronTimes) Next(_, after time.Time) time.Time {
	y, mo, d := after.In(c.loc).Date()
	for i := 0; ; i++ {
		day := time.Date(y, mo, d+i, 0, 0, 0, 0, time.UTC) // a date, in no zone
		if !c.onDay(day) {
			continue
		}
		for h := range 24 {
			if c.hour&(1<<h) == 0 {
				continue
			}
			for m := range 60 {
				if c.minute&(1<<m) == 0 {
					continue
				}
				if at := instant(day.Add(time.Duration(h*60+m)*time.Minute), c.loc); at.After(after) {
					return at
				}
			}
		}
	}
}

func (c cronTimes) onDay(day time.Time) bool {
	if c.month&(1<<day.Month()) == 0 {
		return false
	}
	ofMonth, ofWeek := c.day&(1<<day.Day()) != 0, c.weekday&(1<<day.Weekday()) != 0
	if c.anyDay {
		return ofMonth && ofWeek
	}
	return ofMonth || ofWeek
}

// instant is when loc's clock shows wall, a date and time held as UTC: the
// first time, when the clock shows it twice, and, when it skips it, the moment
// it skips to. time.Date promises neither.
func instant(wall time.Time, loc *time.Location) time.Time {
	near := time.Date(wall.Year(), wall.Month(), wall.Day(), wall.Hour(), wall.Minute(), 0, 0, loc)
	// The clock's changes on either side of it: at each, the offset before and
	// the one after.
	start, end := near.ZoneBounds()
	for _, change := range []time.Time{start, end} {
		if change.IsZero() {
			continue
		}
		before := wall.Add(-offset(change.Add(-time.Second)))
		after := wall.Add(-offset(change))
		switch {
		case before.Before(change) && !after.Before(change): // shown twice
			return before.UTC()
		case !before.Before(change) && after.Before(change): // skipped
			return change.UTC()
		}
	}
	return near.UTC()
}

func offset(t time.Time) time.Duration {
	_, s := t.Zone()
	return time.Duration(s) * time.Second
}

// EveryWords is an interval EveryWhy takes in words, such as "every 30 minutes".
func EveryWords(s string) string {
	m := everyShape.FindStringSubmatch(s)
	if m == nil {
		return "every " + s
	}
	unit := map[string]string{"m": "minute", "h": "hour", "d": "day"}[m[2]]
	if m[1] == "1" {
		return "every " + unit
	}
	return "every " + m[1] + " " + unit + "s"
}

// CronWords is a line CronWhy takes in words when it is one time of day on
// every day or on days of the week, else the line itself.
func CronWords(line string) string {
	f := strings.Fields(line)
	plain := "at the times of cron " + strings.Join(f, " ")
	c, ok := readCron(line)
	if !ok || f[2] != "*" || f[3] != "*" {
		return plain
	}
	hour, err := strconv.Atoi(f[1])
	minute, err2 := strconv.Atoi(f[0])
	if err != nil || err2 != nil {
		return plain
	}
	at := " at " + time.Date(2000, 1, 1, hour, minute, 0, 0, time.UTC).Format("15:04")
	var days []string
	for i := 1; i <= 7; i++ { // Monday first
		if d := i % 7; c.weekday&(1<<d) != 0 {
			days = append(days, time.Weekday(d).String())
		}
	}
	switch n := len(days); n {
	case 7:
		return "every day" + at
	case 1:
		return "every " + days[0] + at
	default:
		return "every " + strings.Join(days[:n-1], ", ") + " and " + days[n-1] + at
	}
}
