package jinja

import (
	"html"
	"math"
	"math/big"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

var htmlJSON = strings.NewReplacer("<", `\u003c`, ">", `\u003e`, "&", `\u0026`, "'", `\u0027`)

// dumps is json.dumps with the keys sorted. The line is what separates the items,
// "" for the compact form.
func dumps(b *strings.Builder, v any, indent, line string, depth int) {
	if depth > maxDepth {
		raise(valueError, "Circular reference detected")
	}
	inner := line
	if line != "" {
		inner += indent
	}
	block := func(open, end string, n int, item func(i int)) {
		b.WriteString(open)
		for i := range n {
			if i > 0 {
				b.WriteString(",")
				if line == "" {
					b.WriteString(" ")
				}
			}
			b.WriteString(inner)
			item(i)
		}
		if n > 0 {
			b.WriteString(line)
		}
		b.WriteString(end)
	}
	switch t := v.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		b.WriteString(strconv.FormatBool(t))
	case int64, *big.Int:
		b.WriteString(str(v))
	case float64:
		switch {
		case math.IsNaN(t):
			b.WriteString("NaN")
		case math.IsInf(t, 1):
			b.WriteString("Infinity")
		case math.IsInf(t, -1):
			b.WriteString("-Infinity")
		default:
			b.WriteString(floatRepr(t))
		}
	case string:
		b.WriteString(quoteJSON(t))
	case Markup:
		b.WriteString(quoteJSON(string(t)))
	case *list, *tuple:
		l, _ := items(v)
		block("[", "]", len(l), func(i int) { dumps(b, l[i], indent, inner, depth+1) })
	case *dict:
		l := sortValues(view{t, "items"}.items(), func(x any) any { return x.(*tuple).v[0] }, false)
		block("{", "}", len(l), func(i int) {
			kv := l[i].(*tuple).v
			if s, ok := text(kv[0]); ok {
				b.WriteString(quoteJSON(s))
			} else {
				if kv[0] != nil && !isNumber(kv[0]) {
					raise(typeError, "keys must be str, int, float, bool or None, not %s", shortType(kv[0]))
				}
				b.WriteByte('"')
				dumps(b, kv[0], "", "", 0)
				b.WriteByte('"')
			}
			b.WriteString(": ")
			dumps(b, kv[1], indent, inner, depth+1)
		})
	default:
		raise(typeError, "Object of type %s is not JSON serializable", shortType(v))
	}
}

