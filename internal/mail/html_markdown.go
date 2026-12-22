package mail

import (
	"fmt"
	"html"
	"regexp"
	"strconv"
	"strings"

	"cwcloud-api/internal/py"
)

// The HTML messages (i.e. those sent by a website through a contact form) turned into
// Markdown. The unknown tags keep their text; the scripts, styles and comments are
// dropped.

var (
	htmlTag     = regexp.MustCompile(`(?i)<` + ws + `*/?` + ws + `*(p|br|div|span|a|b|strong|i|em|u|ul|ol|li|h[1-6]|table|tr|td|th|img|blockquote|pre|code|hr|html|body|font|center|section|article)(?:[^>` + py.Word + `][^>]*)?>`)
	spaces      = regexp.MustCompile(ws + `+`)
	emptyLink   = regexp.MustCompile(`\[` + ws + `*\]\(([^)]*)\)`)
	emptyStrong = regexp.MustCompile(`\*\*` + ws + `*\*\*`)
	listItem    = regexp.MustCompile(`^` + ws + `+([-*]|\p{Nd}+\.) `)
	blankLines  = regexp.MustCompile(`\n{3,}`)
	mdBlocks    = set("p div section article header footer center table form address main nav aside figure")
	mdSkipped   = set("script style head title noscript template svg iframe object")
	cdataTags   = set("script style xmp iframe noembed noframes")
	rcdataTags  = set("textarea title")
)

func set(names string) map[string]bool {
	m := map[string]bool{}
	for _, n := range strings.Fields(names) {
		m[n] = true
	}
	return m
}

func isHTML(text string) bool { return htmlTag.MatchString(text) }

// ToMarkdown converts an HTML message to Markdown, any other one is left as it is.
func ToMarkdown(message string) string {
	if !isHTML(message) {
		return message
	}
	w := &markdownWriter{}
	parseHTML(message, w)
	return tidy(unescape(strings.Join(w.out, "")))
}

func tidy(md string) string {
	md = emptyLink.ReplaceAllString(md, "<${1}>")
	md = emptyStrong.ReplaceAllString(md, "")
	lines := strings.Split(md, "\n")
	for i, l := range lines {
		if !strings.HasSuffix(l, "  ") || py.IsBlank(l) {
			l = strings.TrimRightFunc(l, py.IsSpace)
		}
		if !listItem.MatchString(l) {
			l = strings.TrimLeft(l, " ")
		}
		lines[i] = l
	}
	return py.Strip(blankLines.ReplaceAllString(strings.Join(lines, "\n"), "\n\n"))
}

type mdList struct {
	ordered bool
	n       int
}

type markdownWriter struct {
	out   []string
	skip  int
	lists []*mdList
	links []string
	pre   int
	inRow bool
	// cells are the positions in out where the cells of the row start
	cells []int
	rows  int
}

func (w *markdownWriter) write(s string) { w.out = append(w.out, s) }

func isHeading(tag string) bool {
	return len(tag) == 2 && tag[0] == 'h' && tag[1] >= '1' && tag[1] <= '6'
}

func (w *markdownWriter) start(tag string, attrs map[string]string) {
	if mdSkipped[tag] {
		w.skip++
		return
	}
	if w.skip > 0 {
		return
	}
	switch {
	case mdBlocks[tag]:
		w.write("\n\n")
		if tag == "table" {
			w.rows = 0
		}
	case tag == "br":
		if w.pre > 0 {
			w.write("\n")
		} else {
			w.write("  \n")
		}
	case tag == "hr":
		w.write("\n\n---\n\n")
	case isHeading(tag):
		w.write("\n\n" + strings.Repeat("#", int(tag[1]-'0')) + " ")
	case tag == "b" || tag == "strong":
		w.write("**")
	case tag == "i" || tag == "em":
		w.write("_")
	case tag == "code" && w.pre == 0:
		w.write("`")
	case tag == "pre":
		w.pre++
		w.write("\n\n```\n")
	case tag == "blockquote":
		w.write("\n\n> ")
	case tag == "ul" || tag == "ol":
		w.lists = append(w.lists, &mdList{ordered: tag == "ol"})
		w.write("\n")
	case tag == "li":
		bullet := "-"
		if n := len(w.lists); n > 0 && w.lists[n-1].ordered {
			w.lists[n-1].n++
			bullet = strconv.Itoa(w.lists[n-1].n) + "."
		}
		w.write("\n" + strings.Repeat("  ", max(len(w.lists)-1, 0)) + bullet + " ")
	case tag == "a":
		w.links = append(w.links, attrs["href"])
		w.write("[")
	case tag == "img":
		if attrs["src"] != "" {
			w.write(fmt.Sprintf("![%s](%s)", attrs["alt"], attrs["src"]))
		}
	case tag == "tr":
		w.cells, w.inRow = nil, true
	case (tag == "td" || tag == "th") && w.inRow:
		w.cells = append(w.cells, len(w.out))
	}
}

