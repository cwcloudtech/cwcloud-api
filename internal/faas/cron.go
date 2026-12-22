package faas

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Two readings of a cron expression coexist, and both are part of the contract: the
// API accepts what croniter accepts (ValidCron), while the scheduler runs it like
// apscheduler (ParseCron), where the day of week 0 is the Monday.

var (
	cronRanges  = [7][2]int{{0, 59}, {0, 23}, {1, 31}, {1, 12}, {0, 6}, {0, 59}, {1970, 2099}}
	cronAliases = map[string]string{
		"@midnight": "0 0 * * *", "@hourly": "0 * * * *", "@daily": "0 0 * * *", "@weekly": "0 0 * * 0",
		"@monthly": "0 0 1 * *", "@yearly": "0 0 1 1 *", "@annually": "0 0 1 1 *",
	}
	months   = []string{"jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"}
	weekdays = []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}

	cronStep      = regexp.MustCompile(`^([^-]+)-([^-/]+)(/(\d+))?$`)
	cronStart     = regexp.MustCompile(`^(.+)/(.+)$`)
	cronDigits    = regexp.MustCompile(`^\d+$`)
	cronNth       = regexp.MustCompile(`^(?:(\w+(?:-\w+)?)#|l)(\d+)$`)
	cronNearest   = regexp.MustCompile(`^(?:(\d+)w|w(\d+))$`)
	cronRandom    = regexp.MustCompile(`^r(?:\((\d+)-(\d+)\))?(?:/(\d+))?$`)
	errCron       = errors.New("Invalid crontab expression")
	cronDayField  = 2
	cronMonthF    = 3
	cronDowField  = 4
	cronYearField = 6
)

// ValidCron tells whether the expression is accepted by the API: 5 to 7 fields
// (seconds and year at the end), the names, "L", "W", "#" and the @aliases.
func ValidCron(expr string) bool {
	expr = strings.ToLower(expr)
	if a, ok := cronAliases[expr]; ok {
		expr = a
	}
	fields := strings.FieldsFunc(expr, func(r rune) bool { return strings.ContainsRune(" \t\n\r\f\v", r) })
	if len(fields) < 5 || len(fields) > 7 {
		return false
	}
	for i, f := range fields {
		if !validCronField(i, f) {
			return false
		}
	}
	return true
}

func validCronField(i int, f string) bool {
	if m := cronRandom.FindStringSubmatch(f); m != nil {
		return validRandom(i, m)
	}
	if strings.Contains(f, "?") {
		return f == "?" && (i == cronDayField || i == cronDowField)
	}
	parts := strings.Split(f, ",")
	// the literal days of the week, and those of a "#" or an "l"
	literals, nth := map[int]bool{}, map[int]bool{}
	star := false
	for _, e := range parts {
		if e == "*" {
			star = true
			continue
		}
		special := false
		if i == cronDowField {
			if m := cronNth.FindStringSubmatch(e); m != nil {
				special = true
				if m[1] == "" {
					e = m[2]
				} else {
					if n, err := strconv.Atoi(m[2]); err != nil || n < 1 || n > 5 {
						return false
					}
					e = m[1]
				}
			}
		}
		if i == cronDayField {
			if m := cronNearest.FindStringSubmatch(e); m != nil {
				n, err := strconv.Atoi(m[1] + m[2])
				if err != nil || n < 1 || n > 31 || len(parts) > 1 {
					return false
				}
				continue
			}
		}
		values, ok := cronValues(i, e)
		if !ok {
			return false
		}
		for _, v := range values {
			if special {
				nth[v] = true
			} else {
				literals[v] = true
			}
		}
	}
	if len(nth) == 0 || len(literals) == 0 {
		return true
	}
	// "5,6#3": a literal day can't be mixed with the nth ones, unless they are the whole week
	for v := range nth {
		literals[v] = true
	}
	return len(literals) == 7 && !star
}

// cronValues expands an entry of a field.
func cronValues(i int, e string) ([]int, bool) {
	lo, hi := cronRanges[i][0], cronRanges[i][1]
	number := func(s string) (int, bool) {
		if !cronDigits.MatchString(s) {
			switch i {
			case cronMonthF:
				n := slices.Index(months, s)
				return n + 1, n >= 0
			case cronDowField:
				n := slices.Index(weekdays, s)
				return (n + 1) % 7, n >= 0
			}
			return 0, false
		}
		n, err := strconv.Atoi(s)
		if i == cronDowField && n == 7 {
			n = 0
		}
		return n, err == nil && n >= lo && n <= hi
	}
	if e == "l" && i == cronDayField {
		return []int{31}, true
	}
	t := e
	if strings.HasPrefix(e, "*/") {
		t = fmt.Sprintf("%d-%d%s", lo, hi, e[1:])
	}
	m, open := cronStep.FindStringSubmatch(t), false
	if m == nil {
		m, open = cronStep.FindStringSubmatch(cronStart.ReplaceAllString(e, fmt.Sprintf("${1}-%d/${2}", hi))), true
	}
	if m == nil {
		n, ok := number(e)
		return []int{n}, ok
	}
	if m[2] == "l" && i == cronDayField {
		m[2], open = "31", true
	}
	a, ok := number(m[1])
	b, ok2 := number(m[2])
	step := 1
	if m[4] != "" {
		n, err := strconv.Atoi(m[4])
		if err != nil || n == 0 {
			return nil, false
		}
		step = n
	}
	if !ok || !ok2 || a > b && i == cronYearField {
		return nil, false
	}
	switch {
	case a == b && open:
		return []int{a}, true
	case a == b && i != cronYearField:
		a, b = lo, hi
	case a > b:
		b += hi - lo + 1
	}
	out := []int{}
	for v := a; v <= b; v += step {
		n := v
		if n > hi {
			n -= hi - lo + 1
		}
		out = append(out, n)
	}
	return out, true
}

