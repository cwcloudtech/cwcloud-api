package mail

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"cwcloud-api/internal/py"
)

// The Markdown of the contact forms: headings, paragraphs and line breaks, bold,
// italic, code, links (http, https and mailto only), lists, quotes, rules and tables.
// The text is escaped first: a message can't inject any HTML of its own.

// maxQuotes limits the nesting of the quotes, whose rendering is recursive.
const maxQuotes = 50

const ws = `[` + py.Space + `]`

var (
	mdCode     = regexp.MustCompile("`([^`]+)`")
	mdLink     = regexp.MustCompile(`\[([^\]]+)\]\(((?:[^()` + py.Space + `]|\([^()` + py.Space + `]*\))+)\)`)
	mdAutolink = regexp.MustCompile(`&lt;((?:https?://|mailto:)[^&` + py.Space + `]+)&gt;`)
	mdSafeURL  = regexp.MustCompile(`(?i)^(https?://|mailto:)`)
	mdStrong   = regexp.MustCompile(`\*\*(.+?)\*\*|__(.+?)__`)
	mdKept     = regexp.MustCompile("\x00(\\p{Nd}+)\x00")
	mdHeading  = regexp.MustCompile(`^(#{1,6})` + ws + `+(.*?)` + ws + `*#*` + ws + `*$`)
	mdUList    = regexp.MustCompile(`^` + ws + `*[-*+]` + ws + `+(.*)$`)
	mdOList    = regexp.MustCompile(`^` + ws + `*\p{Nd}+[.)]` + ws + `+(.*)$`)
	mdTableSep = regexp.MustCompile(`^` + ws + `*\|?` + ws + `*:?-{3,}:?` + ws + `*(\|` + ws + `*:?-{3,}:?` + ws + `*)*\|?` + ws + `*$`)
)

func isWord(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r) }

// emphasis renders *text* and _text_: the marks stick to the text inside, and aren't in
// the middle of a word.
func emphasis(s string) string {
	var out strings.Builder
	before := rune(-1)
	// a mark which has no closing one has none further either
	unclosed := map[rune]bool{}
	for i := 0; i < len(s); {
		c, size := utf8.DecodeRuneInString(s[i:])
		if (c == '*' || c == '_') && !unclosed[c] && (before < 0 || (!isWord(before) && before != c)) {
			if next, _ := utf8.DecodeRuneInString(s[i+1:]); i+1 < len(s) && !py.IsSpace(next) {
				if end := closing(s, i+1, s[i]); end > 0 {
					out.WriteString("<em>" + s[i+1:end] + "</em>")
					i, before = end+1, c
					continue
				}
				unclosed[c] = true
			}
		}
		out.WriteString(s[i : i+size])
		i, before = i+size, c
	}
	return out.String()
}

// closing is the position of the mark which ends an emphasis whose text starts at from.
func closing(s string, from int, mark byte) int {
	previous, size := utf8.DecodeRuneInString(s[from:])
	for i := from + size; i < len(s); {
		if s[i] == mark && !py.IsSpace(previous) {
			if after, n := utf8.DecodeRuneInString(s[i+1:]); n == 0 || !isWord(after) {
				return i
			}
		}
		previous, size = utf8.DecodeRuneInString(s[i:])
		i += size
	}
	return 0
}

func inline(text string) string {
	codes := []string{}
	html := mdCode.ReplaceAllStringFunc(py.EscapeHTML(text), func(m string) string {
		codes = append(codes, "<code>"+m[1:len(m)-1]+"</code>")
		return fmt.Sprintf("\x00%d\x00", len(codes)-1)
	})
	html = mdLink.ReplaceAllStringFunc(html, func(m string) string {
		g := mdLink.FindStringSubmatch(m)
		if !mdSafeURL.MatchString(g[2]) {
			return g[1]
		}
		return `<a href="` + g[2] + `">` + g[1] + `</a>`
	})
	html = mdAutolink.ReplaceAllString(html, `<a href="${1}">${1}</a>`)
	html = mdStrong.ReplaceAllString(html, "<strong>${1}${2}</strong>")
	html = emphasis(html)
	return mdKept.ReplaceAllStringFunc(html, func(m string) string {
		if n, err := strconv.Atoi(strings.Trim(m, "\x00")); err == nil && n < len(codes) {
			return codes[n]
		}
		return ""
	})
}

