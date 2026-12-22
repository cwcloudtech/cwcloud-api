package jinja

import (
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"cwcloud-api/internal/py"
)

// unset is an argument which wasn't given.
type unset struct{}

// params are the arguments of a builtin, in the order of its signature.
type params []any

func (p params) has(i int) bool { _, no := p[i].(unset); return !no }
func (p params) or(i int, def any) any {
	if p.has(i) {
		return p[i]
	}
	return def
}
func (p params) int(i int, def int64) int64 {
	if p.has(i) {
		return toInt(p[i])
	}
	return def
}
func (p params) bool(i int) bool { return p.has(i) && truth(p[i]) }
func (p params) str(i int, def string) string {
	if !p.has(i) {
		return def
	}
	s, ok := text(p[i])
	if !ok {
		raise(typeError, "expected str instance, %s found", shortType(p[i]))
	}
	return s
}

// bind gives their place to the arguments. The signature is the names, with "!" after
// the required ones.
func bind(name, sig string, args []any, kw *dict) params {
	names := strings.Fields(sig)
	p := make(params, len(names))
	if len(args) > len(names) {
		raise(typeError, "%s() takes at most %d arguments (%d given)", name, len(names), len(args))
	}
	for i, n := range names {
		n, required := strings.CutSuffix(n, "!")
		v, ok := kw.get(n)
		switch {
		case i < len(args):
			if ok {
				raise(typeError, "%s() got multiple values for argument '%s'", name, n)
			}
			p[i] = args[i]
		case ok:
			p[i] = v
		case required:
			raise(typeError, "%s() missing 1 required positional argument: '%s'", name, n)
		default:
			p[i] = unset{}
		}
	}
	for _, e := range kw.o {
		if !slices.Contains(strings.Fields(strings.ReplaceAll(sig, "!", "")), str(e.k)) {
			raise(typeError, "%s() got an unexpected keyword argument %s", name, repr(e.k))
		}
	}
	return p
}

type builtin struct {
	sig  string
	call func(self any, p params) any
}

// method is a method, or a property, of the python type of the value.
func method(self any, name string) (any, bool) {
	var set map[string]builtin
	switch t := self.(type) {
	case string, Markup:
		if name == "format" {
			return &fn{name, func(_ *frame, args []any, kw *dict) any {
				s, _ := text(self)
				return like(self, formatStr(s, args, kw, isMarkup(self)))
			}}, true
		}
		set = strMethods
	case *list:
		set = listMethods
	case *tuple:
		set = tupleMethods
	case *dict:
		if name == "update" {
			return &fn{name, func(_ *frame, args []any, kw *dict) any {
				if len(args) > 0 {
					for _, e := range toDict(args[0]).o {
						t.set(e.k, e.v)
					}
				}
				for _, e := range kw.o {
					t.set(e.k, e.v)
				}
				return nil
			}}, true
		}
		set = dictMethods
	case float64:
		if name == "is_integer" {
			return &fn{name, func(*frame, []any, *dict) any { return t == math.Trunc(t) && !math.IsInf(t, 0) }}, true
		}
	case int64, *big.Int:
		b, _ := integer(t)
		switch name {
		case "bit_length":
			return &fn{name, func(*frame, []any, *dict) any { return int64(b.BitLen()) }}, true
		case "real", "numerator":
			return t, true
		}
	case time.Time:
		switch name {
		case "year":
			return int64(t.Year()), true
		case "month":
			return int64(t.Month()), true
		case "day":
			return int64(t.Day()), true
		case "hour":
			return int64(t.Hour()), true
		case "minute":
			return int64(t.Minute()), true
		case "second":
			return int64(t.Second()), true
		case "microsecond":
			return int64(t.Nanosecond() / 1000), true
		}
		set = timeMethods
	}
	b, ok := set[name]
	if !ok {
		return nil, false
	}
	return &fn{name, func(_ *frame, args []any, kw *dict) any { return b.call(self, bind(name, b.sig, args, kw)) }}, true
}

