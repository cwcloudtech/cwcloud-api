package jinja

import (
	"math"
	"math/big"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"cwcloud-api/internal/util"
)

// filter has the signature of its python function, without the value.
type filter struct {
	sig  string
	call func(f *frame, v any, p params) any
}

// rawFilter binds its arguments itself.
type rawFilter func(f *frame, v any, args []any, kw *dict) any

var (
	filters map[string]any
	tests   map[string]*filter
	globals map[string]any
)

func callFilter(f *frame, name string, v any, args []any, kw *dict) any {
	if own := f.o.Filters[name]; own != nil {
		return goFunc(name, own).call(f, append([]any{v}, args...), kw)
	}
	switch t := filters[name].(type) {
	case *filter:
		return t.call(f, v, bind(name, t.sig, args, kw))
	case rawFilter:
		return t(f, v, args, kw)
	}
	raise("TemplateRuntimeError", "No filter named %s found.", repr(name))
	return nil
}

func callTest(f *frame, name string, v any, args []any, kw *dict) bool {
	t := tests[name]
	if t == nil {
		raise("TemplateRuntimeError", "No test named %s found.", repr(name))
	}
	return truth(t.call(f, v, bind(name, t.sig, args, kw)))
}

func soft(v any) any {
	if _, ok := text(v); ok {
		return v
	}
	return str(v)
}

func ignoreCase(v any) any {
	if s, ok := text(v); ok {
		return strings.ToLower(s)
	}
	return v
}

func attrPath(a any) []any {
	if a == nil {
		return nil
	}
	s, ok := text(a)
	if !ok {
		return []any{a}
	}
	var out []any
	for _, x := range strings.Split(s, ".") {
		if n, err := strconv.ParseInt(x, 10, 64); err == nil && x[0] != '-' && x[0] != '+' {
			out = append(out, n)
		} else {
			out = append(out, x)
		}
	}
	return out
}

// getter reads an attribute like "a.b.0" of an item.
func getter(f *frame, attribute any, fold bool, def any) func(any) any {
	path := attrPath(attribute)
	return func(v any) any {
		for _, x := range path {
			v = f.item(v, x)
			if _, ok := v.(*undef); ok && def != nil {
				v = def
			}
		}
		if fold {
			v = ignoreCase(v)
		}
		return v
	}
}

func gen(name string, v []any) *generator { return &generator{v: v, name: name} }

// selection builds select, reject, selectattr and rejectattr.
func selection(attr, keep bool) rawFilter {
	return func(f *frame, v any, args []any, kw *dict) any {
		out := gen("select_or_reject", nil)
		if !truth(v) {
			return out
		}
		get := func(x any) any { return x }
		if attr {
			if len(args) == 0 {
				raise("FilterArgumentError", "Missing parameter for attribute name")
			}
			get = getter(f, args[0], false, nil)
			args = args[1:]
		}
		for x := range all(v) {
			ok := false
			if y := get(x); len(args) > 0 {
				ok = callTest(f, str(args[0]), y, args[1:], kw)
			} else {
				ok = truth(y)
			}
			if ok == keep {
				out.v = append(out.v, x)
			}
		}
		return out
	}
}

func mapFilter(f *frame, v any, args []any, kw *dict) any {
	out := gen("sync_do_map", nil)
	if !truth(v) {
		return out
	}
	var call func(any) any
	if a, ok := kw.get("attribute"); ok && len(args) == 0 {
		d, _ := kw.get("default")
		for _, e := range kw.o {
			if k := str(e.k); k != "attribute" && k != "default" {
				raise("FilterArgumentError", "Unexpected keyword argument %s", repr(k))
			}
		}
		call = getter(f, a, false, d)
	} else {
		if len(args) == 0 {
			raise("FilterArgumentError", "map requires a filter argument")
		}
		call = func(x any) any { return callFilter(f, str(args[0]), x, args[1:], kw) }
	}
	for x := range all(v) {
		out.v = append(out.v, call(x))
	}
	return out
}

