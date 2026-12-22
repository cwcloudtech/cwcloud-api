package jinja

import (
	"math"
	"math/big"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// percent is the operator % of the strings.
func percent(self any, f string, arg any) any {
	markup := isMarkup(self)
	args := []any{arg}
	if t, ok := arg.(*tuple); ok {
		args = t.v
	}
	next := 0
	take := func() any {
		if next >= len(args) {
			raise(typeError, "not enough arguments for format string")
		}
		next++
		return args[next-1]
	}
	var b strings.Builder
	for i := 0; i < len(f); i++ {
		if f[i] != '%' {
			b.WriteByte(f[i])
			continue
		}
		i++
		var v any
		keyed := false
		if i < len(f) && f[i] == '(' {
			depth, j := 1, i+1
			for ; j < len(f) && depth > 0; j++ {
				switch f[j] {
				case '(':
					depth++
				case ')':
					depth--
				}
			}
			if depth > 0 {
				raise(valueError, "incomplete format key")
			}
			d, ok := arg.(*dict)
			if !ok {
				raise(typeError, "format requires a mapping")
			}
			key := f[i+1 : j-1]
			if v, ok = d.get(key); !ok {
				raise("KeyError", "%s", repr(key))
			}
			keyed, i = true, j
		}
		s := spec{align: '>', fill: ' ', prec: -1}
		for ; i < len(f) && strings.IndexByte("-+ #0", f[i]) >= 0; i++ {
			switch f[i] {
			case '-':
				s.align = '<'
			case '+':
				s.sign = '+'
			case ' ':
				if s.sign == 0 {
					s.sign = ' '
				}
			case '#':
				s.alt = true
			case '0':
				s.fill = '0'
			}
		}
		number := func() int64 {
			if i < len(f) && f[i] == '*' {
				i++
				return toInt(take())
			}
			n := int64(0)
			for ; i < len(f) && f[i] >= '0' && f[i] <= '9' && n < maxSize; i++ {
				n = n*10 + int64(f[i]-'0')
			}
			return n
		}
		if s.width = number(); s.width < 0 {
			s.align, s.width = '<', -s.width
		}
		if i < len(f) && f[i] == '.' {
			i++
			s.prec = max(number(), 0)
		}
		for i < len(f) && strings.IndexByte("hlL", f[i]) >= 0 {
			i++
		}
		if i >= len(f) {
			raise(valueError, "incomplete format")
		}
		c := f[i]
		if c == '%' {
			b.WriteByte('%')
			continue
		}
		if strings.IndexByte("sradiufFeEgGxXoc", c) < 0 {
			r, _ := utf8.DecodeRuneInString(f[i:])
			raise(valueError, "unsupported format character '%c' (0x%x) at index %d", r, r, utf8.RuneCountInString(f[:i]))
		}
		if !keyed {
			v = take()
		}
		if s.align == '<' || strings.IndexByte("srac", c) >= 0 {
			s.fill = ' '
		}
		switch c {
		case 's', 'r', 'a':
			var x string
			switch {
			case c == 's' && markup:
				x = string(escape(v))
			case c == 's':
				x = str(v)
			case markup:
				x = string(escape(repr(v)))
			default:
				x = repr(v)
			}
			b.WriteString(s.text(x))
			continue
		case 'c':
			x, ok := text(v)
			if !ok {
				x = chr(v)
			}
			b.WriteString(s.text(x))
			continue
		}
		if u, ok := v.(*undef); ok {
			u.fail()
		}
		isInt := strings.IndexByte("diuxXo", c) >= 0
		if !isNumber(v) {
			if isInt {
				raise(typeError, "%%%c format: a real number is required, not %s", c, shortType(v))
			}
			raise(typeError, "must be real number, not %s", shortType(v))
		}
		if !isInt {
			v = float(v)
		} else if x, ok := v.(float64); ok {
			if c == 'x' || c == 'X' || c == 'o' {
				raise(typeError, "%%%c format: an integer is required, not float", c)
			}
			v = floatToInt(x)
		}
		if s.kind = rune(c); s.fill == '0' {
			s.align = '='
		}
		b.WriteString(s.number(v))
	}
	switch arg.(type) {
	case *dict, *list, *undef, rng: // what looks like a mapping may be unused
	default:
		if next < len(args) {
			raise(typeError, "not all arguments converted during string formatting")
		}
	}
	return like(self, b.String())
}

func floatToInt(f float64) any {
	if math.IsNaN(f) {
		raise(valueError, "cannot convert float NaN to integer")
	}
	if math.IsInf(f, 0) {
		raise("OverflowError", "cannot convert float infinity to integer")
	}
	b, _ := big.NewFloat(f).Int(nil)
	return norm(b)
}

// spec is a format specification.
type spec struct {
	fill        rune
	align, sign rune
	alt         bool
	width, prec int64
	sep         rune
	kind        rune
}

func parseSpec(f string) (s spec) {
	s = spec{fill: ' ', prec: -1}
	r := []rune(f)
	is := func(i int, set string) bool { return i < len(r) && strings.ContainsRune(set, r[i]) }
	i := 0
	if is(1, "<>=^") {
		s.fill, s.align = r[0], r[1]
		i = 2
	} else if is(0, "<>=^") {
		s.align = r[0]
		i = 1
	}
	if is(i, "+- ") {
		s.sign = r[i]
		i++
	}
	if is(i, "#") {
		s.alt = true
		i++
	}
	if is(i, "0") {
		if s.align == 0 {
			s.fill, s.align = '0', '='
		}
		i++
	}
	number := func() (n int64, ok bool) {
		for ; is(i, "0123456789"); i++ {
			n, ok = min(n*10+int64(r[i]-'0'), maxSize+1), true
		}
		return
	}
	s.width, _ = number()
	if is(i, ",_") {
		s.sep = r[i]
		i++
	}
	if is(i, ".") {
		i++
		var ok bool
		if s.prec, ok = number(); !ok {
			raise(valueError, "Format specifier missing precision")
		}
	}
	if i < len(r) {
		if i != len(r)-1 || r[i] > 127 {
			raise(valueError, "Invalid format specifier '%s'", f)
		}
		s.kind = r[i]
	}
	return s
}

func (s spec) text(x string) string {
	if s.prec >= 0 {
		if r := []rune(x); int64(len(r)) > s.prec {
			x = string(r[:s.prec])
		}
	}
	a := s.align
	if a == 0 {
		a = '<'
	}
	return pad(x, s.fill, a, s.width)
}

// number formats an integer or a float.
func (s spec) number(v any) string {
	var digits, prefix string
	neg := false
	if f, ok := v.(float64); ok {
		neg = math.Signbit(f) && !math.IsNaN(f)
		digits = s.float(math.Abs(f))
	} else {
		b, _ := integer(v)
		neg = b.Sign() < 0
		b = new(big.Int).Abs(b)
		switch s.kind {
		case 'x', 'X', 'o', 'b':
			digits = b.Text(map[rune]int{'x': 16, 'X': 16, 'o': 8, 'b': 2}[s.kind])
			if s.alt {
				prefix = "0" + string(s.kind)
			}
			if s.kind == 'X' {
				digits = strings.ToUpper(digits)
			}
		default:
			digits = b.String()
		}
		digits = pad(digits, '0', '>', s.prec)
	}
	if neg {
		prefix = "-" + prefix
	} else if s.sign == '+' || s.sign == ' ' {
		prefix = string(s.sign) + prefix
	}
	group := func(d string) string {
		if s.sep == 0 {
			return d
		}
		n := 3
		if s.kind == 'x' || s.kind == 'X' || s.kind == 'o' || s.kind == 'b' {
			n = 4
		}
		end := strings.IndexFunc(d, func(r rune) bool { return r == '.' || r == '%' || n == 3 && r == 'e' })
		if end < 0 {
			end = len(d)
		}
		for i := end - n; i > 0; i -= n {
			d = d[:i] + string(s.sep) + d[i:]
		}
		return d
	}
	if s.align == '=' {
		if s.sep != 0 && s.fill == '0' {
			for int64(len(prefix)+len(group("0"+digits))) <= s.width {
				digits = "0" + digits
			}
		}
		return prefix + pad(group(digits), s.fill, '>', s.width-int64(len(prefix)))
	}
	a := s.align
	if a == 0 {
		a = '>'
	}
	return pad(prefix+group(digits), s.fill, a, s.width)
}

// float formats a positive float.
func (s spec) float(f float64) string {
	p := int(min(s.prec, 1000))
	if p < 0 && s.kind != 0 {
		p = 6
	}
	trim := func(x string) string {
		if strings.Contains(x, ".") && !s.alt {
			x = strings.TrimRight(strings.TrimRight(x, "0"), ".")
		}
		return x
	}
	out := ""
	switch {
	case math.IsInf(f, 0):
		out = "inf"
	case math.IsNaN(f):
		out = "nan"
	case p < 0:
		out = floatRepr(f)
	case s.kind == 'f' || s.kind == 'F':
		out = strconv.FormatFloat(f, 'f', p, 64)
	case s.kind == 'e' || s.kind == 'E':
		out = strconv.FormatFloat(f, 'e', p, 64)
	case s.kind == '%':
		out = strconv.FormatFloat(f*100, 'f', p, 64) + "%"
	default:
		p = max(p, 1)
		// the exponent after the rounding tells the notation
		e := strconv.FormatFloat(f, 'e', p-1, 64)
		exp, _ := strconv.Atoi(e[strings.IndexByte(e, 'e')+1:])
		limit := p
		if s.kind == 0 {
			limit-- // without a type, there is a decimal at least
		}
		if exp < -4 || exp >= limit && exp > 0 || exp >= p {
			m, x, _ := strings.Cut(e, "e")
			out = trim(m) + "e" + x
		} else {
			out = trim(strconv.FormatFloat(f, 'f', max(p-1-exp, 0), 64))
			if s.kind == 0 && !strings.Contains(out, ".") {
				out += ".0"
			}
		}
	}
	if s.kind == 'F' || s.kind == 'E' || s.kind == 'G' {
		out = strings.ToUpper(out)
	}
	return out
}

// formatValue is format(v, spec).
func formatValue(v any, f string) string {
	if f == "" {
		return str(v)
	}
	if t, ok := v.(time.Time); ok {
		return strftime(t, f)
	}
	s := parseSpec(f)
	if x, ok := text(v); ok {
		if s.kind != 0 && s.kind != 's' {
			raise(valueError, "Unknown format code '%c' for object of type 'str'", s.kind)
		}
		if s.align == '=' {
			if s.fill != '0' {
				raise(valueError, "'=' alignment not allowed in string format specifier")
			}
			s.align = '<'
		}
		return s.text(x)
	}
	if !isNumber(v) {
		raise(typeError, "unsupported format string passed to %s.__format__", shortType(v))
	}
	_, isFloat := v.(float64)
	switch {
	case s.kind == 0:
	case strings.ContainsRune("fFeEgG%", s.kind):
		v, isFloat = float(v), true
	case strings.ContainsRune("dnxXob", s.kind) && !isFloat:
	case s.kind == 'n':
		s.kind = 'g'
	case s.kind == 'c' && !isFloat:
		return s.text(chr(v))
	default:
		raise(valueError, "Unknown format code '%c' for object of type '%s'", s.kind, shortType(v))
	}
	if s.prec >= 0 && !isFloat {
		raise(valueError, "Precision not allowed in integer format specifier")
	}
	return s.number(v)
}

// formatStr is str.format().
func formatStr(f string, args []any, kw *dict, markup bool) string {
	auto := 0
	return formatFields(f, args, kw, markup, &auto)
}

func formatFields(f string, args []any, kw *dict, markup bool, auto *int) string {
	var b strings.Builder
	for i := 0; i < len(f); i++ {
		c := f[i]
		if c != '{' && c != '}' {
			b.WriteByte(c)
			continue
		}
		if i+1 < len(f) && f[i+1] == c {
			b.WriteByte(c)
			i++
			continue
		}
		if c == '}' {
			raise(valueError, "Single '}' encountered in format string")
		}
		depth, j := 1, i+1
		for ; j < len(f); j++ {
			if f[j] == '{' {
				depth++
			} else if f[j] == '}' {
				if depth--; depth == 0 {
					break
				}
			}
		}
		if j >= len(f) {
			if i+1 == len(f) {
				raise(valueError, "Single '{' encountered in format string")
			}
			raise(valueError, "expected '}' before end of string")
		}
		field, format, _ := strings.Cut(f[i+1:j], ":")
		field, conv, _ := strings.Cut(field, "!")
		i = j
		v := formatField(field, args, kw, auto)
		switch conv {
		case "":
		case "s":
			v = str(v)
		case "r", "a":
			v = repr(v)
		default:
			raise(valueError, "Unknown conversion specifier '%s'", conv)
		}
		if strings.Contains(format, "{") {
			format = formatFields(format, args, kw, false, auto)
		}
		switch {
		case !markup:
			b.WriteString(formatValue(v, format))
		case format == "":
			b.WriteString(string(escape(v)))
		default:
			b.WriteString(string(escape(formatValue(v, format))))
		}
	}
	return b.String()
}

// formatField is the value of name.attribute[key].
func formatField(field string, args []any, kw *dict, auto *int) any {
	end := strings.IndexAny(field, ".[")
	if end < 0 {
		end = len(field)
	}
	name, path := field[:end], field[end:]
	if name == "" {
		name = strconv.Itoa(*auto)
		*auto++
	}
	var v any
	if n, err := strconv.Atoi(name); err == nil {
		if n < 0 || n >= len(args) {
			raise("IndexError", "Replacement index %d out of range for positional args tuple", n)
		}
		v = args[n]
	} else {
		x, ok := kw.get(name)
		if !ok {
			raise("KeyError", "%s", repr(name))
		}
		v = x
	}
	for path != "" {
		key := path[1:]
		if path[0] == '.' {
			end := strings.IndexAny(key, ".[")
			if end < 0 {
				end = len(key)
			}
			x, ok := getAttr(nil, v, key[:end])
			if !ok {
				raise("AttributeError", "'%s' object has no attribute '%s'", shortType(v), key[:end])
			}
			v, path = x, key[end:]
			continue
		}
		k, rest, ok := strings.Cut(key, "]")
		if !ok {
			raise(valueError, "expected '}' before end of string")
		}
		path = rest
		var x any = k
		if n, err := strconv.ParseInt(k, 10, 64); err == nil {
			x = n
		}
		if d, isDict := v.(*dict); isDict {
			if v, ok = d.get(x); !ok {
				raise("KeyError", "%s", repr(x))
			}
			continue
		}
		l, kind := items(v)
		if kind == "" {
			raise(typeError, "'%s' object is not subscriptable", shortType(v))
		}
		n, ok := x.(int64)
		if !ok {
			raise(typeError, "%s indices must be integers or slices, not str", kind)
		}
		if n < 0 || n >= int64(len(l)) {
			raise("IndexError", "%s index out of range", kind)
		}
		v = l[n]
	}
	return v
}

// chr is the character of a number.
func chr(v any) string {
	if n, ok := integer(v); ok && (!n.IsInt64() || n.Int64() < 0 || n.Int64() > unicode.MaxRune) {
		raise("OverflowError", "%%c arg not in range(0x110000)")
	}
	n := toInt(v)
	if n < 0 || n > unicode.MaxRune {
		n = unicode.ReplacementChar
	}
	return string(rune(n))
}
