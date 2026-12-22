package jinja

import (
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A token of a template. The kinds are data, variable_begin, variable_end,
// block_begin, block_end, name, string, number, eof and the operators themselves.
type token struct {
	kind string
	text string
	val  any
	line int
}

func (t token) String() string {
	switch t.kind {
	case "name", "string", "number":
		if t.kind == "number" {
			return str(t.val)
		}
		return t.text
	case "variable_end":
		return "end of print statement"
	case "block_end":
		return "end of statement block"
	case "variable_begin":
		return "begin of print statement"
	case "block_begin":
		return "begin of statement block"
	case "eof":
		return "end of template"
	case "data":
		return "template data / text"
	}
	return t.kind
}

var (
	rawBeginRe = regexp.MustCompile(`^\{%([-+]?)[\s\v]*raw[\s\v]*(?:-%\}[\s\v]*|%\})`)
	rawEndRe   = regexp.MustCompile(`\{%([-+]?)[\s\v]*endraw[\s\v]*(\+%\}|-%\}[\s\v]*|%\})`)
	floatRe    = regexp.MustCompile(`^(?:(?:\d+_)*\d+(?:(?:\.(?:\d+_)*\d+)?[eE][+\-]?(?:\d+_)*\d+|\.(?:\d+_)*\d+))`)
	intRe      = regexp.MustCompile(`^(?i:0b(?:_?[0-1])+|0o(?:_?[0-7])+|0x(?:_?[\da-f])+|[1-9](?:_?\d)*|0(?:_?0)*)`)
	operators  = []string{"//", "**", "==", "!=", ">=", "<=", "+", "-", "/", "*", "%", "~", "[", "]", "(", ")", "{", "}", ">", "<", "=", ".", ":", "|", ",", ";"}
	newlines   = strings.NewReplacer("\r\n", "\n", "\r", "\n")
)

// tokenize splits a source like the lexer of jinja2: the whitespace control is
// applied here.
func tokenize(src string, o Options) []token {
	src = newlines.Replace(src)
	if !o.KeepTrailingNewline {
		src = strings.TrimSuffix(src, "\n")
	}
	var out []token
	pos, line, lineStart := 0, 1, true
	add := func(kind, text string, val any) { out = append(out, token{kind, text, val, line}) }
	advance := func(end int) {
		line += strings.Count(src[pos:end], "\n")
		if end > pos {
			lineStart = src[end-1] == '\n'
		}
		pos = end
	}
	// data adds the text before a tag
	data := func(text, sign string, variable bool) {
		if sign == "-" {
			text = strings.TrimRightFunc(text, isSpace)
		} else if sign != "+" && o.LstripBlocks && !variable {
			l := strings.LastIndexByte(text, '\n') + 1
			if (l > 0 || lineStart) && strings.TrimFunc(text[l:], isSpace) == "" {
				text = text[:l]
			}
		}
		if text != "" {
			add("data", text, nil)
		}
	}
	// blockEnd is the end of the closing marker found at i
	blockEnd := func(i int, sign string) int {
		if sign == "-" {
			for i < len(src) {
				r, n := utf8.DecodeRuneInString(src[i:])
				if !isSpace(r) {
					break
				}
				i += n
			}
		} else if sign != "+" && o.TrimBlocks && i < len(src) && src[i] == '\n' {
			i++
		}
		return i
	}
	for pos < len(src) {
		i := pos
		for {
			j := strings.IndexByte(src[i:], '{')
			if j < 0 || i+j+1 >= len(src) {
				i = len(src)
				break
			}
			i += j
			if c := src[i+1]; c == '{' || c == '%' || c == '#' {
				break
			}
			i++
		}
		if i == len(src) {
			add("data", src[pos:], nil)
			break
		}
		if src[i+1] == '%' {
			if m := rawBeginRe.FindStringSubmatchIndex(src[i:]); m != nil {
				data(src[pos:i], src[i+m[2]:i+m[3]], false)
				advance(i + m[1])
				e := rawEndRe.FindStringSubmatchIndex(src[pos:])
				if e == nil {
					raise(syntaxError, "Missing end of raw directive")
				}
				data(src[pos:pos+e[0]], src[pos+e[2]:pos+e[3]], false)
				end := pos + e[1]
				if src[pos+e[4]] == '%' {
					end = blockEnd(end, "")
				}
				advance(end)
				continue
			}
		}
		kind, start := src[i+1], i+2
		sign := ""
		if start < len(src) && (src[start] == '-' || src[start] == '+') {
			sign = src[start : start+1]
			start++
		}
		data(src[pos:i], sign, kind == '{')
		advance(start)
		if kind == '#' {
			j := strings.Index(src[pos:], "#}")
			if j < 0 {
				raise(syntaxError, "Missing end of comment tag")
			}
			sign := ""
			if j > 0 && (src[pos+j-1] == '-' || src[pos+j-1] == '+') {
				sign = src[pos+j-1 : pos+j]
			}
			advance(blockEnd(pos+j+2, sign))
			continue
		}
		name, closing := "variable", "}}"
		if kind == '%' {
			name, closing = "block", "%}"
		}
		add(name+"_begin", "", nil)
		var stack []byte
		for closed := false; !closed; {
			if pos >= len(src) {
				break
			}
			rest := src[pos:]
			r, size := utf8.DecodeRuneInString(rest)
			switch {
			case len(stack) == 0 && strings.HasPrefix(rest, "-"+closing):
				add(name+"_end", "", nil)
				advance(blockEnd(pos+3, "-"))
				closed = true
			case len(stack) == 0 && kind == '%' && strings.HasPrefix(rest, "+"+closing):
				add(name+"_end", "", nil)
				advance(pos + 3)
				closed = true
			case len(stack) == 0 && strings.HasPrefix(rest, closing):
				add(name+"_end", "", nil)
				end := pos + 2
				if kind == '%' {
					end = blockEnd(end, "")
				}
				advance(end)
				closed = true
			case isSpace(r):
				advance(pos + size)
			case r >= '0' && r <= '9':
				n := len(floatRe.FindString(rest))
				if n > 0 && (pos == 0 || src[pos-1] != '.') {
					f, _ := strconv.ParseFloat(strings.ReplaceAll(rest[:n], "_", ""), 64)
					add("number", "", f)
				} else {
					n = len(intRe.FindString(rest))
					b, _ := new(big.Int).SetString(strings.ReplaceAll(rest[:n], "_", ""), 0)
					add("number", "", norm(b))
				}
				advance(pos + n)
			case r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r):
				n := 0
				for _, c := range rest {
					if c != '_' && !unicode.IsLetter(c) && !unicode.IsNumber(c) && !unicode.IsMark(c) {
						break
					}
					n += utf8.RuneLen(c)
				}
				if unicode.IsNumber(r) && !unicode.Is(unicode.Nl, r) {
					raise(syntaxError, "Invalid character in identifier")
				}
				add("name", rest[:n], nil)
				advance(pos + n)
			case r == '\'' || r == '"':
				n := 1
				for n < len(rest) && rest[n] != rest[0] {
					if rest[n] == '\\' {
						n++
					}
					n++
				}
				if n >= len(rest) {
					raise(syntaxError, "unexpected char %s at %d", repr(string(r)), utf8.RuneCountInString(src[:pos]))
				}
				add("string", unescape(rest[1:n]), nil)
				advance(pos + n + 1)
			default:
				op := ""
				for _, x := range operators {
					if strings.HasPrefix(rest, x) {
						op = x
						break
					}
				}
				switch op {
				case "":
					raise(syntaxError, "unexpected char %s at %d", repr(string(r)), utf8.RuneCountInString(src[:pos]))
				case "{":
					stack = append(stack, '}')
				case "(":
					stack = append(stack, ')')
				case "[":
					stack = append(stack, ']')
				case "}", ")", "]":
					if len(stack) == 0 {
						raise(syntaxError, "unexpected '%s'", op)
					}
					if want := stack[len(stack)-1]; want != op[0] {
						raise(syntaxError, "unexpected '%s', expected '%c'", op, want)
					}
					stack = stack[:len(stack)-1]
				}
				add(op, "", nil)
				advance(pos + len(op))
			}
		}
	}
	add("eof", "", nil)
	return out
}

