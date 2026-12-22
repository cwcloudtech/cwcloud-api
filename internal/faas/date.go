package faas

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	clock = regexp.MustCompile(`(?i)(?:^|T|\s)(\d{1,2}):(\d{1,2})(?::(\d{1,2})(?:[.,](\d{1,9}))?)?\s*(AM|PM)?\s*(Z|UTC|GMT|[+-]\d{2}(?::?\d{2})?)?(?:\s|$)`)
	// the year first, or the month first unless it can't be one
	yearFirst = regexp.MustCompile(`^(\d{4})[-/.](\d{1,2})[-/.](\d{1,2})$`)
	yearLast  = regexp.MustCompile(`^(\d{1,2})[-/.](\d{1,2})[-/.](\d{4})$`)
	weekday   = regexp.MustCompile(`(?i)^(mon|tues?|wed(nes)?|thu(rs?)?|fri|sat(ur)?|sun)(day)?\b[\s,]*`)
	named     = []string{"2 Jan 2006", "Jan 2 2006", "2 January 2006", "January 2 2006", "2006 Jan 2", "2006 January 2"}
)

// ExecutionTime reads the date of a scheduled trigger like dateutil, for the usual formats:
// ISO 8601 with or without a time zone, a space instead of the T, slashes, a date alone, the
// name of the month. A date without a time zone is in the one of the scheduler. It's false
// for a text which isn't a date.
func ExecutionTime(v string, now time.Time) (time.Time, bool) {
	s := strings.TrimSpace(v)
	loc, hms, nano := now.Location(), [3]int{}, 0
	m := clock.FindStringSubmatchIndex(s)
	if m != nil {
		get := func(i int) string {
			if m[2*i] < 0 {
				return ""
			}
			return s[m[2*i]:m[2*i+1]]
		}
		for i := range hms {
			hms[i], _ = strconv.Atoi(get(i + 1))
		}
		// a microsecond is the smallest unit
		nano, _ = strconv.Atoi((get(4) + "000000")[:6] + "000")
		if half := strings.ToUpper(get(5)); half != "" {
			if hms[0] < 1 || hms[0] > 12 {
				return time.Time{}, false
			}
			hms[0] %= 12
			if half == "PM" {
				hms[0] += 12
			}
		}
		if zone := strings.ReplaceAll(get(6), ":", ""); zone != "" {
			loc = time.UTC
			if zone[0] == '+' || zone[0] == '-' {
				h, _ := strconv.Atoi(zone[1:3])
				minutes := 0
				if len(zone) > 3 {
					minutes, _ = strconv.Atoi(zone[3:])
				}
				if h > 23 || minutes > 59 {
					return time.Time{}, false
				}
				offset := h*3600 + minutes*60
				if zone[0] == '-' {
					offset = -offset
				}
				loc = time.FixedZone("", offset)
			}
		}
		if hms[0] > 23 || hms[1] > 59 || hms[2] > 59 {
			return time.Time{}, false
		}
		s = strings.TrimSpace(s[:m[0]] + " " + s[m[1]:])
	}
	y, mo, d := now.In(loc).Date()
	if s != "" {
		var ok bool
		if y, mo, d, ok = day(s); !ok {
			return time.Time{}, false
		}
	} else if m == nil {
		return time.Time{}, false
	}
	return time.Date(y, mo, d, hms[0], hms[1], hms[2], nano, loc), true
}

func day(s string) (int, time.Month, int, bool) {
	var y, m, d int
	if f := yearFirst.FindStringSubmatch(s); f != nil {
		y, m, d = number(f[1]), number(f[2]), number(f[3])
	} else if f := yearLast.FindStringSubmatch(s); f != nil {
		if m, d, y = number(f[1]), number(f[2]), number(f[3]); m > 12 {
			m, d = d, m
		}
	} else if t, err := time.Parse("20060102", s); err == nil {
		return t.Year(), t.Month(), t.Day(), true
	} else {
		s = strings.Join(strings.FieldsFunc(weekday.ReplaceAllString(s, ""), func(r rune) bool { return r == ' ' || r == ',' || r == '-' }), " ")
		for _, l := range named {
			if t, err := time.Parse(l, s); err == nil {
				return t.Year(), t.Month(), t.Day(), true
			}
		}
		return 0, 0, 0, false
	}
	// time.Date would accept the 30th of February
	t := time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC)
	return y, time.Month(m), d, y > 0 && t.Month() == time.Month(m) && t.Day() == d
}

func number(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}