func (w *markdownWriter) end(tag string) {
	if mdSkipped[tag] {
		w.skip = max(w.skip-1, 0)
		return
	}
	if w.skip > 0 {
		return
	}
	switch {
	case mdBlocks[tag] || tag == "blockquote" || isHeading(tag):
		w.write("\n\n")
	case tag == "b" || tag == "strong":
		w.write("**")
	case tag == "i" || tag == "em":
		w.write("_")
	case tag == "code" && w.pre == 0:
		w.write("`")
	case tag == "pre":
		w.pre = max(w.pre-1, 0)
		w.write("\n```\n\n")
	case tag == "ul" || tag == "ol":
		if n := len(w.lists); n > 0 {
			w.lists = w.lists[:n-1]
		}
		w.write("\n\n")
	case tag == "a":
		href := ""
		if n := len(w.links); n > 0 {
			href, w.links = w.links[n-1], w.links[:n-1]
		}
		scheme := strings.ToLower(py.Strip(href))
		if href != "" && !strings.HasPrefix(scheme, "javascript:") && !strings.HasPrefix(scheme, "data:") {
			w.write("](" + href + ")")
		} else {
			w.write("]")
		}
	case tag == "tr" && w.inRow:
		w.endRow()
	}
}

func (w *markdownWriter) endRow() {
	cells := make([]string, len(w.cells))
	for i, from := range w.cells {
		to := len(w.out)
		if i+1 < len(w.cells) {
			to = w.cells[i+1]
		}
		cell := py.Strip(spaces.ReplaceAllString(strings.Join(w.out[from:to], ""), " "))
		cells[i] = strings.ReplaceAll(cell, "|", `\|`)
	}
	if len(cells) > 0 {
		w.out = w.out[:w.cells[0]]
		w.write("\n| " + strings.Join(cells, " | ") + " |")
		if w.rows == 0 {
			w.write("\n|" + strings.Repeat(" --- |", len(cells)))
		}
		w.rows++
	}
	w.cells, w.inRow = nil, false
}

func (w *markdownWriter) data(s string) {
	if w.skip > 0 {
		return
	}
	if w.pre == 0 {
		s = spaces.ReplaceAllString(s, " ")
	}
	w.write(s)
}

