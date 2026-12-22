package web

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"cwcloud-api/internal/py"
)

// The uuid, date-time and email formats, with the messages the clients know.

var groups = [5]int{8, 4, 4, 4, 12}

// parseUUID returns the canonical form, or the reason why it isn't an UUID.
func parseUUID(in string) (id, reason string) {
	s := in
	if l := strings.ToLower(s); strings.HasPrefix(l, "urn:uuid:") {
		s = s[len("urn:uuid:"):]
	} else if len(s) == 38 && s[0] == '{' && s[37] == '}' {
		s = s[1:37]
	}
	for i, r := range s {
		if r != '-' && !strings.ContainsRune("0123456789abcdefABCDEF", r) {
			return "", fmt.Sprintf("invalid character: found `%c` at %d", r, i)
		}
	}
	parts := strings.Split(strings.ToLower(s), "-")
	if len(parts) == 1 && len(s) != 32 {
		if len(s) == 36 {
			return "", "invalid group count: expected 5, found 1"
		}
		return "", fmt.Sprintf("invalid length: found %d", len(s))
	}
	if len(parts) == 1 {
		return s8(parts[0]), ""
	}
	if len(parts) != 5 {
		return "", fmt.Sprintf("invalid group count: expected 5, found %d", len(parts))
	}
	for i, p := range parts {
		if len(p) != groups[i] {
			return "", fmt.Sprintf("invalid group length in group %d: expected %d, found %d", i, groups[i], len(p))
		}
	}
	return strings.Join(parts, "-"), ""
}