func extreme(op string) *filter {
	return &filter{"case_sensitive attribute", func(f *frame, v any, p params) any {
		l := collect(v)
		if len(l) == 0 {
			return f.missing("No aggregated item, sequence was empty.")
		}
		key := getter(f, p.or(1, nil), !p.bool(0), nil)
		best, k := l[0], key(l[0])
		for _, x := range l[1:] {
			if y := key(x); compare(op, y, k) {
				best, k = x, y
			}
		}
		return best
	}}
}

func strFilter(f func(string) string) *filter {
	return &filter{"", func(_ *frame, v any, _ params) any {
		v = soft(v)
		s, _ := text(v)
		return like(v, f(s))
	}}
}

// titleFilter isn't str.title(): the words start after a space, a dash or an opening
// bracket only.
func titleFilter(s string) string {
	sep := func(r rune) bool { return isSpace(r) || strings.ContainsRune("-({[<", r) }
	var b strings.Builder
	prev := true
	for i, r := range s {
		first := i == 0 || prev != sep(r)
		if prev = sep(r); first {
			b.WriteString(upper(string(r)))
		} else {
			b.WriteString(strings.ToLower(string(r)))
		}
	}
	return b.String()
}

func parseIntStr(s string, base int64) (any, bool) {
	s = strings.TrimFunc(s, isSpace)
	t := strings.TrimLeft(s, "+-")
	if len(s)-len(t) > 1 || t == "" || strings.HasPrefix(t, "_") || strings.HasSuffix(t, "_") || strings.Contains(t, "__") {
		return nil, false
	}
	low := strings.ToLower(t)
	for prefix, b := range map[string]int64{"0x": 16, "0o": 8, "0b": 2} {
		if strings.HasPrefix(low, prefix) && (base == b || base == 0) {
			t, base = strings.TrimPrefix(t[2:], "_"), b
			break
		}
	}
	if base == 0 {
		if base = 10; len(t) > 1 && t[0] == '0' && strings.Trim(t, "0_") != "" {
			return nil, false
		}
	}
	if base < 2 || base > 36 {
		return nil, false
	}
	b, ok := new(big.Int).SetString(strings.ReplaceAll(t, "_", ""), int(base))
	if !ok {
		return nil, false
	}
	if s[0] == '-' {
		b.Neg(b)
	}
	return norm(b), true
}

func parseFloatStr(s string) (float64, bool) {
	s = strings.TrimFunc(s, isSpace)
	if strings.ContainsAny(s, "xXpP") || strings.HasPrefix(s, "_") || strings.HasSuffix(s, "_") || strings.Contains(s, "__") {
		return 0, false
	}
	f, err := strconv.ParseFloat(strings.ReplaceAll(s, "_", ""), 64)
	return f, err == nil || math.IsInf(f, 0)
}

// round is round(x, n) on the exact value of the float: the half to the even.
func round(v any, n int64) any {
	if b, ok := integer(v); ok {
		if n >= 0 {
			return norm(b)
		}
		m := new(big.Int).Exp(big.NewInt(10), big.NewInt(min(-n, 1000)), nil)
		q, r := new(big.Int).DivMod(b, m, new(big.Int))
		if c := new(big.Int).Lsh(r, 1).Cmp(m); c > 0 || c == 0 && q.Bit(0) == 1 {
			q.Add(q, big.NewInt(1))
		}
		return norm(q.Mul(q, m))
	}
	f := float(v)
	if n > 323 || math.IsInf(f, 0) || math.IsNaN(f) {
		return f
	}
	if n >= 0 {
		r, _ := strconv.ParseFloat(strconv.FormatFloat(f, 'f', int(n), 64), 64)
		return r
	}
	if n < -308 {
		return math.Copysign(0, f)
	}
	m := math.Pow(10, float64(-n))
	return math.RoundToEven(f/m) * m
}

func quote(v any, query bool) string {
	s := url.QueryEscape(str(v))
	if query {
		return s
	}
	return strings.ReplaceAll(strings.ReplaceAll(s, "+", "%20"), "%2F", "/")
}