func toDict(v any) *dict {
	if d, ok := v.(*dict); ok {
		return d
	}
	d := newDict()
	i := 0
	for x := range all(v) {
		kv := collectUnpack(x)
		if len(kv) != 2 {
			raise(valueError, "dictionary update sequence element #%d has length %d; 2 is required", i, len(kv))
		}
		d.set(kv[0], kv[1])
		i++
	}
	return d
}

func index(l []any, v any) int { return slices.IndexFunc(l, func(x any) bool { return equal(x, v) }) }

func listIndex(kind string) builtin {
	return builtin{"value! start stop", func(self any, p params) any {
		l, _ := items(self)
		from := min(max(p.int(1, 0), 0), int64(len(l)))
		i := index(l[from:], p[0])
		if i < 0 {
			raise(valueError, "%s.index(x): x not in %s", kind, kind)
		}
		return int64(i) + from
	}}
}

var listCount = builtin{"value!", func(self any, p params) any {
	l, _ := items(self)
	n := int64(0)
	for _, x := range l {
		if equal(x, p[0]) {
			n++
		}
	}
	return n
}}

var tupleMethods = map[string]builtin{"index": listIndex("tuple"), "count": listCount}

var listMethods = map[string]builtin{
	"index": listIndex("list"), "count": listCount,
	"append": {"object!", func(s any, p params) any { l := s.(*list); l.v = append(l.v, p[0]); return nil }},
	"extend": {"iterable!", func(s any, p params) any { l := s.(*list); l.v = append(l.v, collect(p[0])...); return nil }},
	"insert": {"index! object!", func(s any, p params) any {
		l, i := s.(*list), toInt(p[0])
		if i < 0 {
			i += int64(len(l.v))
		}
		l.v = slices.Insert(l.v, int(min(max(i, 0), int64(len(l.v)))), p[1])
		return nil
	}},
	"pop": {"index", func(s any, p params) any {
		l, i := s.(*list), p.int(0, -1)
		if len(l.v) == 0 {
			raise("IndexError", "pop from empty list")
		}
		if i < 0 {
			i += int64(len(l.v))
		}
		if i < 0 || i >= int64(len(l.v)) {
			raise("IndexError", "pop index out of range")
		}
		v := l.v[i]
		l.v = slices.Delete(l.v, int(i), int(i)+1)
		return v
	}},
	"remove": {"value!", func(s any, p params) any {
		l := s.(*list)
		i := index(l.v, p[0])
		if i < 0 {
			raise(valueError, "list.remove(x): x not in list")
		}
		l.v = slices.Delete(l.v, i, i+1)
		return nil
	}},
	"reverse": {"", func(s any, _ params) any { slices.Reverse(s.(*list).v); return nil }},
	"clear":   {"", func(s any, _ params) any { s.(*list).v = nil; return nil }},
	"copy":    {"", func(s any, _ params) any { return newList(slices.Clone(s.(*list).v)) }},
	"sort": {"key reverse", func(s any, p params) any {
		l := s.(*list)
		l.v = sortValues(l.v, func(v any) any { return v }, p.bool(1))
		return nil
	}},
}

