package py

import (
	"strings"
	"unicode/utf8"
)

// JSONError explains why a document is invalid with the words of Python's json, and
// where: an offset in characters.
func JSONError(data []byte) (msg string, pos int) {
	s := &scanner{r: []rune(string(data))}
	if i := firstInvalidUTF8(data); i >= 0 {
		return "invalid utf-8", i
	}
	defer func() {
		if e := recover(); e != nil {
			if f, ok := e.(scanError); ok {
				msg, pos = f.msg, f.pos
				return
			}
			panic(e)
		}
	}()
	end := s.value(s.space(0))
	if end = s.space(end); end < len(s.r) {
		return "Extra data", end
	}
	return "Expecting value", 0
}

func firstInvalidUTF8(b []byte) int {
	for i := 0; i < len(b); {
		r, n := utf8.DecodeRune(b[i:])
		if r == utf8.RuneError && n == 1 {
			return i
		}
		i += n
	}
	return -1
}

type scanError struct {
	msg string
	pos int
}

type scanner struct{ r []rune }

func (s *scanner) at(i int) rune {
	if i < len(s.r) {
		return s.r[i]
	}
	return 0
}

func (s *scanner) space(i int) int {
	for i < len(s.r) && strings.ContainsRune(" \t\n\r", s.r[i]) {
		i++
	}
	return i
}

func fail(msg string, pos int) { panic(scanError{msg, pos}) }

func (s *scanner) value(i int) int {
	switch c := s.at(i); {
	case c == '"':
		return s.str(i + 1)
	case c == '{':
		return s.object(i + 1)
	case c == '[':
		return s.array(i + 1)
	case c == '-' || (c >= '0' && c <= '9'):
		j := i
		if c == '-' {
			j++
			if strings.HasPrefix(string(s.r[j:min(j+8, len(s.r))]), "Infinity") {
				return j + 8
			}
		}
		k := j
		if s.at(j) == '0' {
			j++
		} else {
			for s.at(j) >= '0' && s.at(j) <= '9' {
				j++
			}
		}
		if j == k {
			fail("Expecting value", i)
		}
		if s.at(j) == '.' && s.digits(j+1) > j+1 {
			j = s.digits(j + 1)
		}
		if e := s.at(j); e == 'e' || e == 'E' {
			k := j + 1
			if x := s.at(k); x == '+' || x == '-' {
				k++
			}
			if s.digits(k) > k {
				j = s.digits(k)
			}
		}
		return j
	}
	for _, w := range []string{"null", "true", "false", "NaN", "Infinity"} {
		if i+len(w) <= len(s.r) && string(s.r[i:i+len(w)]) == w {
			return i + len(w)
		}
	}
	fail("Expecting value", i)
	return 0
}

func (s *scanner) digits(i int) int {
	for s.at(i) >= '0' && s.at(i) <= '9' {
		i++
	}
	return i
}

func (s *scanner) str(i int) int {
	begin := i - 1
	for ; i < len(s.r); i++ {
		switch c := s.r[i]; {
		case c == '"':
			return i + 1
		case c < 0x20:
			fail("Invalid control character at", i)
		case c == '\\':
			i++
			if i >= len(s.r) {
				fail("Unterminated string starting at", begin)
			}
			if s.r[i] == 'u' {
				for k := 1; k <= 4; k++ {
					if !strings.ContainsRune("0123456789abcdefABCDEF", s.at(i+k)) || s.at(i+k) == 0 {
						fail("Invalid \\uXXXX escape", i)
					}
				}
				i += 4
			} else if !strings.ContainsRune(`"\/bfnrt`, s.r[i]) {
				fail("Invalid \\escape: ", i-1)
			}
		}
	}
	fail("Unterminated string starting at", begin)
	return 0
}

func (s *scanner) object(i int) int {
	i = s.space(i)
	if s.at(i) == '}' {
		return i + 1
	}
	for {
		if s.at(i) != '"' {
			fail("Expecting property name enclosed in double quotes", i)
		}
		i = s.space(s.str(i + 1))
		if s.at(i) != ':' {
			fail("Expecting ':' delimiter", i)
		}
		i = s.space(s.value(s.space(i + 1)))
		if s.at(i) == '}' {
			return i + 1
		}
		if s.at(i) != ',' {
			fail("Expecting ',' delimiter", i)
		}
		comma := i
		if i = s.space(i + 1); s.at(i) == '}' {
			fail("Illegal trailing comma before end of object", comma)
		}
	}
}

func (s *scanner) array(i int) int {
	i = s.space(i)
	if s.at(i) == ']' {
		return i + 1
	}
	for {
		i = s.space(s.value(i))
		if s.at(i) == ']' {
			return i + 1
		}
		if s.at(i) != ',' {
			fail("Expecting ',' delimiter", i)
		}
		comma := i
		if i = s.space(i + 1); s.at(i) == ']' {
			fail("Illegal trailing comma before end of array", comma)
		}
	}
}