func isWordChar(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r) }

func isGenerator(v any) bool { _, ok := v.(*generator); return ok }

// noMethod is the error of a filter which calls a method that the value doesn't have.
func noMethod(v any, name string) {
	if u, ok := v.(*undef); ok {
		u.fail()
	}
	raise("AttributeError", "'%s' object has no attribute '%s'", shortType(v), name)
}

func toFilterInt(v any, p params) any {
	if s, ok := text(v); ok {
		if n, ok := parseIntStr(s, p.int(1, 10)); ok {
			return n
		}
		if x, ok := parseFloatStr(s); ok && !math.IsInf(x, 0) && !math.IsNaN(x) {
			return floatToInt(x)
		}
		return p.or(0, int64(0))
	}
	switch t := v.(type) {
	case *undef:
		t.fail()
	case float64:
		if !math.IsNaN(t) {
			return floatToInt(t)
		}
	}
	if b, ok := integer(v); ok {
		return norm(b)
	}
	return p.or(0, int64(0))
}

func roundFilter(_ *frame, v any, p params) any {
	method, n := str(p.or(1, "common")), p.or(0, int64(0))
	if method != "common" && method != "ceil" && method != "floor" {
		raise("FilterArgumentError", "method must be common, ceil or floor")
	}
	if u, ok := v.(*undef); ok && method != "common" {
		u.fail()
	}
	if !isNumber(v) {
		raise(typeError, "type %s doesn't define __round__ method", shortType(v))
	}
	if method == "common" {
		if n == nil {
			if f, ok := v.(float64); ok {
				return floatToInt(math.RoundToEven(f))
			}
			return round(v, 0)
		}
		return round(v, toInt(n))
	}
	m := arith("**", int64(10), n)
	x := arith("*", v, m)
	if y, ok := x.(float64); ok {
		if method == "ceil" {
			y = math.Ceil(y)
		} else {
			y = math.Floor(y)
		}
		x = floatToInt(y)
	}
	return arith("/", x, m)
}

func fileSize(_ *frame, v any, p params) any {
	var n float64
	if s, ok := text(v); ok {
		if n, ok = parseFloatStr(s); !ok {
			raise(valueError, "could not convert string to float: %s", repr(s))
		}
	} else {
		n = float(v)
	}
	base, units := 1000.0, []string{"kB", "MB", "GB", "TB", "PB", "EB", "ZB", "YB"}
	if p.bool(0) {
		base, units = 1024, []string{"KiB", "MiB", "GiB", "TiB", "PiB", "EiB", "ZiB", "YiB"}
	}
	if n == 1 {
		return "1 Byte"
	}
	if n < base {
		return str(floatToInt(n)) + " Bytes"
	}
	i := 0
	for i < len(units)-1 && n >= math.Pow(base, float64(i+2)) {
		i++
	}
	return strconv.FormatFloat(base*n/math.Pow(base, float64(i+2)), 'f', 1, 64) + " " + units[i]
}

// sum adds the floats with a compensation, like python.
func sum(f *frame, v any, p params) any {
	get, total := getter(f, p.or(0, nil), false, nil), p.or(1, int64(0))
	if _, ok := text(total); ok {
		raise(typeError, "sum() can't sum strings [use ''.join(seq) instead]")
	}
	comp := 0.0
	for x := range all(v) {
		x = get(x)
		a, isFloat := total.(float64)
		if !isFloat || !isNumber(x) {
			total = arith("+", total, x)
			continue
		}
		b := float(x)
		t := a + b
		if math.Abs(a) >= math.Abs(b) {
			comp += (a - t) + b
		} else {
			comp += (b - t) + a
		}
		total = t
	}
	if t, ok := total.(float64); ok && comp != 0 && !math.IsNaN(comp) && !math.IsInf(comp, 0) {
		return t + comp
	}
	return total
}