var dictMethods = map[string]builtin{
	"keys":   {"", func(s any, _ params) any { return view{s.(*dict), "keys"} }},
	"values": {"", func(s any, _ params) any { return view{s.(*dict), "values"} }},
	"items":  {"", func(s any, _ params) any { return view{s.(*dict), "items"} }},
	"copy":   {"", func(s any, _ params) any { return s.(*dict).copy() }},
	"clear":  {"", func(s any, _ params) any { *s.(*dict) = *newDict(); return nil }},
	"get": {"key! default", func(s any, p params) any {
		if v, ok := s.(*dict).get(p[0]); ok {
			return v
		}
		return p.or(1, nil)
	}},
	"setdefault": {"key! default", func(s any, p params) any {
		d := s.(*dict)
		if v, ok := d.get(p[0]); ok {
			return v
		}
		d.set(p[0], p.or(1, nil))
		return p.or(1, nil)
	}},
	"pop": {"key! default", func(s any, p params) any {
		d := s.(*dict)
		v, ok := d.get(p[0])
		if !ok {
			if !p.has(1) {
				raise("KeyError", "%s", repr(p[0]))
			}
			return p[1]
		}
		d.del(p[0])
		return v
	}},
	"popitem": {"", func(s any, _ params) any {
		d := s.(*dict)
		if len(d.o) == 0 {
			raise("KeyError", "'popitem(): dictionary is empty'")
		}
		e := d.o[len(d.o)-1]
		d.del(e.k)
		return &tuple{v: []any{e.k, e.v}}
	}},
}

var timeMethods = map[string]builtin{
	"isoformat": {"sep", func(s any, p params) any {
		return strings.Replace(py.ISO(s.(time.Time)), "T", p.str(0, "T"), 1)
	}},
	"timestamp": {"", func(s any, _ params) any { return float64(s.(time.Time).UnixMicro()) / 1e6 }},
	"strftime":  {"format!", func(s any, p params) any { return strftime(s.(time.Time), p.str(0, "")) }},
	"date":      {"", func(s any, _ params) any { return s.(time.Time).Format(time.DateOnly) }},
	"weekday":   {"", func(s any, _ params) any { return int64(s.(time.Time).Weekday()+6) % 7 }},
}

func strftime(t time.Time, f string) string {
	layouts := map[byte]string{'Y': "2006", 'm': "01", 'd': "02", 'H': "15", 'M': "04", 'S': "05", 'y': "06", 'B': "January", 'b': "Jan",
		'A': "Monday", 'a': "Mon", 'I': "03", 'p': "PM", 'j': "002", 'F': "2006-01-02", 'T': "15:04:05", 'z': "-0700", 'Z': "MST"}
	var b strings.Builder
	for i := 0; i < len(f); i++ {
		if f[i] != '%' || i+1 == len(f) {
			b.WriteByte(f[i])
			continue
		}
		i++
		if l, ok := layouts[f[i]]; ok {
			b.WriteString(t.Format(l))
		} else if f[i] == 'f' {
			b.WriteString(pad(strconv.Itoa(t.Nanosecond()/1000), '0', '>', 6))
		} else if f[i] == '%' {
			b.WriteByte('%')
		} else {
			b.WriteString(f[i-1 : i+1])
		}
	}
	return b.String()
}

// every is a predicate of a string: true for all its characters, one at least.
func every(ok func(rune) bool) builtin {
	return builtin{"", func(s any, _ params) any {
		t, _ := text(s)
		return t != "" && strings.IndexFunc(t, func(r rune) bool { return !ok(r) }) < 0
	}}
}

func isUpper(r rune) bool { return unicode.IsUpper(r) || unicode.IsTitle(r) }

func allLower(s string) bool {
	return strings.IndexFunc(s, unicode.IsLower) >= 0 && strings.IndexFunc(s, isUpper) < 0
}

func allUpper(s string) bool {
	return strings.IndexFunc(s, unicode.IsUpper) >= 0 && strings.IndexFunc(s, func(r rune) bool { return unicode.IsLower(r) || unicode.IsTitle(r) }) < 0
}

var specialUpper = strings.NewReplacer("ß", "SS", "ŉ", "ʼN", "ﬁ", "FI", "ﬂ", "FL", "ﬀ", "FF")

func upper(s string) string { return strings.ToUpper(specialUpper.Replace(s)) }

func capitalize(s string) string {
	if s == "" {
		return s
	}
	r, n := utf8.DecodeRuneInString(s)
	first := string(unicode.ToTitle(r))
	if r == 'ß' {
		first = "Ss"
	}
	return first + strings.ToLower(s[n:])
}