func s8(h string) string {
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

func (v *validator) uuid(in string, loc []any) any {
	id, reason := parseUUID(in)
	if reason != "" {
		v.add(loc, "uuid_parsing", "Input should be a valid UUID, "+reason, in, py.KV{K: "error", V: reason})
		return in
	}
	return id
}

// DateTime is a parsed date-time: without zone (Naive), it's a local one.
type DateTime struct {
	time.Time
	Naive bool
}

// ISO is the ISO 8601 form, with the offset of an aware one.
func (d DateTime) ISO() string {
	if d.Naive {
		return py.ISO(d.Time)
	}
	return py.ISO(d.Time) + d.Format("-07:00")
}

var clock = regexp.MustCompile(`^(\d\d):(\d\d)(?::(\d\d)(?:[.,](\d{1,9}))?)?(?:([zZ])|([+-])(\d\d):?(\d\d))?$`)

// ParseDateTime reads an ISO 8601 date and time, a date alone, or an epoch (in
// seconds, or in milliseconds for the big ones).
func ParseDateTime(in any) (DateTime, string) {
	s, ok := in.(string)
	if !ok {
		f, _ := py.ToFloat(in)
		return epoch(f), ""
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil && strings.Trim(s, "0123456789.-") == "" {
		return epoch(f), ""
	}
	fail := func(m string) (DateTime, string) { return DateTime{}, m }
	if len(s) < 10 {
		return fail("input is too short")
	}
	num := func(from, to int) (int, bool) {
		n := 0
		for _, c := range []byte(s[from:to]) {
			if c < '0' || c > '9' {
				return 0, false
			}
			n = n*10 + int(c-'0')
		}
		return n, true
	}
	y, ok := num(0, 4)
	if !ok {
		return fail("invalid character in year")
	}
	if s[4] != '-' {
		return fail("invalid date separator, expected `-`")
	}
	m, ok := num(5, 7)
	if !ok {
		return fail("invalid character in month")
	}
	if s[7] != '-' {
		return fail("invalid date separator, expected `-`")
	}
	d, ok := num(8, 10)
	if !ok {
		return fail("invalid character in day")
	}
	if m < 1 || m > 12 {
		return fail("month value is outside expected range of 1-12")
	}
	if d < 1 || d > time.Date(y, time.Month(m)+1, 0, 0, 0, 0, 0, time.UTC).Day() {
		return fail("day value is outside expected range")
	}
	day := DateTime{Time: time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.Local), Naive: true}
	if len(s) == 10 {
		return day, ""
	}
	const extra = "unexpected extra characters at the end of the input"
	c := clock.FindStringSubmatch(s[11:])
	if !strings.ContainsRune("tT _", rune(s[10])) || c == nil {
		return fail(extra)
	}
	n := func(i int) int { x, _ := strconv.Atoi(c[i]); return x }
	if n(1) > 23 || n(2) > 59 || n(3) > 59 || n(7) > 23 || n(8) > 59 {
		return fail(extra)
	}
	// up to the microsecond
	micros, _ := strconv.Atoi((c[4] + "000000")[:6])
	loc := time.Local
	if c[5] != "" || c[6] != "" {
		day.Naive = false
		offset := n(7)*3600 + n(8)*60
		if c[6] == "-" {
			offset = -offset
		}
		loc = time.FixedZone("", offset)
	}
	day.Time = time.Date(y, time.Month(m), d, n(1), n(2), n(3), micros*1000, loc)
	return day, ""
}

func epoch(f float64) DateTime {
	if math.Abs(f) > 2e10 {
		f /= 1000
	}
	return DateTime{Time: time.UnixMicro(int64(math.Round(f * 1e6))).UTC()}
}

func (v *validator) dateTime(in any, loc []any) any {
	switch in.(type) {
	case string, int64, float64:
	default:
		v.add(loc, "datetime_type", "Input should be a valid datetime", in)
		return in
	}
	d, reason := ParseDateTime(in)
	if reason != "" {
		v.add(loc, "datetime_from_date_parsing", "Input should be a valid datetime or date, "+reason, in, py.KV{K: "error", V: reason})
		return in
	}
	return d.ISO()
}

var specialUse = regexp.MustCompile(`(^|\.)(arpa|invalid|local|localhost|onion|test)$`)
var displayName = regexp.MustCompile(`^\s*[^<>]*?<([^<>\s]+)>\s*$`)

func invalidChars(s, allowed string) string {
	seen := map[rune]bool{}
	for _, r := range s {
		if !strings.ContainsRune(allowed, r) && !unicode.IsLetter(r) && !unicode.IsDigit(r) && !(r >= 0x80 && unicode.IsMark(r)) {
			seen[r] = true
		}
	}
	l := make([]rune, 0, len(seen))
	for r := range seen {
		l = append(l, r)
	}
	names := make([]string, len(l))
	for i, r := range l {
		names[i] = "'" + string(r) + "'"
		if r == ' ' {
			names[i] = "SPACE"
		}
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

func characters(n int) string {
	if n == 1 {
		return "1 character too many"
	}
	return strconv.Itoa(n) + " characters too many"
}

func edges(s, first, last string) string {
	switch {
	case strings.HasPrefix(s, "."):
		return "An email address cannot " + first + "."
	case strings.HasSuffix(s, "."):
		return "An email address cannot " + last + "."
	case strings.Contains(s, ".."):
		return "An email address cannot have two periods in a row."
	}
	return ""
}

// parseEmail returns the normalized address, or the reason why it isn't valid.
func parseEmail(in string) (address, reason string) {
	s := strings.TrimSpace(in)
	if m := displayName.FindStringSubmatch(s); m != nil {
		s = m[1]
	}
	local, domain, ok := strings.Cut(s, "@")
	switch {
	case !ok:
		return "", "An email address must have an @-sign."
	case strings.HasPrefix(s, `"`):
		return "", "Quoting the part before the @-sign is not allowed here."
	case local == "":
		return "", "There must be something before the @-sign."
	}
	if bad := invalidChars(local, "!#$%&'*+/=?^_`{|}~-."); bad != "" {
		return "", "The email address contains invalid characters before the @-sign: " + bad + "."
	}
	if r := edges(local, "start with a period", "have a period immediately before the @-sign"); r != "" {
		return "", r
	}
	if domain == "" {
		return "", "There must be something after the @-sign."
	}
	if strings.HasPrefix(domain, "[") && strings.HasSuffix(domain, "]") {
		return "", "A bracketed IP address after the @-sign is not allowed here."
	}
	if bad := invalidChars(domain, "-."); bad != "" {
		return "", "The part after the @-sign contains invalid characters: " + bad + "."
	}
	if r := edges(domain, "have a period immediately after the @-sign", "end with a period"); r != "" {
		return "", r
	}
	switch {
	case strings.HasPrefix(domain, "-"):
		return "", "An email address cannot have a hyphen immediately after the @-sign."
	case strings.HasSuffix(domain, "-"):
		return "", "An email address cannot end with a hyphen."
	case strings.Contains(domain, ".-"), strings.Contains(domain, "-."):
		return "", "An email address cannot have a period and a hyphen next to each other."
	}
	for _, label := range strings.Split(domain, ".") {
		if n := len(label) - 63; n > 0 && utf8.RuneCountInString(label) == len(label) {
			return "", "After the @-sign, periods cannot be separated by so many characters (" + characters(n) + ")."
		}
	}
	domain = strings.ToLower(domain)
	if specialUse.MatchString(domain) && strings.Contains(domain, ".") {
		return "", "The part after the @-sign is a special-use or reserved name that cannot be used with email."
	}
	dot := strings.LastIndex(domain, ".")
	if dot < 0 {
		return "", "The part after the @-sign is not valid. It should have a period."
	}
	if last := domain[dot+1:]; strings.ContainsAny(last, "0123456789") && !strings.HasPrefix(last, "xn--") {
		return "", "The part after the @-sign is not valid. It is not within a valid top-level domain."
	}
	address = local + "@" + domain
	if n := len(address) - 254; n > 0 {
		return "", "The email address is too long (" + characters(n) + ")."
	}
	return address, ""
}

func (v *validator) email(in string, loc []any) any {
	address, reason := parseEmail(in)
	if reason != "" {
		v.add(loc, "value_error", "value is not a valid email address: "+reason, in, py.KV{K: "reason", V: reason})
		return in
	}
	return address
}