func join(f *frame, v any, p params) any {
	l := collect(v)
	if a := p.or(1, nil); a != nil {
		get := getter(f, a, false, nil)
		for i, x := range l {
			l[i] = get(x)
		}
	}
	d := p.or(0, "")
	markup := f.auto && (isMarkup(d) || slices.ContainsFunc(l, isMarkup))
	parts := make([]string, len(l))
	for i, x := range l {
		if markup {
			parts[i] = string(escape(x))
		} else {
			parts[i] = str(x)
		}
	}
	if markup {
		return Markup(strings.Join(parts, string(escape(d))))
	}
	return strings.Join(parts, str(d))
}

func replaceFilter(f *frame, v any, p params) any {
	n := int64(-1)
	if c := p.or(2, nil); c != nil {
		n = toInt(c)
	}
	if !f.auto {
		return replace(str(v), str(p[0]), str(p[1]), n)
	}
	if v = soft(v); isMarkup(p[0]) || isMarkup(p[1]) && !isMarkup(v) {
		v = escape(v)
	}
	s, _ := text(v)
	repl := str(p[1])
	if isMarkup(v) {
		repl = string(escape(p[1]))
	}
	return like(v, replace(s, str(p[0]), repl, n))
}

func groupBy(f *frame, v any, p params) any {
	d := p.or(1, nil)
	key, show := getter(f, p[0], !p.bool(2), d), getter(f, p[0], false, d)
	out := newList(nil)
	var last any
	var group *list
	for _, x := range sortValues(collect(v), key, false) {
		if k := key(x); group == nil || !equal(last, k) {
			last, group = k, newList(nil)
			out.v = append(out.v, &tuple{v: []any{show(x), group}, names: []string{"grouper", "list"}})
		}
		group.v = append(group.v, x)
	}
	return out
}

func sortFilter(f *frame, v any, p params) any {
	attrs := []any{p.or(2, nil)}
	if s, ok := text(attrs[0]); ok {
		attrs = nil
		for _, a := range strings.Split(s, ",") {
			attrs = append(attrs, a)
		}
	}
	var get []func(any) any
	for _, a := range attrs {
		get = append(get, getter(f, a, !p.bool(1), nil))
	}
	return newList(sortValues(collect(v), func(x any) any {
		k := &list{}
		for _, g := range get {
			k.v = append(k.v, g(x))
		}
		return k
	}, p.bool(0)))
}

func batch(_ *frame, v any, p params) any {
	n, fill, out := toInt(p[0]), p.or(1, nil), gen("do_batch", nil)
	var cur []any
	for _, x := range collect(v) {
		if int64(len(cur)) == n {
			out.v = append(out.v, newList(cur))
			cur = nil
		}
		cur = append(cur, x)
	}
	if len(cur) > 0 {
		for fill != nil && int64(len(cur)) < min(n, maxSize) {
			cur = append(cur, fill)
		}
		out.v = append(out.v, newList(cur))
	}
	return out
}

func sliceFilter(_ *frame, v any, p params) any {
	l, n := collect(v), int(toInt(p[0]))
	if n == 0 {
		raise("ZeroDivisionError", "integer division or modulo by zero")
	}
	out := gen("sync_do_slice", nil)
	for i := range min(max(n, 0), maxSize) {
		size, extra := len(l)/n, len(l)%n
		c := slices.Clone(l[i*size+min(i, extra) : (i+1)*size+min(i+1, extra)])
		if fill := p.or(1, nil); fill != nil && i >= extra {
			c = append(c, fill)
		}
		out.v = append(out.v, newList(c))
	}
	return out
}

func dictSort(_ *frame, v any, p params) any {
	by, ok := map[string]int{"key": 0, "value": 1}[str(p.or(1, "key"))]
	if !ok {
		raise("FilterArgumentError", `You can only sort by either "key" or "value"`)
	}
	d, ok := v.(*dict)
	if !ok {
		noMethod(v, "items")
	}
	return newList(sortValues(view{d, "items"}.items(), func(x any) any {
		k := x.(*tuple).v[by]
		if !p.bool(0) {
			k = ignoreCase(k)
		}
		return k
	}, p.bool(2)))
}