// unescape reads the escapes of a python string literal.
func unescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 >= len(s) {
			b.WriteByte(s[i])
			continue
		}
		i++
		if k := strings.IndexByte(`\'"abfnrtv`, s[i]); k >= 0 {
			b.WriteByte("\\'\"\a\b\f\n\r\t\v"[k])
			continue
		}
		size := map[byte]int{'x': 2, 'u': 4, 'U': 8}[s[i]]
		switch {
		case s[i] == '\n':
		case size > 0:
			if i+size >= len(s) {
				raise(syntaxError, "truncated \\%c escape", s[i])
			}
			n, err := strconv.ParseUint(s[i+1:i+1+size], 16, 32)
			if err != nil {
				raise(syntaxError, "truncated \\%c escape", s[i])
			}
			if n > unicode.MaxRune {
				raise(syntaxError, "illegal Unicode character")
			}
			b.WriteRune(rune(n))
			i += size
		case s[i] >= '0' && s[i] <= '7':
			j := i
			for j < len(s) && j < i+3 && s[j] >= '0' && s[j] <= '7' {
				j++
			}
			n, _ := strconv.ParseUint(s[i:j], 8, 16)
			b.WriteRune(rune(n))
			i = j - 1
		default:
			b.WriteByte('\\')
			b.WriteByte(s[i])
		}
	}
	return b.String()
}
