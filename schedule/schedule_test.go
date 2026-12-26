package schedule

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
)

func at(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return v.UTC()
}

// The due times of a schedule, in UTC, one after the other.
func TestScheduleTimes(t *testing.T) {
	for _, c := range []struct {
		name, every, cron, zone, from string
		want                          string
	}{
		{"every counts from when it was made", "30m", "", "", "2026-12-26T10:07:05Z", "2026-12-26T10:37:05Z 2026-12-26T11:07:05Z"},
		{"every day", "1d", "", "", "2026-12-26T10:07:05Z", "2026-12-27T10:07:05Z"},
		{"Monday at nine in Belgrade", "", "0 9 * * 1", "Europe/Belgrade", "2026-12-26T10:00:00Z", "2026-12-28T08:00:00Z 2027-01-04T08:00:00Z"},
		{"nine stays nine in summer", "", "0 9 * * *", "Europe/Belgrade", "2026-03-27T12:00:00Z", "2026-03-28T08:00:00Z 2026-03-29T07:00:00Z"},
		{"steps, ranges and lists", "", "*/20 8-9 * * 1-5", "UTC", "2026-12-25T09:10:00Z", "2026-12-25T09:20:00Z 2026-12-25T09:40:00Z 2026-12-28T08:00:00Z"},
		{"seven is Sunday", "", "0 0 * * 7", "UTC", "2026-12-26T10:00:00Z", "2026-12-27T00:00:00Z"},
		{"a day of the month or of the week", "", "0 0 1 * 1", "UTC", "2026-12-26T10:00:00Z", "2026-12-28T00:00:00Z 2027-01-01T00:00:00Z 2027-01-04T00:00:00Z"},
		{"29 February on a Sunday", "", "0 0 29 2 */7", "UTC", "2088-03-01T00:00:00Z", "2128-02-29T00:00:00Z"},
		{"29 February", "", "0 0 29 2 *", "UTC", "2096-03-01T00:00:00Z", "2104-02-29T00:00:00Z"},

		// Belgrade skips 02:00 to 03:00 on 2026-03-29 (01:00Z).
		{"a skipped time is due at the next minute there is", "", "30 2 * * *", "Europe/Belgrade", "2026-03-28T12:00:00Z", "2026-03-29T01:00:00Z 2026-03-30T00:30:00Z"},
		{"several skipped times are due once", "", "*/15 2 * * *", "Europe/Belgrade", "2026-03-28T12:00:00Z", "2026-03-29T01:00:00Z 2026-03-30T00:00:00Z"},
		// It shows 02:00 to 03:00 twice on 2026-10-25 (from 00:00Z and 01:00Z).
		{"a repeated time is due the first time", "", "30 2 * * *", "Europe/Belgrade", "2026-10-24T12:00:00Z", "2026-10-25T00:30:00Z 2026-10-26T01:30:00Z"},
		{"made between the two, it waits a day", "", "30 2 * * *", "Europe/Belgrade", "2026-10-25T00:45:00Z", "2026-10-26T01:30:00Z"},
		{"west of UTC", "", "30 1 * * *", "America/New_York", "2026-10-31T12:00:00Z", "2026-11-01T05:30:00Z 2026-11-02T06:30:00Z"},
		{"half an hour of summer time", "", "15 2 * * *", "Australia/Lord_Howe", "2026-10-03T00:00:00Z", "2026-10-03T15:30:00Z"},
		{"a skipped midnight", "", "0 0 * * *", "America/Santiago", "2026-09-05T12:00:00Z", "2026-09-06T04:00:00Z"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, err := Of(c.every, c.cron, c.zone)
			if err != nil {
				t.Fatal(err)
			}
			from := at(t, c.from)
			var got []string
			for now := from; len(got) < len(strings.Fields(c.want)); {
				next := s.Next(from, now)
				if !next.After(now) {
					t.Fatalf("after %s: %s", now, next)
				}
				got, now = append(got, next.Format(time.RFC3339)), next
			}
			if strings.Join(got, " ") != c.want {
				t.Errorf("due %v, want %s", got, c.want)
			}
		})
	}
}