func indentFilter(_ *frame, v any, p params) any {
	s, ok := text(v)
	if !ok {
		if u, ok := v.(*undef); ok {
			u.fail()
		}
		raise(typeError, "unsupported operand type(s) for +=: '%s' and 'str'", shortType(v))
	}
	in, ok := text(p.or(0, nil))
	if !ok {
		in = strings.Repeat(" ", int(min(max(p.int(0, 4), 0), maxSize)))
	}
	lines := splitLines(s+"\n", false)
	for i := range lines {
		if i > 0 && (p.bool(2) || lines[i] != "") {
			lines[i] = in + lines[i]
		}
	}
	out := strings.Join(lines, "\n")
	if p.bool(1) {
		out = in + out
	}
	return like(v, out)
}

func truncate(_ *frame, v any, p params) any {
	n, end, leeway := p.int(0, 255), str(p.or(2, "...")), int64(5)
	if l := p.or(3, nil); l != nil {
		leeway = toInt(l)
	}
	size := int64(utf8.RuneCountInString(end))
	if n < size {
		raise("AssertionError", "expected length >= %d, got %d", size, n)
	}
	if leeway < 0 {
		raise("AssertionError", "expected leeway >= 0, got %d", leeway)
	}
	if mustLen(v) <= n+leeway {
		return v
	}
	s, ok := text(v)
	if !ok {
		noMethod(v, "rsplit")
	}
	s = string([]rune(s)[:n-size])
	if !p.bool(1) {
		if i := strings.LastIndexByte(s, ' '); i >= 0 {
			s = s[:i]
		}
	}
	return arith("+", like(v, s), p.or(2, "..."))
}

func urlEncode(_ *frame, v any, _ params) any {
	if _, ok := text(v); ok || iterate(v) == nil {
		return quote(v, false)
	}
	if d, ok := v.(*dict); ok {
		v = view{d, "items"}
	}
	var parts []string
	for x := range all(v) {
		kv := collectUnpack(x)
		if len(kv) != 2 {
			raise(valueError, "not enough values to unpack (expected 2, got %d)", len(kv))
		}
		parts = append(parts, quote(kv[0], true)+"="+quote(kv[1], true))
	}
	return strings.Join(parts, "&")
}

var attrNameRe = regexp.MustCompile(`[\s\v/>=]`)

func xmlAttr(f *frame, v any, p params) any {
	d, ok := v.(*dict)
	if !ok {
		noMethod(v, "items")
	}
	var parts []string
	for _, e := range d.o {
		if _, ok := e.v.(*undef); ok || e.v == nil {
			continue
		}
		if attrNameRe.MatchString(str(e.k)) {
			raise(valueError, "Invalid character in attribute name: %s", repr(e.k))
		}
		parts = append(parts, string(escape(e.k))+`="`+string(escape(e.v))+`"`)
	}
	s := strings.Join(parts, " ")
	if s != "" && truth(p.or(0, true)) {
		s = " " + s
	}
	return f.safe(s)
}