func quoteJSON(s string) string {
	var b strings.Builder
	code := func(r rune) { b.WriteString(`\u` + pad(strconv.FormatInt(int64(r), 16), '0', '>', 4)) }
	b.WriteByte('"')
	for _, r := range s {
		switch i := strings.IndexRune("\"\\\n\r\t\b\f", r); {
		case i >= 0:
			b.WriteString(`\` + `"\nrtbf`[i:i+1])
		case r >= 0x20 && r <= 0x7f:
			b.WriteRune(r)
		case r > 0xffff:
			r -= 0x10000
			code(0xd800 + r>>10)
			code(0xdc00 + r&0x3ff)
		default:
			code(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// pformat is pprint.pformat for the containers: one item by line when it's too long.
func pformat(v any, indent, allowance int) string {
	s := sortedRepr(v, 0)
	if utf8.RuneCountInString(s) <= 80-indent-allowance {
		return s
	}
	var b strings.Builder
	sep := ",\n" + strings.Repeat(" ", indent+1)
	last := func(i, n, end int) int {
		if i == n-1 {
			return allowance + end
		}
		return 1
	}
	if d, ok := v.(*dict); ok && len(d.o) > 0 {
		b.WriteString("{")
		l := sortedItems(d)
		for i, e := range l {
			if i > 0 {
				b.WriteString(sep)
			}
			k := sortedRepr(e.k, 0)
			b.WriteString(k + ": " + pformat(e.v, indent+utf8.RuneCountInString(k)+3, last(i, len(l), 1)))
		}
		return b.String() + "}"
	}
	l, kind := items(v)
	if len(l) == 0 {
		return s
	}
	open, end := "[", "]"
	if kind == "tuple" {
		if open, end = "(", ")"; len(l) == 1 {
			end = ",)"
		}
	}
	b.WriteString(open)
	for i, x := range l {
		if i > 0 {
			b.WriteString(sep)
		}
		b.WriteString(pformat(x, indent+1, last(i, len(l), len(end))))
	}
	return b.String() + end
}

// sortedItems falls back on the names of the types for the keys without an order.
func sortedItems(d *dict) []*entry {
	l := slices.Clone(d.o)
	sort.SliceStable(l, func(i, j int) (less bool) {
		defer func() {
			if recover() != nil {
				less = shortType(l[i].k) < shortType(l[j].k)
			}
		}()
		return compare("<", l[i].k, l[j].k)
	})
	return l
}

func sortedRepr(v any, depth int) string {
	if depth > maxDepth {
		raise("RecursionError", "maximum recursion depth exceeded")
	}
	switch t := v.(type) {
	case *dict:
		parts := []string{}
		for _, e := range sortedItems(t) {
			parts = append(parts, sortedRepr(e.k, depth+1)+": "+sortedRepr(e.v, depth+1))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case *list, *tuple:
		l, kind := items(v)
		parts := make([]string, len(l))
		for i, x := range l {
			parts[i] = sortedRepr(x, depth+1)
		}
		s := strings.Join(parts, ", ")
		if kind == "list" {
			return "[" + s + "]"
		}
		if len(l) == 1 {
			s += ","
		}
		return "(" + s + ")"
	}
	return repr(v)
}

// wrapChunks splits a line like textwrap: the spaces, the words, and the parts of the
// hyphenated words.
func wrapChunks(s string, hyphens bool) []string {
	r := []rune(s)
	ws := func(i int) bool { return i < len(r) && strings.ContainsRune("\t\n\v\f\r ", r[i]) }
	letter := func(i int) bool {
		return i >= 0 && i < len(r) && isWordChar(r[i]) && !unicode.IsDigit(r[i]) && r[i] != '_'
	}
	wordEnd := func(i int) bool { return i >= 0 && (isWordChar(r[i]) || strings.ContainsRune(`!"'&.,?`, r[i])) }
	dashes := func(i int) int { // the length of an em-dash followed by a word
		n := 0
		for i+n < len(r) && r[i+n] == '-' {
			n++
		}
		if n >= 2 && i+n < len(r) && isWordChar(r[i+n]) {
			return n
		}
		return 0
	}
	hyphen := func(j int) bool { // the word can be cut before j, after its hyphen
		return r[j-1] == '-' && letter(j-2) && (letter(j-3) || j >= 4 && r[j-3] == '-' && letter(j-4)) &&
			letter(j) && (letter(j+1) || j+2 < len(r) && r[j+1] == '-' && letter(j+2))
	}
	var out []string
	for i := 0; i < len(r); {
		j := i
		switch {
		case ws(i):
			for ws(j) {
				j++
			}
		case hyphens && dashes(i) > 0 && wordEnd(i-1):
			j += dashes(i)
		default:
			for j++; j < len(r) && !ws(j); j++ {
				if hyphens && (dashes(j) > 0 && wordEnd(j-1) || j-1 > i && hyphen(j)) {
					break
				}
			}
		}
		out = append(out, string(r[i:j]))
		i = j
	}
	return out
}

// wrapLine is textwrap.wrap.
func wrapLine(s string, width int, long, hyphens bool) []string {
	if width <= 0 {
		raise(valueError, "invalid width %d (must be > 0)", width)
	}
	chunks := wrapChunks(s, hyphens)
	blank := func(c string) bool { return strings.TrimFunc(c, isSpace) == "" }
	var lines []string
	for len(chunks) > 0 {
		var cur []string
		size := 0
		if blank(chunks[0]) && len(lines) > 0 {
			chunks = chunks[1:]
		}
		for len(chunks) > 0 {
			n := utf8.RuneCountInString(chunks[0])
			if size+n > width {
				break
			}
			cur, size, chunks = append(cur, chunks[0]), size+n, chunks[1:]
		}
		if len(chunks) > 0 && utf8.RuneCountInString(chunks[0]) > width {
			if long {
				r := []rune(chunks[0])
				n := max(width-size, 0)
				if hyphens && len(r) > n {
					k := n - 1
					for k > 0 && r[k] != '-' {
						k--
					}
					if k > 0 && strings.Trim(string(r[:k]), "-") != "" {
						n = k + 1
					}
				}
				cur = append(cur, string(r[:n]))
				chunks[0] = string(r[n:])
			} else if len(cur) == 0 {
				cur, chunks = append(cur, chunks[0]), chunks[1:]
			}
		}
		for len(cur) > 0 && blank(cur[len(cur)-1]) {
			cur = cur[:len(cur)-1]
		}
		if len(cur) > 0 {
			lines = append(lines, strings.Join(cur, ""))
		}
	}
	return lines
}

// stripTags is Markup.striptags().
func stripTags(s string) string {
	var b strings.Builder
	pos := 0
	for {
		i := strings.IndexByte(s[pos:], '<')
		if i < 0 {
			break
		}
		start := pos + i
		closing, from := ">", start
		if strings.HasPrefix(s[start:], "<!--") {
			closing, from = "-->", start+4
		}
		end := strings.Index(s[from:], closing)
		if end < 0 {
			break
		}
		b.WriteString(s[pos:start])
		pos = from + end + len(closing)
	}
	b.WriteString(s[pos:])
	return html.UnescapeString(strings.Join(strings.FieldsFunc(b.String(), isSpace), " "))
}

var (
	httpRe = regexp.MustCompile(`(?i)^(?:(?:https?://|www\.)(?:(?:[\w%-]+\.)+)?(?:[a-z]{2,63}|xn--[\w%]{2,59})|(?:[\w%-]{2,63}\.)+(?:com|net|int|edu|gov|org|info|mil)|(?:https?://)(?:(?:[\d]{1,3})(?:\.[\d]{1,3}){3}|\[(?:[\da-f]{0,4}:){2}(?:[\da-f]{0,4}:?){1,6}\]))(?::[\d]{1,5})?(?:[/?#]\S*)?$`)
	mailRe = regexp.MustCompile(`^\S+@\w[\w.-]*\.\w+$`)
	headRe = regexp.MustCompile(`^(?:[(<]|&lt;)+`)
	tailRe = regexp.MustCompile(`(?:[)>.,\n]|&gt;)+$`)
	spcRe  = regexp.MustCompile(`[\s\v]+`)
)

func urlize(f *frame, v any, p params) any {
	limit := int64(-1)
	if x := p.or(0, nil); x != nil {
		limit = toInt(x)
	}
	rel := []string{"noopener"}
	if x := p.or(3, nil); x != nil {
		rel = append(rel, strings.Fields(str(x))...)
	}
	if p.bool(1) {
		rel = append(rel, "nofollow")
	}
	slices.Sort(rel)
	attrs := ` rel="` + string(escape(strings.Join(slices.Compact(rel), " "))) + `"`
	if t := p.or(2, nil); t != nil && truth(t) {
		attrs += ` target="` + string(escape(t)) + `"`
	}
	var schemes []string
	if x := p.or(4, nil); x != nil {
		for s := range all(x) {
			schemes = append(schemes, str(s))
		}
	}
	link := func(href, label string) string { return `<a href="` + href + `"` + attrs + `>` + label + `</a>` }
	trim := func(s string) string {
		if limit >= 0 && int64(utf8.RuneCountInString(s)) > limit {
			return string([]rune(s)[:limit]) + "..."
		}
		return s
	}
	word := func(mid string) string {
		head := headRe.FindString(mid)
		mid = mid[len(head):]
		tail := tailRe.FindString(mid)
		mid = mid[:len(mid)-len(tail)]
		for _, c := range [][2]string{{"(", ")"}, {"<", ">"}, {"&lt;", "&gt;"}} {
			n := strings.Count(mid, c[0])
			if n <= strings.Count(mid, c[1]) {
				continue
			}
			for range min(n, strings.Count(tail, c[1])) {
				i := strings.Index(tail, c[1]) + len(c[1])
				mid, tail = mid+tail[:i], tail[i:]
			}
		}
		switch {
		case httpRe.MatchString(mid):
			href := mid
			if !strings.HasPrefix(mid, "https://") && !strings.HasPrefix(mid, "http://") {
				href = "https://" + mid
			}
			mid = link(href, trim(mid))
		case strings.HasPrefix(mid, "mailto:") && mailRe.MatchString(mid[7:]):
			mid = `<a href="` + mid + `">` + mid[7:] + `</a>`
		case strings.Contains(mid, "@") && !strings.HasPrefix(mid, "www.") && mid[0] != '@' && !strings.Contains(mid, ":") && mailRe.MatchString(mid):
			mid = `<a href="mailto:` + mid + `">` + mid + `</a>`
		default:
			for _, s := range schemes {
				if mid != s && strings.HasPrefix(mid, s) {
					mid = link(mid, mid)
				}
			}
		}
		return head + mid + tail
	}
	s := string(escape(v))
	var b strings.Builder
	pos := 0
	for _, m := range spcRe.FindAllStringIndex(s, -1) {
		b.WriteString(word(s[pos:m[0]]) + s[m[0]:m[1]])
		pos = m[1]
	}
	b.WriteString(word(s[pos:]))
	return f.safe(b.String())
}
