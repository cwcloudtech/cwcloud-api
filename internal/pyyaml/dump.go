package pyyaml

import (
	"fmt"
	"sort"
	"strings"

	"cwcloud-api/internal/py"
)

const width = 80

// Dump writes a value decoded from JSON like yaml.safe_dump: sorted keys, block style.
func Dump(v any) string {
	e := &emitter{whitespace: true, indention: true}
	e.node(v, -1, false, false)
	if e.column > 0 {
		e.lineBreak("\n")
	}
	if e.openEnded {
		e.b.WriteString("...\n")
	}
	return e.b.String()
}

type emitter struct {
	b                     strings.Builder
	column, indent        int
	whitespace, indention bool
	openEnded             bool
}

func (e *emitter) node(v any, indent int, inMapping, key bool) {
	root := indent < 0 && !key
	switch t := v.(type) {
	case py.Dict:
		o := py.Obj{}
		for k, x := range t {
			o = append(o, py.KV{K: k, V: x})
		}
		e.mapping(o, indent)
	case py.Obj:
		e.mapping(t, indent)
	case []any:
		if len(t) == 0 {
			e.indicator("[", true, true, false)
			e.indicator("]", false, false, false)
			return
		}
		inner := max(indent, 0)
		if indent >= 0 && !(inMapping && !e.indention) {
			inner = indent + 2
		}
		for _, x := range t {
			e.newLine(inner)
			e.indicator("-", true, false, true)
			e.node(x, inner, false, false)
		}
	default:
		// a scalar is indented more than its parent
		e.indent = indent + 2
		if root {
			e.indent = 2
		}
		e.scalar(v, root, key)
	}
}

func (e *emitter) mapping(o py.Obj, indent int) {
	if len(o) == 0 {
		e.indicator("{", true, true, false)
		e.indicator("}", false, false, false)
		return
	}
	o = append(py.Obj{}, o...)
	sort.SliceStable(o, func(i, j int) bool { return o[i].K < o[j].K })
	inner := 0
	if indent >= 0 {
		inner = indent + 2
	}
	for _, kv := range o {
		e.newLine(inner)
		a := analyze([]rune(kv.K))
		if simple := len([]rune(kv.K))+len("!!str") < 128 && !a.empty && !a.multiline; simple {
			e.node(kv.K, inner, true, true)
			e.indicator(":", false, false, false)
		} else {
			e.indicator("?", true, false, true)
			e.node(kv.K, inner, true, false)
			e.newLine(inner)
			e.indicator(":", true, false, true)
		}
		e.node(kv.V, inner, true, false)
	}
}

func (e *emitter) scalar(v any, root, key bool) {
	text, tag := "", "!!str"
	switch t := v.(type) {
	case nil:
		text, tag = "null", ""
	case bool:
		text, tag = strings.ToLower(py.Str(t)), ""
	case string:
		text = t
	case float64:
		tag = ""
		switch text = strings.ToLower(py.Float(t)); {
		case text == "nan":
			text = ".nan"
		case strings.HasSuffix(text, "inf"):
			text = strings.Replace(text, "inf", ".inf", 1)
		case !strings.Contains(text, "."):
			text = strings.Replace(text, "e", ".0e", 1)
		}
	default:
		text, tag = py.Str(t), ""
	}
	r := []rune(text)
	a := analyze(r)
	switch implicit := tag == "" || tagOf(text) == "!!str"; {
	case implicit && !(key && (a.empty || a.multiline)) && a.plain:
		e.plain(r, root, !key)
	case a.single && !(key && a.multiline):
		e.single(r, !key)
	default:
		e.double(r, !key)
	}
}

type analysis struct{ empty, multiline, plain, single bool }

func isBreak(c rune) bool { return c == '\n' || c == 0x85 || c == 0x2028 || c == 0x2029 }

func isBlank(c rune) bool {
	return c == 0 || c == ' ' || c == '\t' || c == '\r' || isBreak(c)
}

// analyze tells which styles can write the text.
func analyze(s []rune) analysis {
	if len(s) == 0 {
		return analysis{empty: true, plain: true, single: true}
	}
	text := string(s)
	indicators := strings.HasPrefix(text, "---") || strings.HasPrefix(text, "...")
	var breaks, special, edges, breakSpace, spaceBreak, previousSpace, previousBreak bool
	for i, c := range s {
		followed := i+1 >= len(s) || isBlank(s[i+1])
		if i == 0 {
			indicators = indicators || strings.ContainsRune("#,[]{}&*!|>'\"%@`", c) || strings.ContainsRune("?:-", c) && followed
		} else {
			indicators = indicators || c == ':' && followed || c == '#' && isBlank(s[i-1])
		}
		breaks = breaks || isBreak(c)
		special = special || c != '\n' && (c < 0x20 || c > 0x7e) // everything but ASCII is escaped
		edge := i == 0 || i == len(s)-1
		switch {
		case c == ' ':
			edges = edges || edge
			breakSpace = breakSpace || previousBreak
			previousSpace, previousBreak = true, false
		case isBreak(c):
			edges = edges || edge
			spaceBreak = spaceBreak || previousSpace
			previousSpace, previousBreak = false, true
		default:
			previousSpace, previousBreak = false, false
		}
	}
	quoted := spaceBreak || special
	return analysis{
		multiline: breaks,
		plain:     !edges && !breakSpace && !quoted && !breaks && !indicators,
		single:    !breakSpace && !quoted,
	}
}