func init() {
	length := &filter{"", func(_ *frame, v any, _ params) any { return mustLen(v) }}
	def := &filter{"default_value boolean", func(_ *frame, v any, p params) any {
		if _, ok := v.(*undef); ok || p.bool(1) && !truth(v) {
			return p.or(0, "")
		}
		return v
	}}
	esc := &filter{"", func(_ *frame, v any, _ params) any { return escape(v) }}
	filters = map[string]any{
		"length": length, "count": length, "default": def, "d": def, "escape": esc, "e": esc,
		"abs": &filter{"", func(_ *frame, v any, _ params) any {
			if !isNumber(v) {
				raise(typeError, "bad operand type for abs(): '%s'", shortType(v))
			}
			if x, ok := v.(float64); ok {
				return math.Abs(x)
			}
			b, _ := integer(v)
			return norm(new(big.Int).Abs(b))
		}},
		"attr": &filter{"name!", func(f *frame, v any, p params) any {
			if x, ok := getAttr(f, v, p.str(0, "")); ok {
				return x
			}
			if u, ok := v.(*undef); ok {
				u.fail()
			}
			return f.noAttr(v, p[0])
		}},
		"capitalize": strFilter(capitalize), "title": &filter{"", func(_ *frame, v any, _ params) any { return titleFilter(str(v)) }}, "upper": strFilter(upper), "lower": strFilter(strings.ToLower),
		"string":      &filter{"", func(_ *frame, v any, _ params) any { return soft(v) }},
		"safe":        &filter{"", func(_ *frame, v any, _ params) any { return Markup(str(v)) }},
		"forceescape": &filter{"", func(_ *frame, v any, _ params) any { return escape(str(v)) }},
		"striptags":   &filter{"", func(_ *frame, v any, _ params) any { return stripTags(str(v)) }},
		"center": &filter{"width", func(_ *frame, v any, p params) any {
			v = soft(v)
			s, _ := text(v)
			return like(v, center(s, ' ', p.int(0, 80)))
		}},
		"trim":  &filter{"chars", func(_ *frame, v any, p params) any { return strip(soft(v), p, true, true) }},
		"batch": &filter{"linecount! fill_with", batch}, "slice": &filter{"slices! fill_with", sliceFilter},
		"dictsort": &filter{"case_sensitive by reverse", dictSort},
		"sort":     &filter{"reverse case_sensitive attribute", sortFilter},
		"groupby":  &filter{"attribute! default case_sensitive", groupBy},
		"unique": &filter{"case_sensitive attribute", func(f *frame, v any, p params) any {
			key, seen, out := getter(f, p.or(1, nil), !p.bool(0), nil), map[string]bool{}, gen("sync_do_unique", nil)
			for x := range all(v) {
				if h := hash(key(x)); !seen[h] {
					seen[h] = true
					out.v = append(out.v, x)
				}
			}
			return out
		}},
		"min": extreme("<"), "max": extreme(">"), "sum": &filter{"attribute start", sum},
		"join": &filter{"d attribute", join}, "replace": &filter{"old! new! count", replaceFilter},
		"map": rawFilter(mapFilter), "select": selection(false, true), "reject": selection(false, false),
		"selectattr": selection(true, true), "rejectattr": selection(true, false),
		"first": &filter{"", func(f *frame, v any, _ params) any {
			if x, ok := mustIter(v)(); ok {
				return x
			}
			return f.missing("No first item, sequence was empty.")
		}},
		"last": &filter{"", func(f *frame, v any, _ params) any {
			if isGenerator(v) {
				raise(typeError, "'generator' object is not reversible")
			}
			if l := collect(v); len(l) > 0 {
				if isMarkup(v) {
					return Markup(str(l[len(l)-1]))
				}
				return l[len(l)-1]
			}
			return f.missing("No last item, sequence was empty.")
		}},
		"random": &filter{"", func(f *frame, v any, _ params) any {
			if l := collect(v); len(l) > 0 {
				return l[util.RandomInt(len(l))]
			}
			return f.missing("No random item, sequence was empty.")
		}},
		"list": &filter{"", func(_ *frame, v any, _ params) any { return newList(collect(v)) }},
		"items": &filter{"", func(_ *frame, v any, _ params) any {
			switch t := v.(type) {
			case *undef:
				return gen("do_items", nil)
			case *dict:
				return gen("do_items", view{t, "items"}.items())
			}
			raise(typeError, "Can only get item pairs from a mapping.")
			return nil
		}},
		"reverse": &filter{"", func(_ *frame, v any, _ params) any {
			if s, ok := text(v); ok {
				r := []rune(s)
				slices.Reverse(r)
				return like(v, string(r))
			}
			if iterate(v) == nil {
				raise("FilterArgumentError", "argument must be iterable")
			}
			l := collect(v)
			slices.Reverse(l)
			if isGenerator(v) {
				return newList(l)
			}
			return gen("reversed", l)
		}},
		"int": &filter{"default base", func(_ *frame, v any, p params) any { return toFilterInt(v, p) }},
		"float": &filter{"default", func(_ *frame, v any, p params) any {
			if s, ok := text(v); ok {
				if x, ok := parseFloatStr(s); ok {
					return x
				}
			} else if u, ok := v.(*undef); ok {
				u.fail()
			} else if isNumber(v) {
				return float(v)
			}
			return p.or(0, 0.0)
		}},
		"round": &filter{"precision method", roundFilter}, "filesizeformat": &filter{"binary", fileSize},
		"format": rawFilter(func(_ *frame, v any, args []any, kw *dict) any {
			if len(args) > 0 && len(kw.o) > 0 {
				raise("FilterArgumentError", "can't handle positional and keyword arguments at the same time")
			}
			v = soft(v)
			s, _ := text(v)
			if len(kw.o) > 0 {
				return percent(v, s, kw)
			}
			return percent(v, s, &tuple{v: args})
		}),
		"indent":   &filter{"width first blank", indentFilter},
		"truncate": &filter{"length killwords end leeway", truncate},
		"wordwrap": &filter{"width break_long_words wrapstring break_on_hyphens", func(_ *frame, v any, p params) any {
			s, ok := text(v)
			if !ok {
				noMethod(v, "splitlines")
			}
			nl := "\n"
			if x := p.or(2, nil); x != nil {
				nl = str(x)
			}
			lines := splitLines(s, false)
			for i, l := range lines {
				lines[i] = strings.Join(wrapLine(l, int(p.int(0, 79)), truth(p.or(1, true)), truth(p.or(3, true))), nl)
			}
			return strings.Join(lines, nl)
		}},
		"wordcount": &filter{"", func(_ *frame, v any, _ params) any {
			return int64(len(strings.FieldsFunc(str(v), func(r rune) bool { return !isWordChar(r) })))
		}},
		"pprint": &filter{"", func(_ *frame, v any, _ params) any { return pformat(v, 0, 0) }},
		"tojson": &filter{"indent", func(_ *frame, v any, p params) any {
			indent, line := "", ""
			if x := p.or(0, nil); x != nil {
				line = "\n"
				var ok bool
				if indent, ok = text(x); !ok {
					indent = strings.Repeat(" ", int(min(max(toInt(x), 0), 1000)))
				}
			}
			var b strings.Builder
			dumps(&b, v, indent, line, 0)
			return Markup(htmlJSON.Replace(b.String()))
		}},
		"urlencode": &filter{"", urlEncode}, "xmlattr": &filter{"autospace", xmlAttr},
		"urlize": &filter{"trim_url_limit nofollow target rel extra_schemes", urlize},
	}
	tests = testTable()
	globals = globalTable()
}

