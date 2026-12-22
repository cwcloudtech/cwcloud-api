package main

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"

	"cwcloud-api/internal/py"
	"cwcloud-api/internal/pyyaml"
)

// read parses the data. A list is given the name of the option.
func read(format, option, name, in string) (py.Obj, error) {
	switch format {
	case "ini":
		return readINI(in)
	case "env":
		return readDotenv(in), nil
	}
	v, err := document(format, in)
	if err != nil {
		return nil, err
	}
	if d, ok := v.(py.Obj); ok {
		if name != "" {
			return nil, exit{3, fmt.Sprintf("Format %s: option '%s' cannot be used with %s input.", format, option, map[string]string{"json": "object (dictionary)", "yaml": "mapping (dictionary)"}[format])}
		}
		return d, nil
	}
	if _, ok := v.([]any); !ok && format == "yaml" {
		return nil, errors.New("TypeError: YAML input is neither a mapping nor a sequence")
	}
	if name == "" {
		return nil, exit{3, fmt.Sprintf("Format %s: option '%s' must be specified for %s input.", format, option, map[string]string{"json": "array (list)", "yaml": "sequence (array)"}[format])}
	}
	return py.Obj{{K: name, V: v}}, nil
}

func document(format, in string) (any, error) {
	if format == "json" {
		v, err := py.DecodeOrdered([]byte(in))
		if err != nil {
			err = errors.New("TypeError: JSON input is neither an object nor an array")
		}
		return v, err
	}
	return pyyaml.Load([]byte(in))
}

// readINI reads the sections like configparser, without the interpolation.
func readINI(in string) (py.Obj, error) {
	type section struct {
		name string
		o    py.Obj
	}
	var sections []*section
	defaults := &section{name: "DEFAULT"}
	var cur *section
	var last int
	set := func(o *py.Obj, k string, v any) int {
		for i, kv := range *o {
			if kv.K == k {
				(*o)[i].V = v
				return i
			}
		}
		*o = append(*o, py.KV{K: k, V: v})
		return len(*o) - 1
	}
	last = -1
	for n, line := range strings.Split(in, "\n") {
		text := strings.TrimSpace(line)
		if text == "" || text[0] == '#' || text[0] == ';' {
			continue
		}
		if last >= 0 && (line[0] == ' ' || line[0] == '\t') {
			cur.o[last].V = py.Str(cur.o[last].V) + "\n" + text
			continue
		}
		if text[0] == '[' && strings.HasSuffix(text, "]") {
			name := text[1 : len(text)-1]
			last = -1
			if name == "DEFAULT" {
				cur = defaults
				continue
			}
			for _, s := range sections {
				if s.name == name {
					return nil, fmt.Errorf("DuplicateSectionError: section %s already exists", quote(name))
				}
			}
			cur = &section{name: name}
			sections = append(sections, cur)
			continue
		}
		i := strings.IndexAny(text, "=:")
		if cur == nil || i <= 0 {
			return nil, fmt.Errorf("ParsingError: line %d: %s", n+1, quote(text))
		}
		k := strings.ToLower(strings.TrimSpace(text[:i]))
		if cur.o.Get(k) != nil {
			return nil, fmt.Errorf("DuplicateOptionError: option %s in section %s already exists", quote(k), quote(cur.name))
		}
		last = set(&cur.o, k, strings.TrimSpace(text[i+1:]))
	}
	out := py.Obj{}
	for _, s := range sections {
		o := append(py.Obj{}, defaults.o...)
		for _, kv := range s.o {
			set(&o, kv.K, kv.V)
		}
		out = append(out, py.KV{K: s.name, V: o})
	}
	return out, nil
}

var (
	binding = regexp.MustCompile(`(?m)^[ \t]*(?:export[ \t]+)?(?:'([^']+)'|([^=#\s]+))[ \t]*` +
		`(?:=[ \t]*('(?:\\'|[^'])*'|"(?:\\"|[^"])*"|[^\n]*))?[^\n]*$`)
	comment  = regexp.MustCompile(`\s+#.*`)
	escaped  = regexp.MustCompile(`\\[\\'"abfnrtv]`)
	variable = regexp.MustCompile(`\$\{([^}:]*)(?::-([^}]*))?\}`)
	unescape = map[string]string{`\\`: "\\", `\'`: "'", `\"`: `"`, `\a`: "\a", `\b`: "\b", `\f`: "\f", `\n`: "\n", `\r`: "\r", `\t`: "\t", `\v`: "\v"}
)

// readDotenv reads KEY=value lines like python-dotenv.
func readDotenv(in string) py.Obj {
	values, order := map[string]string{}, []string{}
	for _, m := range binding.FindAllStringSubmatch(in, -1) {
		k, v := m[1]+m[2], m[3]
		if len(v) > 1 && (v[0] == '\'' || v[0] == '"') && v[len(v)-1] == v[0] {
			quote := v[0]
			v = escaped.ReplaceAllStringFunc(v[1:len(v)-1], func(s string) string {
				if quote == '\'' && s != `\\` && s != `\'` {
					return s
				}
				return unescape[s]
			})
		} else {
			v = strings.TrimRight(comment.ReplaceAllString(v, ""), " \t")
		}
		v = variable.ReplaceAllStringFunc(v, func(s string) string {
			g := variable.FindStringSubmatch(s)
			if x, ok := values[g[1]]; ok {
				return x
			}
			if x, ok := os.LookupEnv(g[1]); ok {
				return x
			}
			return g[2]
		})
		if _, ok := values[k]; !ok {
			order = append(order, k)
		}
		values[k] = v
	}
	o := py.Obj{}
	for _, k := range order {
		o = append(o, py.KV{K: k, V: values[k]})
	}
	return o
}