func (e *emitter) write(s string) {
	e.b.WriteString(s)
	e.column += len([]rune(s))
}

func (e *emitter) indicator(s string, needWhitespace, whitespace, indention bool) {
	if !e.whitespace && needWhitespace {
		s = " " + s
	}
	e.whitespace = whitespace
	e.indention = e.indention && indention
	e.openEnded = false
	e.write(s)
}

func (e *emitter) lineBreak(s string) {
	e.whitespace, e.indention, e.column = true, true, 0
	e.b.WriteString(s)
}

func (e *emitter) newLine(indent int) {
	if !e.indention || e.column > indent || e.column == indent && !e.whitespace {
		e.lineBreak("\n")
	}
	if e.column < indent {
		e.whitespace = true
		e.write(strings.Repeat(" ", indent-e.column))
	}
}

func (e *emitter) plain(s []rune, root, split bool) {
	e.openEnded = root
	if len(s) == 0 {
		return
	}
	if !e.whitespace {
		e.write(" ")
	}
	e.whitespace, e.indention = false, false
	e.words(s, split, false, func() {
		e.newLine(e.indent)
		e.whitespace, e.indention = false, false
	})
}

func (e *emitter) single(s []rune, split bool) {
	e.indicator("'", true, false, false)
	e.words(s, split, true, func() { e.newLine(e.indent) })
	e.indicator("'", false, false, false)
}

// words writes the text, and folds the long lines on a single space.
func (e *emitter) words(s []rune, split, quoted bool, fold func()) {
	for i := 0; i < len(s); {
		start := i
		switch {
		case s[i] == ' ':
			for i < len(s) && s[i] == ' ' {
				i++
			}
			if start+1 == i && e.column > width && split && (!quoted || start != 0 && i != len(s)) {
				fold()
			} else {
				e.write(string(s[start:i]))
			}
		case isBreak(s[i]):
			if s[i] == '\n' {
				e.lineBreak("\n")
			}
			for ; i < len(s) && isBreak(s[i]); i++ {
				e.lineBreak(string(s[i]))
			}
			e.newLine(e.indent)
		case quoted && s[i] == '\'':
			e.write("''")
			i++
		default:
			for i < len(s) && s[i] != ' ' && !isBreak(s[i]) && !(quoted && s[i] == '\'') {
				i++
			}
			e.write(string(s[start:i]))
		}
	}
}

var escapes = map[rune]string{
	0: "0", 7: "a", 8: "b", 9: "t", 10: "n", 11: "v", 12: "f", 13: "r", 27: "e", '"': `"`, '\\': `\`, 0x85: "N", 0xa0: "_", 0x2028: "L", 0x2029: "P",
}

func (e *emitter) double(s []rune, split bool) {
	e.indicator(`"`, true, false, false)
	start := 0
	for end := 0; end <= len(s); end++ {
		c := rune(-1)
		if end < len(s) {
			c = s[end]
		}
		if c == -1 || c == '"' || c == '\\' || c < 0x20 || c > 0x7e {
			if start < end {
				e.write(string(s[start:end]))
				start = end
			}
			if c != -1 {
				if x, ok := escapes[c]; ok {
					e.write(`\` + x)
				} else if c <= 0xff {
					e.write(fmt.Sprintf(`\x%02X`, c))
				} else if c <= 0xffff {
					e.write(fmt.Sprintf(`\u%04X`, c))
				} else {
					e.write(fmt.Sprintf(`\U%08X`, c))
				}
				start = end + 1
			}
		}
		if 0 < end && end < len(s)-1 && (c == ' ' || start >= end) && e.column+(end-start) > width && split {
			if start < end {
				e.write(string(s[start:end]) + `\`)
				start = end
			} else {
				e.write(`\`)
			}
			e.newLine(e.indent)
			e.whitespace, e.indention = false, false
			if s[start] == ' ' {
				e.write(`\`)
			}
		}
	}
	e.indicator(`"`, false, false, false)
}