func isRule(line string) bool {
	mark, n := rune(0), 0
	for _, r := range line {
		switch {
		case py.IsSpace(r):
		case mark == 0 && strings.ContainsRune("-*_", r), mark == r && mark != 0:
			mark = r
			n++
		default:
			return false
		}
	}
	return n >= 3
}

func tableCells(line string) []string {
	line = strings.TrimSuffix(strings.TrimPrefix(py.Strip(line), "|"), "|")
	cells, start := []string{}, 0
	for i := range len(line) {
		if line[i] == '|' && (i == 0 || line[i-1] != '\\') {
			cells = append(cells, py.Strip(line[start:i]))
			start = i + 1
		}
	}
	return append(cells, py.Strip(line[start:]))
}

func tableRow(line, tag string) string {
	var b strings.Builder
	for _, c := range tableCells(line) {
		b.WriteString("<" + tag + ">" + inline(c) + "</" + tag + ">")
	}
	return b.String()
}

// MarkdownToHTML renders a Markdown text, escaped.
func MarkdownToHTML(text string) string { return markdownToHTML(text, 0) }

func markdownToHTML(text string, depth int) string {
	lines := strings.Split(strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n"), "\n")
	out, paragraph := []string{}, []string{}
	flush := func() {
		if len(paragraph) > 0 {
			out = append(out, "<p>"+strings.Join(paragraph, "<br />")+"</p>")
			paragraph = nil
		}
	}
	isFence := func(l string) bool { return strings.HasPrefix(py.Strip(l), "```") }
	quoted := func(l string) (string, bool) {
		return strings.CutPrefix(strings.TrimLeftFunc(l, py.IsSpace), ">")
	}
	for i := 0; i < len(lines); {
		line := lines[i]
		if isFence(line) {
			flush()
			start := i + 1
			for i++; i < len(lines) && !isFence(lines[i]); i++ {
			}
			out = append(out, "<pre><code>"+py.EscapeHTML(strings.Join(lines[start:i], "\n"))+"</code></pre>")
			i++
			continue
		}
		if py.IsBlank(line) {
			flush()
			i++
			continue
		}
		if h := mdHeading.FindStringSubmatch(line); h != nil {
			flush()
			out = append(out, fmt.Sprintf("<h%d>%s</h%d>", len(h[1]), inline(h[2]), len(h[1])))
			i++
			continue
		}
		if isRule(line) {
			flush()
			out = append(out, "<hr />")
			i++
			continue
		}
		if strings.Contains(line, "|") && i+1 < len(lines) && mdTableSep.MatchString(lines[i+1]) {
			flush()
			var rows strings.Builder
			for i += 2; i < len(lines) && strings.Contains(lines[i], "|"); i++ {
				rows.WriteString("<tr>" + tableRow(lines[i], "td") + "</tr>")
			}
			out = append(out, "<table><thead><tr>"+tableRow(line, "th")+"</tr></thead><tbody>"+rows.String()+"</tbody></table>")
			continue
		}
		if _, ok := quoted(line); ok && depth < maxQuotes {
			flush()
			quote := []string{}
			for ; i < len(lines); i++ {
				q, ok := quoted(lines[i])
				if !ok {
					break
				}
				quote = append(quote, strings.TrimLeftFunc(q, py.IsSpace))
			}
			out = append(out, "<blockquote>"+markdownToHTML(strings.Join(quote, "\n"), depth+1)+"</blockquote>")
			continue
		}
		pattern, tag := mdUList, "ul"
		if !pattern.MatchString(line) {
			pattern, tag = mdOList, "ol"
		}
		if pattern.MatchString(line) {
			flush()
			var items strings.Builder
			for ; i < len(lines); i++ {
				item := pattern.FindStringSubmatch(lines[i])
				if item == nil {
					break
				}
				items.WriteString("<li>" + inline(item[1]) + "</li>")
			}
			out = append(out, "<"+tag+">"+items.String()+"</"+tag+">")
			continue
		}
		paragraph = append(paragraph, inline(py.Strip(line)))
		i++
	}
	flush()
	return strings.Join(out, "\n")
}