func title(s string) string {
	var b strings.Builder
	prev := false
	for _, r := range s {
		cased := unicode.IsLower(r) || isUpper(r)
		if cased && !prev {
			b.WriteString(capitalize(string(r)))
		} else {
			b.WriteRune(unicode.ToLower(r))
		}
		prev = cased
	}
	return b.String()
}

func pad(s string, fill rune, align rune, width int64) string {
	n := width - int64(utf8.RuneCountInString(s))
	if n <= 0 {
		return s
	}
	if n > maxSize {
		raise("MemoryError", "")
	}
	f := func(n int64) string { return strings.Repeat(string(fill), int(n)) }
	switch align {
	case '<':
		return s + f(n)
	case '>':
		return f(n) + s
	}
	return f(n/2) + s + f(n-n/2)
}

// center puts the odd space like str.center(), not like the format specification.
func center(s string, fill rune, width int64) string {
	n := width - int64(utf8.RuneCountInString(s))
	if n <= 0 {
		return s
	}
	left := n/2 + (n & width & 1)
	return pad(pad(s, fill, '>', width-n+left), fill, '<', width)
}

func strip(s any, p params, left, right bool) any {
	t, _ := text(s)
	is := isSpace
	if p.or(0, nil) != nil {
		chars := p.str(0, "")
		is = func(r rune) bool { return strings.ContainsRune(chars, r) }
	}
	if left {
		t = strings.TrimLeftFunc(t, is)
	}
	if right {
		t = strings.TrimRightFunc(t, is)
	}
	return like(s, t)
}

func splitLines(s string, keep bool) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		if strings.ContainsRune("\n\r\v\f\x1c\x1d\x1e\u0085\u2028\u2029", r) {
			if r == '\r' && i+1 < len(s) && s[i+1] == '\n' {
				n = 2
			}
			end := i
			if keep {
				end += n
			}
			out = append(out, s[start:end])
			start = i + n
		}
		i += n
	}
	if start < len(s) {
		out = append(out, s[start:])
	}
	return out
}

func split(s any, p params, right bool) any {
	t, _ := text(s)
	n := p.int(1, -1)
	var parts []string
	if p.or(0, nil) != nil {
		sep := p.str(0, "")
		if sep == "" {
			raise(valueError, "empty separator")
		}
		if n < 0 {
			parts = strings.Split(t, sep)
		} else if !right {
			parts = strings.SplitN(t, sep, int(min(n, math.MaxInt32))+1)
		} else {
			for ; n > 0; n-- {
				i := strings.LastIndex(t, sep)
				if i < 0 {
					break
				}
				parts = append(parts, t[i+len(sep):])
				t = t[:i]
			}
			parts = append(parts, t)
			slices.Reverse(parts)
		}
	} else if n < 0 {
		parts = strings.FieldsFunc(t, isSpace)
	} else if !right {
		for t = strings.TrimLeftFunc(t, isSpace); t != ""; n-- {
			i := strings.IndexFunc(t, isSpace)
			if n == 0 || i < 0 {
				parts = append(parts, t)
				break
			}
			parts = append(parts, t[:i])
			t = strings.TrimLeftFunc(t[i:], isSpace)
		}
	} else {
		for t = strings.TrimRightFunc(t, isSpace); t != ""; n-- {
			i := strings.LastIndexFunc(t, isSpace)
			if n == 0 || i < 0 {
				parts = append(parts, t)
				break
			}
			_, w := utf8.DecodeRuneInString(t[i:])
			parts = append(parts, t[i+w:])
			t = strings.TrimRightFunc(t[:i], isSpace)
		}
		slices.Reverse(parts)
	}
	return strList(s, parts)
}

func strList(s any, parts []string) *list {
	l := make([]any, len(parts))
	for i, x := range parts {
		l[i] = like(s, x)
	}
	return newList(l)
}