func TestSchedulesRefused(t *testing.T) {
	for _, c := range []struct{ every, cron, zone, field, why string }{
		{"", "", "", "every", whyEvery}, {"30s", "", "", "every", whyEvery}, {"0m", "", "", "every", whyEvery}, {"1.5h", "", "", "every", whyEvery},
		{"366d", "", "", "every", whyEvery}, {"213504d", "", "", "every", whyEvery}, {"999999d", "", "", "every", whyEvery}, {"8761h", "", "", "every", whyEvery}, {"-1m", "", "", "every", whyEvery},
		{"30m", "", "UTC", "timezone", whyNoCron},
		{"", "0 9 * * 1", "", "timezone", whyNoZone}, {"", "0 9 * * 1", "Local", "timezone", whyZone}, {"", "0 9 * * 1", "Mars/Base", "timezone", whyZone},
		{"", "0 9 * * 1", "../etc/passwd", "timezone", whyZone}, {"", "0 9 * * 1", "+02:00", "timezone", whyZone}, {"", "0 9 * * 1", "Belgrade", "timezone", whyZone},
		{"", "0 9 * *", "UTC", "cron", whyCron}, {"", "0 9 * * 1 2026", "UTC", "cron", whyCron}, {"", "60 9 * * *", "UTC", "cron", whyCron}, {"", "0 24 * * *", "UTC", "cron", whyCron},
		{"", "0 9 0 * *", "UTC", "cron", whyCron}, {"", "0 0 * 13 *", "UTC", "cron", whyCron}, {"", "0 0 * * 8", "UTC", "cron", whyCron},
		{"", "0 9 * * 5-1", "UTC", "cron", whyCron}, {"", "*/0 * * * *", "UTC", "cron", whyCron}, {"", "5/15 * * * *", "UTC", "cron", whyCron},
		{"", "0 9 * * MON", "UTC", "cron", whyCron}, {"", ", * * * *", "UTC", "cron", whyCron}, {"", "1, * * * *", "UTC", "cron", whyCron}, {"", "@daily", "UTC", "cron", whyCron},
		{"", "+5 * * * *", "UTC", "cron", whyCron}, {"", "-1 * * * *", "UTC", "cron", whyCron}, {"", strings.Repeat("1,", 256) + "1 * * * *", "UTC", "cron", whyCron},
		{"", "0 0 30 2 *", "UTC", "cron", whyNever}, {"", "0 0 31 4,6 *", "UTC", "cron", whyNever}, {"", "0 0 31 2 */2", "UTC", "cron", whyNever},
	} {
		var refused *Error
		if _, err := Of(c.every, c.cron, c.zone); !errors.As(err, &refused) || *refused != (Error{c.field, c.why}) {
			t.Errorf("%q %q %q: %v, want %s %s", c.every, c.cron, c.zone, err, c.field, c.why)
		}
	}
	// A day of the month or of the week, as cron reads two; and the longest.
	for _, cron := range []string{"0 0 31 2 1", "5,35 0 1,15 * *", "0 8-18/2 * * 1-5"} {
		if why := CronWhy(cron); why != "" {
			t.Errorf("cron %q: %s", cron, why)
		}
	}
	all := func(from, to int) string {
		var s []string
		for n := from; n <= to; n++ {
			s = append(s, strconv.Itoa(n))
		}
		return strings.Join(s, ",")
	}
	if why := CronWhy(all(0, 59) + " " + all(0, 23) + " " + all(1, 31) + " " + all(1, 12) + " " + all(0, 7)); why != "" {
		t.Errorf("every value listed: %s", why)
	}
	if why := EveryWhy("365d"); why != "" {
		t.Errorf("365d: %s", why)
	}
}

func TestScheduleWords(t *testing.T) {
	for cron, want := range map[string]string{
		"30 7 * * *": "every day at 07:30", "0 9 * * 1": "every Monday at 09:00", "0 9 * * 1,4": "every Monday and Thursday at 09:00",
		"0 9 * * 0,5-6": "every Friday, Saturday and Sunday at 09:00", "0 9 * * 1-7": "every day at 09:00",
		"*/15 * * * *": "at the times of cron */15 * * * *", "0 9 1 * *": "at the times of cron 0 9 1 * *",
	} {
		if got := CronWords(cron); got != want {
			t.Errorf("%s: %q, want %q", cron, got, want)
		}
	}
	for every, want := range map[string]string{"30m": "every 30 minutes", "1h": "every hour", "2d": "every 2 days"} {
		if got := EveryWords(every); got != want {
			t.Errorf("%s: %q, want %q", every, got, want)
		}
	}
}
