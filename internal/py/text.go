package py

import (
	"strings"
	"unicode"
)

// Space is the content of a regexp class matching the same characters as \s in Python,
// where it isn't limited to ASCII.
const Space = `\s\v\x1c-\x1f\x{85}\p{Z}`

// Word is the content of a regexp class matching the same characters as \w in Python.
const Word = `\p{L}\p{N}_`

// IsSpace is str.isspace() of a character.
func IsSpace(r rune) bool { return unicode.IsSpace(r) || (r >= 0x1c && r <= 0x1f) }

// Strip is str.strip().
func Strip(s string) string { return strings.TrimFunc(s, IsSpace) }

// Split is str.split() without any separator.
func Split(s string) []string { return strings.FieldsFunc(s, IsSpace) }

// SplitLines is str.splitlines().
func SplitLines(s string) []string {
	out := []string{}
	start := 0
	for i, r := range s {
		if i < start {
			continue
		}
		size := 1
		switch r {
		case '\r':
			if strings.HasPrefix(s[i+1:], "\n") {
				size = 2
			}
		case '\n', '\v', '\f', 0x1c, 0x1d, 0x1e:
		case 0x85:
			size = 2
		case 0x2028, 0x2029:
			size = 3
		default:
			continue
		}
		out = append(out, s[start:i])
		start = i + size
	}
	if start < len(s) {
		out = append(out, s[start:])
	}
	return out
}

// Cut is s[:n], in characters.
func Cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for i := range s {
		if n == 0 {
			return s[:i]
		}
		n--
	}
	return s
}

var htmlEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#x27;")

// EscapeHTML is html.escape().
func EscapeHTML(s string) string { return htmlEscaper.Replace(s) }

// IsBlank tells whether a text has nothing but spaces. Unlike IsEmpty, "null" or
// "none" aren't blank.
func IsBlank(s string) bool { return Strip(s) == "" }

// IsNotBlank is the opposite of IsBlank.
func IsNotBlank(s string) bool { return !IsBlank(s) }