func testTable() map[string]*filter {
	is := func(ok func(v any) bool) *filter {
		return &filter{"", func(_ *frame, v any, _ params) any { return ok(v) }}
	}
	cmp := func(op string) *filter {
		return &filter{"other!", func(_ *frame, v any, p params) any { return compare(op, v, p[0]) }}
	}
	eq := &filter{"other!", func(_ *frame, v any, p params) any { return equal(v, p[0]) }}
	ne := &filter{"other!", func(_ *frame, v any, p params) any { return !equal(v, p[0]) }}
	lt, le, gt, ge := cmp("<"), cmp("<="), cmp(">"), cmp(">=")
	isUndef := func(v any) bool { _, ok := v.(*undef); return ok }
	mod := func(v any, want int64) bool { return equal(arith("%", v, int64(2)), want) }
	return map[string]*filter{
		"defined": is(func(v any) bool { return !isUndef(v) }), "undefined": is(isUndef),
		"odd": is(func(v any) bool { return mod(v, 1) }), "even": is(func(v any) bool { return mod(v, 0) }),
		"divisibleby": {"num!", func(_ *frame, v any, p params) any { return equal(arith("%", v, p[0]), int64(0)) }},
		"filter":      {"", func(f *frame, v any, _ params) any { n := str(v); return filters[n] != nil || f.o.Filters[n] != nil }},
		"test":        is(func(v any) bool { return tests[str(v)] != nil }),
		"none":        is(func(v any) bool { return v == nil }),
		"boolean":     is(func(v any) bool { _, ok := v.(bool); return ok }),
		"false":       is(func(v any) bool { return v == false }), "true": is(func(v any) bool { return v == true }),
		"integer": is(func(v any) bool { _, ok := integer(v); _, b := v.(bool); return ok && !b }),
		"float":   is(func(v any) bool { _, ok := v.(float64); return ok }),
		"lower":   is(func(v any) bool { return allLower(str(v)) }), "upper": is(func(v any) bool { return allUpper(str(v)) }),
		"string":  is(func(v any) bool { _, ok := text(v); return ok }),
		"mapping": is(func(v any) bool { _, ok := v.(*dict); return ok }),
		"number":  is(isNumber),
		"sequence": is(func(v any) bool {
			switch t := v.(type) {
			case *undef:
				return !t.strict
			case view, *loop, *generator:
				return false
			}
			return iterate(v) != nil
		}),
		"iterable": is(func(v any) bool { return iterate(v) != nil }),
		"callable": is(func(v any) bool {
			switch v.(type) {
			case *fn, *macro, *loop, *undef:
				return true
			}
			return false
		}),
		"sameas": {"other!", func(_ *frame, v any, p params) any {
			switch v.(type) {
			case *list, *dict, *tuple:
				return v == p[0]
			}
			return typeName(v) == typeName(p[0]) && equal(v, p[0])
		}},
		"escaped": is(isMarkup),
		"in":      {"seq!", func(_ *frame, v any, p params) any { return contains(p[0], v) }},
		"==":      eq, "eq": eq, "equalto": eq, "!=": ne, "ne": ne, "<": lt, "lt": lt, "lessthan": lt, "<=": le, "le": le,
		">": gt, "gt": gt, "greaterthan": gt, ">=": ge, "ge": ge,
	}
}