func partition(s any, sep string, i int, last bool) any {
	t, _ := text(s)
	if sep == "" {
		raise(valueError, "empty separator")
	}
	a, b, c := t, "", ""
	if i >= 0 {
		a, b, c = t[:i], sep, t[i+len(sep):]
	} else if last {
		a, c = "", t
	}
	return &tuple{v: []any{like(s, a), like(s, b), like(s, c)}}
}

// part is the characters start to end, the arguments 1 and 2.
func part(s any, p params) string {
	v, _ := slice(s, [3]any{p.or(1, nil), p.or(2, nil), nil})
	t, _ := text(v)
	return t
}

func find(last, must bool) builtin {
	return builtin{"sub! start end", func(s any, p params) any {
		t := part(s, p)
		i := strings.Index(t, p.str(0, ""))
		if last {
			i = strings.LastIndex(t, p.str(0, ""))
		}
		if i < 0 {
			if must {
				raise(valueError, "substring not found")
			}
			return int64(-1)
		}
		from := int64(0)
		if p.or(1, nil) != nil {
			from = toInt(p[1])
		}
		if from < 0 {
			from = max(from+mustLen(s), 0)
		}
		return from + int64(utf8.RuneCountInString(t[:i]))
	}}
}

func affix(name string, test func(s, x string) bool) builtin {
	return builtin{"prefix! start end", func(s any, p params) any {
		t := part(s, p)
		if l, ok := p[0].(*tuple); ok {
			return slices.ContainsFunc(l.v, func(x any) bool { y, ok := text(x); return ok && test(t, y) })
		}
		x, ok := text(p[0])
		if !ok {
			raise(typeError, "%s first arg must be str or a tuple of str, not %s", name, shortType(p[0]))
		}
		return test(t, x)
	}}
}

func mapped(f func(string) string) builtin {
	return builtin{"", func(s any, _ params) any { t, _ := text(s); return like(s, f(t)) }}
}

func predicate(f func(string) bool) builtin {
	return builtin{"", func(s any, _ params) any { t, _ := text(s); return f(t) }}
}

func justify(align rune) builtin {
	return builtin{"width! fillchar", func(s any, p params) any {
		t, _ := text(s)
		c := p.str(1, " ")
		if utf8.RuneCountInString(c) != 1 {
			raise(typeError, "The fill character must be exactly one character long")
		}
		fill, _ := utf8.DecodeRuneInString(c)
		if align == '^' {
			return like(s, center(t, fill, toInt(p[0])))
		}
		return like(s, pad(t, fill, rune(align), toInt(p[0])))
	}}
}

func replace(s, old, repl string, count int64) string {
	if count < 0 || count > math.MaxInt32 {
		count = -1
	}
	return strings.Replace(s, old, repl, int(count))
}