func validRandom(i int, m []string) bool {
	if m[1] != "" {
		a, err := strconv.Atoi(m[1])
		b, err2 := strconv.Atoi(m[2])
		if err != nil || err2 != nil || a >= b || a < cronRanges[i][0] {
			return false
		}
		if b > cronRanges[i][1] && !(i == cronDowField && b == 7) {
			return false
		}
	}
	if m[3] != "" {
		n, err := strconv.Atoi(m[3])
		return err == nil && n > 0
	}
	return true
}

// Cron is a parsed expression, in the local time zone.
type Cron struct {
	minute, hour, day, month, dow map[int]bool
	lastDay                       bool
}

var (
	runAll   = regexp.MustCompile(`^\*(?:/(\d+))?$`)
	runRange = regexp.MustCompile(`^(\d+)(?:-(\d+))?(?:/(\d+))?$`)
	runNames = regexp.MustCompile(`(?i)^([a-z]+)(?:-([a-z]+))?`)
)

// ParseCron reads the five fields of an expression for the scheduler.
func ParseCron(expr string) (*Cron, error) {
	f := strings.Fields(expr)
	if len(f) != 5 || !ValidCron(expr) {
		return nil, errCron
	}
	c := &Cron{}
	for i, p := range []struct {
		dst    *map[int]bool
		lo, hi int
		names  []string
	}{{&c.minute, 0, 59, nil}, {&c.hour, 0, 23, nil}, {&c.day, 1, 31, nil}, {&c.month, 1, 12, months}, {&c.dow, 0, 6, weekdays}} {
		*p.dst = map[int]bool{}
		for _, e := range strings.Split(f[i], ",") {
			if i == 2 && strings.HasPrefix(strings.ToLower(e), "last") {
				c.lastDay = true
				continue
			}
			a, b, step, err := runnable(e, p.lo, p.hi, p.names)
			if err != nil {
				return nil, err
			}
			for v := a; v <= b; v += step {
				(*p.dst)[v] = true
			}
		}
	}
	return c, nil
}

// runnable is the first value, the last one and the step of an entry.
func runnable(e string, lo, hi int, names []string) (a, b, step int, err error) {
	bad := fmt.Errorf("Unrecognized expression %q", e)
	stepArg := ""
	a, b = lo, hi
	if m := runAll.FindStringSubmatch(e); m != nil {
		stepArg = m[1]
	} else if m := runRange.FindStringSubmatch(e); m != nil {
		stepArg = m[3]
		if a, err = strconv.Atoi(m[1]); err != nil {
			return 0, 0, 0, bad
		}
		switch {
		case m[2] != "":
			if b, err = strconv.Atoi(m[2]); err != nil {
				return 0, 0, 0, bad
			}
		case stepArg == "":
			b = a
		}
	} else if m := runNames.FindStringSubmatch(e); m != nil && names != nil {
		if a = slices.Index(names, strings.ToLower(m[1])); a < 0 {
			return 0, 0, 0, bad
		}
		a += lo
		b = a
		if m[2] != "" {
			if b = slices.Index(names, strings.ToLower(m[2])); b < 0 {
				return 0, 0, 0, bad
			}
			b += lo
		}
	} else {
		return 0, 0, 0, bad
	}
	step = 1
	if stepArg != "" {
		if step, err = strconv.Atoi(stepArg); err != nil || step == 0 || step > b-a {
			return 0, 0, 0, bad
		}
	}
	if a > b || a < lo || b > hi {
		return 0, 0, 0, bad
	}
	return a, b, step, nil
}

// Next is the first time after t which matches, the zero time when there's none.
func (c *Cron) Next(t time.Time) time.Time {
	loc := t.Location()
	start := t.Truncate(time.Minute).Add(time.Minute)
	y, m, d := start.Date()
	// the longest gap is the one of a 29th of February on a given weekday
	for i := range 366 * 41 {
		day := time.Date(y, m, d+i, 12, 0, 0, 0, loc)
		if !c.month[int(day.Month())] || !c.dow[(int(day.Weekday())+6)%7] {
			continue
		}
		if !c.day[day.Day()] && !(c.lastDay && day.AddDate(0, 0, 1).Day() == 1) {
			continue
		}
		for h := range 24 {
			if !c.hour[h] {
				continue
			}
			for mn := range 60 {
				if !c.minute[mn] {
					continue
				}
				next := time.Date(day.Year(), day.Month(), day.Day(), h, mn, 0, 0, loc)
				if !next.Before(start) {
					return next
				}
			}
		}
	}
	return time.Time{}
}