func globalTable() map[string]any {
	// newDictFrom is dict(value, **kwargs)
	newDictFrom := func(args []any, kw *dict) *dict {
		d := newDict()
		if len(args) > 0 {
			d = toDict(one("dict", args)).copy()
		}
		for _, e := range kw.o {
			d.set(e.k, e.v)
		}
		return d
	}
	return map[string]any{
		"range": &fn{"range", func(_ *frame, args []any, _ *dict) any {
			r := rng{0, 0, 1}
			switch len(args) {
			case 1:
				r.stop = toInt(args[0])
			case 2, 3:
				r.start, r.stop = toInt(args[0]), toInt(args[1])
				if len(args) == 3 {
					if r.step = toInt(args[2]); r.step == 0 {
						raise(valueError, "range() arg 3 must not be zero")
					}
				}
			default:
				raise(typeError, "range expected at least 1 argument, got %d", len(args))
			}
			return r
		}},
		"dict":      &fn{"dict", func(_ *frame, args []any, kw *dict) any { return newDictFrom(args, kw) }},
		"namespace": &fn{"namespace", func(_ *frame, args []any, kw *dict) any { return &namespace{newDictFrom(args, kw)} }},
		"joiner": &fn{"joiner", func(_ *frame, args []any, kw *dict) any {
			p, used := bind("joiner", "sep", args, kw), false
			return &fn{"next", func(*frame, []any, *dict) any {
				if !used {
					used = true
					return ""
				}
				return p.or(0, ", ")
			}}
		}},
		"cycler": &fn{"cycler", func(_ *frame, args []any, _ *dict) any {
			if len(args) == 0 {
				raise("RuntimeError", "at least one item has to be provided")
			}
			d, pos := newDict(), 0
			move := func(to int) {
				pos = to
				d.set("current", args[pos])
			}
			move(0)
			d.set("next", &fn{"next", func(*frame, []any, *dict) any {
				v := args[pos]
				move((pos + 1) % len(args))
				return v
			}})
			d.set("reset", &fn{"reset", func(*frame, []any, *dict) any { move(0); return nil }})
			return &namespace{d}
		}},
	}
}