// parseHTML is a tolerant tokenizer following the rules of Python's html.parser, on
// which the content of the existing tickets depends.
func parseHTML(s string, w *markdownWriter) {
	raw, escapable := "", true // the element whose content is raw text, if any
	text := func(t string) {
		if escapable {
			t = unescape(t)
		}
		w.data(t)
	}
	i := 0
	for i < len(s) {
		j := strings.IndexByte(s[i:], '<')
		if raw != "" {
			j = rawEnd(s[i:], raw)
		}
		if j < 0 {
			break
		}
		if j > 0 {
			text(s[i : i+j])
			i += j
		}
		rest := s[i:]
		n := -1
		switch {
		case len(rest) > 1 && isAlpha(rest[1]):
			n = tagEnd(s, i+1) - i
			if n < 0 {
				return // an unfinished tag is dropped
			}
			tag, attrs, selfClosing, ok := startTag(s, i, i+n)
			switch {
			case !ok:
				w.data(rest[:n])
			case selfClosing:
				w.start(tag, attrs)
				w.end(tag)
			default:
				w.start(tag, attrs)
				if cdataTags[tag] || rcdataTags[tag] || tag == "plaintext" {
					raw, escapable = tag, rcdataTags[tag]
				}
			}
		case strings.HasPrefix(rest, "</"):
			switch {
			case len(rest) == 2:
				w.data("</")
				return
			case strings.IndexByte(rest, '>') < 0:
				return
			case !isAlpha(rest[2]):
				n = strings.IndexByte(rest, '>') + 1
			default:
				if n = tagEnd(s, i+2) - i; n < 0 {
					return
				}
				name, _ := tagName(s, i+2)
				w.end(strings.ToLower(name))
				raw, escapable = "", true
			}
		case strings.HasPrefix(rest, "<!--"):
			n = commentEnd(rest)
		case strings.HasPrefix(rest, "<![CDATA["):
			if n = strings.Index(rest[9:], "]]>"); n >= 0 {
				n += 12
			}
		case strings.HasPrefix(rest, "<!"), strings.HasPrefix(rest, "<?"):
			if n = strings.IndexByte(rest[2:], '>'); n >= 0 {
				n += 3
			}
		default:
			w.data("<")
			n = 1
		}
		if n < 0 {
			return
		}
		i += n
	}
	if i < len(s) {
		text(s[i:])
	}
}

func isAlpha(c byte) bool { return c|0x20 >= 'a' && c|0x20 <= 'z' }

func isTagSpace(c byte) bool { return c == ' ' || (c >= '\t' && c <= '\r' && c != '\v') }

// rawEnd is where the content of a raw element ends, -1 when it doesn't.
func rawEnd(s, tag string) int {
	if tag == "plaintext" {
		return -1
	}
	for from := 0; ; {
		i := strings.Index(s[from:], "</")
		if i < 0 {
			return -1
		}
		i += from
		if end := i + 2 + len(tag); end < len(s) && asciiEqualFold(s[i+2:end], tag) && (isTagSpace(s[end]) || s[end] == '/' || s[end] == '>') {
			return i
		}
		from = i + 2
	}
}

func asciiEqualFold(a, lower string) bool {
	for i := range len(lower) {
		c := a[i]
		if c >= 'A' && c <= 'Z' {
			c |= 0x20
		}
		if c != lower[i] {
			return false
		}
	}
	return true
}

func commentEnd(rest string) int {
	for _, abrupt := range []string{"<!-->", "<!--->"} {
		if strings.HasPrefix(rest, abrupt) {
			return len(abrupt)
		}
	}
	for i := 4; i < len(rest); i++ {
		if strings.HasPrefix(rest[i:], "-->") {
			return i + 3
		}
		if strings.HasPrefix(rest[i:], "--!>") {
			return i + 4
		}
	}
	return -1
}

func tagName(s string, i int) (string, int) {
	j := i
	for j < len(s) && !isTagSpace(s[j]) && s[j] != '/' && s[j] != '>' {
		j++
	}
	return s[i:j], j
}

// attribute reads the attribute at i, which ends before next.
func attribute(s string, i int) (name, value string, next int, ok bool) {
	if i >= len(s) || isTagSpace(s[i]) || s[i] == '/' || s[i] == '>' {
		return "", "", i, false
	}
	if p := s[i-1]; !isTagSpace(p) && p != '/' && p != '\'' && p != '"' {
		return "", "", i, false
	}
	j := i + 1
	for j < len(s) && !isTagSpace(s[j]) && s[j] != '/' && s[j] != '>' && s[j] != '=' {
		j++
	}
	name = strings.ToLower(s[i:j])
	eq := skipSpaces(s, j)
	if eq >= len(s) || s[eq] != '=' {
		return name, "", j, true
	}
	k := skipSpaces(s, eq+1)
	if k < len(s) && (s[k] == '\'' || s[k] == '"') {
		if end := strings.IndexByte(s[k+1:], s[k]); end >= 0 {
			return name, unescapeAttr(s[k+1 : k+1+end]), k + end + 2, true
		}
		if k > eq+1 {
			// the quote isn't closed: an empty value, then another attribute
			return name, "", eq + 1, true
		}
		return name, "", j, true
	}
	end := k
	for end < len(s) && !isTagSpace(s[end]) && s[end] != '>' {
		end++
	}
	return name, unescapeAttr(s[k:end]), end, true
}

