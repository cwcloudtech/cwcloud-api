package config

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"cwcloud-api/internal/py"
)

// The configuration files, the charts and the manifests were written for a YAML 1.1
// parser: there "yes" and "off" are booleans, 010 is 8 and 1e3 is a string. yaml.v3
// follows YAML 1.2, so the plain scalars are resolved here.
var (
	yamlInt   = regexp.MustCompile(`^(?:[-+]?0b[0-1_]+|[-+]?0[0-7_]+|[-+]?(?:0|[1-9][0-9_]*)|[-+]?0x[0-9a-fA-F_]+|[-+]?[1-9][0-9_]*(?::[0-5]?[0-9])+)$`)
	yamlFloat = regexp.MustCompile(`^(?:[-+]?(?:[0-9][0-9_]*)\.[0-9_]*(?:[eE][-+][0-9]+)?|\.[0-9][0-9_]*(?:[eE][-+][0-9]+)?|[-+]?[0-9][0-9_]*(?::[0-5]?[0-9])+\.[0-9_]*|[-+]?\.(?:inf|Inf|INF)|\.(?:nan|NaN|NAN))$`)
	yamlBool  = map[string]bool{}
)

func init() {
	for _, w := range []string{"yes", "true", "on"} {
		yamlBool[w], yamlBool[strings.ToUpper(w)], yamlBool[strings.ToUpper(w[:1])+w[1:]] = true, true, true
	}
	for _, w := range []string{"no", "false", "off"} {
		yamlBool[w], yamlBool[strings.ToUpper(w)], yamlBool[strings.ToUpper(w[:1])+w[1:]] = false, false, false
	}
}

// ParseYAML decodes a document into Dict, []any and scalars (int64, float64...). The
// dates are left as strings.
func ParseYAML(b []byte) (any, error) {
	var n yaml.Node
	if err := yaml.Unmarshal(b, &n); err != nil {
		return nil, err
	}
	return FromYAML(&n)
}

// FromYAML is the value of a node.
func FromYAML(n *yaml.Node) (any, error) { return fromNode(n, 0) }

func fromNode(n *yaml.Node, depth int) (any, error) {
	if depth > 200 {
		return nil, fmt.Errorf("yaml: line %d: too many levels", n.Line)
	}
	switch n.Kind {
	case yaml.DocumentNode:
		if len(n.Content) > 0 {
			return fromNode(n.Content[0], depth+1)
		}
	case yaml.AliasNode:
		return fromNode(n.Alias, depth+1)
	case yaml.SequenceNode:
		out := make([]any, 0, len(n.Content))
		for _, c := range n.Content {
			v, err := fromNode(c, depth+1)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	case yaml.MappingNode:
		out, merged := py.Dict{}, py.Dict{}
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, err := fromNode(n.Content[i], depth+1)
			if err != nil {
				return nil, err
			}
			v, err := fromNode(n.Content[i+1], depth+1)
			if err != nil {
				return nil, err
			}
			if n.Content[i].Style == 0 && n.Content[i].Value == "<<" && n.Content[i].Kind == yaml.ScalarNode {
				if err := merge(merged, v, n.Content[i].Line); err != nil {
					return nil, err
				}
				continue
			}
			switch k.(type) {
			case py.Dict, []any:
				return nil, fmt.Errorf("yaml: line %d: found unhashable key", n.Content[i].Line)
			}
			out[py.Str(k)] = v
		}
		for k, v := range merged {
			if _, ok := out[k]; !ok {
				out[k] = v
			}
		}
		return out, nil
	case yaml.ScalarNode:
		return scalar(n)
	}
	return nil, nil
}

// merge adds the keys of a "<<": the first map which has a key wins.
func merge(into py.Dict, v any, line int) error {
	l, ok := v.([]any)
	if !ok {
		l = []any{v}
	}
	for _, x := range l {
		m, ok := x.(py.Dict)
		if !ok {
			return fmt.Errorf("yaml: line %d: expected a mapping for merging", line)
		}
		for k, y := range m {
			if _, ok := into[k]; !ok {
				into[k] = y
			}
		}
	}
	return nil
}

func scalar(n *yaml.Node) (any, error) {
	s := n.Value
	if n.Style&yaml.TaggedStyle != 0 {
		switch n.Tag {
		case "!!str":
			return s, nil
		case "!!int", "!!float", "!!bool", "!!null":
		default:
			var v any
			err := n.Decode(&v)
			return v, err
		}
		if n.Tag == "!!float" && yamlInt.MatchString(s) {
			return strconv.ParseFloat(strings.ReplaceAll(s, "_", ""), 64)
		}
	} else if n.Style != 0 {
		return s, nil
	}
	if b, ok := yamlBool[s]; ok {
		return b, nil
	}
	switch s {
	case "", "~", "null", "Null", "NULL":
		return nil, nil
	}
	t := strings.ReplaceAll(s, "_", "")
	switch {
	case yamlInt.MatchString(s):
		if strings.Contains(t, ":") {
			f, err := sexagesimal(t)
			return int64(f), err
		}
		// base 0 reads 0b, 0x and the octal form of YAML 1.1 (010)
		i, err := strconv.ParseInt(t, 0, 64)
		if err != nil {
			return s, nil // larger than 64 bits
		}
		return i, nil
	case yamlFloat.MatchString(s):
		switch strings.ToLower(strings.TrimLeft(t, "+-")) {
		case ".inf":
			if t[0] == '-' {
				return math.Inf(-1), nil
			}
			return math.Inf(1), nil
		case ".nan":
			return math.NaN(), nil
		}
		if strings.Contains(t, ":") {
			return sexagesimal(t)
		}
		return strconv.ParseFloat(t, 64)
	}
	return s, nil
}

// sexagesimal reads 1:30:00, a number in base 60.
func sexagesimal(s string) (float64, error) {
	sign := 1.0
	if s[0] == '-' {
		sign = -1
	}
	total := 0.0
	for _, p := range strings.Split(strings.TrimLeft(s, "+-"), ":") {
		f, err := strconv.ParseFloat(p, 64)
		if err != nil {
			return 0, err
		}
		total = total*60 + f
	}
	return sign * total, nil
}