var strMethods = map[string]builtin{
	"upper":    mapped(upper),
	"lower":    mapped(strings.ToLower),
	"casefold": mapped(func(s string) string { return strings.ReplaceAll(strings.ToLower(s), "ß", "ss") }),
	"title":    mapped(title), "capitalize": mapped(capitalize),
	"swapcase": mapped(func(s string) string {
		return strings.Map(func(r rune) rune {
			if unicode.IsUpper(r) {
				return unicode.ToLower(r)
			}
			return unicode.ToUpper(r)
		}, s)
	}),
	"strip":  {"chars", func(s any, p params) any { return strip(s, p, true, true) }},
	"lstrip": {"chars", func(s any, p params) any { return strip(s, p, true, false) }},
	"rstrip": {"chars", func(s any, p params) any { return strip(s, p, false, true) }},
	"split":  {"sep maxsplit", func(s any, p params) any { return split(s, p, false) }},
	"rsplit": {"sep maxsplit", func(s any, p params) any { return split(s, p, true) }},
	"splitlines": {"keepends", func(s any, p params) any {
		t, _ := text(s)
		return strList(s, splitLines(t, p.bool(0)))
	}},
	"partition": {"sep!", func(s any, p params) any {
		t, _ := text(s)
		return partition(s, p.str(0, ""), strings.Index(t, p.str(0, "")), false)
	}},
	"rpartition": {"sep!", func(s any, p params) any {
		t, _ := text(s)
		return partition(s, p.str(0, ""), strings.LastIndex(t, p.str(0, "")), true)
	}},
	"replace": {"old! new! count", func(s any, p params) any {
		t, _ := text(s)
		repl := p.str(1, "")
		if isMarkup(s) {
			repl = string(escape(p[1]))
		}
		return like(s, replace(t, p.str(0, ""), repl, p.int(2, -1)))
	}},
	"join": {"iterable!", func(s any, p params) any {
		t, _ := text(s)
		return like(s, strings.Join(joinable(p[0], isMarkup(s)), t))
	}},
	"startswith": affix("startswith", strings.HasPrefix), "endswith": affix("endswith", strings.HasSuffix),
	"removeprefix": {"prefix!", func(s any, p params) any {
		t, _ := text(s)
		return like(s, strings.TrimPrefix(t, p.str(0, "")))
	}},
	"removesuffix": {"suffix!", func(s any, p params) any {
		t, _ := text(s)
		return like(s, strings.TrimSuffix(t, p.str(0, "")))
	}},
	"find": find(false, false), "rfind": find(true, false), "index": find(false, true), "rindex": find(true, true),
	"count":  {"sub! start end", func(s any, p params) any { return int64(strings.Count(part(s, p), p.str(0, ""))) }},
	"center": justify('^'), "ljust": justify('<'), "rjust": justify('>'),
	"zfill": {"width!", func(s any, p params) any {
		t, _ := text(s)
		sign := ""
		if t != "" && (t[0] == '-' || t[0] == '+') {
			sign, t = t[:1], t[1:]
		}
		return like(s, sign+pad(t, '0', '>', toInt(p[0])-int64(len(sign))))
	}},
	"expandtabs": {"tabsize", func(s any, p params) any {
		t, _ := text(s)
		size, col := p.int(0, 8), int64(0)
		var b strings.Builder
		for _, r := range t {
			switch {
			case r == '\t' && size > 0:
				n := size - col%size
				b.WriteString(pad("", ' ', '<', n))
				col += n
			case r == '\t':
			default:
				if col++; r == '\n' || r == '\r' {
					col = 0
				}
				b.WriteRune(r)
			}
		}
		return like(s, b.String())
	}},
	"isdigit":   every(func(r rune) bool { return unicode.IsDigit(r) || strings.ContainsRune("²³¹", r) }),
	"isdecimal": every(unicode.IsDigit), "isnumeric": every(unicode.IsNumber), "isalpha": every(unicode.IsLetter),
	"isalnum": every(func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }), "isspace": every(isSpace),
	"islower": predicate(allLower), "isupper": predicate(allUpper),
	"istitle": predicate(func(s string) bool { return title(s) == s && strings.IndexFunc(s, isUpper) >= 0 }),
	"isascii": predicate(func(s string) bool { return strings.IndexFunc(s, func(r rune) bool { return r > 127 }) < 0 }),
	"isidentifier": predicate(func(s string) bool {
		r, _ := utf8.DecodeRuneInString(s)
		return s != "" && !unicode.IsNumber(r) && strings.IndexFunc(s, func(r rune) bool {
			return r != '_' && !unicode.IsLetter(r) && !unicode.IsNumber(r)
		}) < 0
	}),
}

// joinable is the strings of str.join().
func joinable(v any, markup bool) []string {
	var out []string
	for x := range all(v) {
		if markup {
			x = escape(x)
		}
		s, ok := text(x)
		if !ok {
			raise(typeError, "sequence item %d: expected str instance, %s found", len(out), shortType(x))
		}
		out = append(out, s)
	}
	return out
}