func skipSpaces(s string, i int) int {
	for i < len(s) && isTagSpace(s[i]) {
		i++
	}
	return i
}

// tagEnd is the end of the tag whose name is at i, -1 when it's unfinished.
func tagEnd(s string, i int) int {
	_, j := tagName(s, i)
	for {
		for j < len(s) && (isTagSpace(s[j]) || s[j] == '/') {
			j++
		}
		_, _, next, ok := attribute(s, j)
		if !ok {
			break
		}
		j = next
	}
	if j < len(s) && s[j] == '>' {
		return j + 1
	}
	return -1
}

func startTag(s string, i, end int) (tag string, attrs map[string]string, selfClosing, ok bool) {
	gap := func(k int) int {
		for k < len(s) && (isTagSpace(s[k]) || (s[k] == '/' && !strings.HasPrefix(s[k+1:], ">"))) {
			k++
		}
		return k
	}
	tag, k := tagName(s, i+1)
	attrs = map[string]string{}
	for k = gap(k); k < end; k = gap(k) {
		name, value, next, found := attribute(s, k)
		if !found {
			break
		}
		attrs[name] = value
		k = next
	}
	closing := py.Strip(s[min(k, end):end])
	return strings.ToLower(tag), attrs, closing == "/>", closing == "/>" || closing == ">"
}

var (
	charRef     = regexp.MustCompile(`&(#[0-9]+;?|#[xX][0-9a-fA-F]+;?|[^\t\n\f <&#;]{1,32};?)`)
	attrCharRef = regexp.MustCompile(`&(#[0-9]+|#[xX][0-9a-fA-F]+|[a-zA-Z][a-zA-Z0-9]*)[;=]?`)
)

// entity is the HTML 5 entity of that very name, which may end with a semicolon.
func entity(name string) (string, bool) {
	r := html.UnescapeString("&" + name)
	if strings.HasSuffix(name, ";") {
		return r, name == "semi;" || !strings.HasSuffix(r, ";")
	}
	return r, len([]rune(r)) == 1 && len(name) > 1
}

func unescape(s string) string {
	if !strings.Contains(s, "&") {
		return s
	}
	return charRef.ReplaceAllStringFunc(s, func(m string) string {
		name := m[1:]
		if name[0] == '#' {
			return numericRef(strings.TrimSuffix(name[1:], ";"))
		}
		if r, ok := entity(name); ok {
			return r
		}
		// the longest known prefix
		runes := []rune(name)
		for x := len(runes) - 1; x > 1; x-- {
			if r, ok := entity(string(runes[:x])); ok {
				return r + string(runes[x:])
			}
		}
		return m
	})
}

func numericRef(digits string) string {
	base := 10
	if digits[0] == 'x' || digits[0] == 'X' {
		digits, base = digits[1:], 16
	}
	n, err := strconv.ParseInt(digits, base, 32)
	switch {
	case err != nil, n == 0, n > 0x10ffff, n >= 0xd800 && n <= 0xdfff:
		return "\ufffd"
	case n >= 0x80 && n <= 0x9f:
		// those of Windows-1252, as the browsers do
		return html.UnescapeString(fmt.Sprintf("&#%d;", n))
	case n < 9, n == 0xb, n >= 0xe && n < 0x20, n == 0x7f, n >= 0xfdd0 && n <= 0xfdef, n&0xfffe == 0xfffe:
		return ""
	}
	return string(rune(n))
}

func unescapeAttr(s string) string {
	if !strings.Contains(s, "&") {
		return s
	}
	return attrCharRef.ReplaceAllStringFunc(s, func(m string) string {
		if m[1] == '#' {
			return unescape(m)
		}
		if r, ok := entity(m[1:]); ok && !strings.HasSuffix(m, "=") {
			return r
		}
		return m
	})
}
