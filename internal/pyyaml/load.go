// Package pyyaml reads and writes YAML like PyYAML's safe_load and safe_dump: the
// documents of the users are read with the rules of YAML 1.1 (yes is a boolean, 010 is
// eight and 1:30 is ninety), and what is written is the same text.
package pyyaml

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"cwcloud-api/internal/py"
)

// Load reads a document: mappings are py.Obj, whose keys are in the order of the file.
// The dates are the text python prints for them.
func Load(b []byte) (any, error) { return load(b, false) }

// LoadJSON is Load for a value which is sent as JSON: true is the text of a boolean key
// (True for Load) and the dates follow ISO 8601.
func LoadJSON(b []byte) (any, error) { return load(b, true) }

func load(b []byte, forJSON bool) (any, error) {
	l, err := loadAll(b, forJSON)
	if err != nil || len(l) == 0 {
		return nil, err
	}
	if len(l) > 1 {
		return nil, errors.New("yaml: expected a single document in the stream")
	}
	return l[0], nil
}

// LoadAllJSON reads the documents of a stream.
func LoadAllJSON(b []byte) ([]any, error) { return loadAll(b, true) }

func loadAll(b []byte, forJSON bool) ([]any, error) {
	var out []any
	dec := yaml.NewDecoder(strings.NewReader(string(b)))
	for {
		var n yaml.Node
		err := dec.Decode(&n)
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		l := loader{forJSON: forJSON, done: map[*yaml.Node]any{}, busy: map[*yaml.Node]bool{}}
		v, err := l.value(&n)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
}

type loader struct {
	forJSON bool
	done    map[*yaml.Node]any // an anchor is read once
	busy    map[*yaml.Node]bool
}

func (l *loader) value(n *yaml.Node) (v any, err error) {
	switch n.Kind {
	case 0:
		return nil, nil
	case yaml.DocumentNode:
		if len(n.Content) == 0 {
			return nil, nil
		}
		return l.value(n.Content[0])
	case yaml.AliasNode:
		return l.value(n.Alias)
	case yaml.ScalarNode:
		return l.scalar(n)
	}
	if v, ok := l.done[n]; ok {
		return v, nil
	}
	if l.busy[n] {
		return nil, fmt.Errorf("yaml: line %d: recursive objects are not supported", n.Line)
	}
	l.busy[n] = true
	if tag := n.ShortTag(); n.Kind == yaml.SequenceNode {
		if tag != "!!seq" {
			return nil, unknownTag(n)
		}
		list := []any{}
		for _, c := range n.Content {
			x, err := l.value(c)
			if err != nil {
				return nil, err
			}
			list = append(list, x)
		}
		v = list
	} else {
		if tag != "!!map" {
			return nil, unknownTag(n)
		}
		o := py.Obj{}
		index := map[string]int{}
		if err := l.mapping(n, &o, index, 0); err != nil {
			return nil, err
		}
		v = o
	}
	delete(l.busy, n)
	l.done[n] = v
	return v, nil
}

func unknownTag(n *yaml.Node) error {
	return fmt.Errorf("yaml: line %d: could not determine a constructor for the tag %s", n.Line, n.Tag)
}

func isMerge(k *yaml.Node) bool {
	return k.Kind == yaml.ScalarNode && k.Value == "<<" && k.Style&(yaml.SingleQuotedStyle|yaml.DoubleQuotedStyle|yaml.LiteralStyle|yaml.FoldedStyle|yaml.TaggedStyle) == 0
}

// mapping adds the entries: the merged ones first, then its own.
func (l *loader) mapping(n *yaml.Node, o *py.Obj, index map[string]int, depth int) error {
	if depth > 100 {
		return fmt.Errorf("yaml: line %d: recursive objects are not supported", n.Line)
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if !isMerge(n.Content[i]) {
			continue
		}
		m := n.Content[i+1]
		if m.Kind == yaml.AliasNode {
			m = m.Alias
		}
		from := []*yaml.Node{m}
		if m.Kind == yaml.SequenceNode {
			from = nil
			for j := len(m.Content) - 1; j >= 0; j-- { // the first ones win
				from = append(from, m.Content[j])
			}
		}
		for _, f := range from {
			if f.Kind == yaml.AliasNode {
				f = f.Alias
			}
			if f.Kind != yaml.MappingNode {
				return fmt.Errorf("yaml: line %d: expected a mapping for merging", f.Line)
			}
			if err := l.mapping(f, o, index, depth+1); err != nil {
				return err
			}
		}
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if isMerge(n.Content[i]) {
			continue
		}
		k, err := l.value(n.Content[i])
		if n.Content[i].Value == "=" && n.Content[i].Kind == yaml.ScalarNode {
			k, err = "=", nil
		}
		if err != nil {
			return err
		}
		switch k.(type) {
		case py.Obj, []any:
			return fmt.Errorf("yaml: line %d: found unhashable key", n.Content[i].Line)
		}
		v, err := l.value(n.Content[i+1])
		if err != nil {
			return err
		}
		name := l.key(k)
		if at, ok := index[name]; ok {
			(*o)[at].V = v
			continue
		}
		index[name] = len(*o)
		*o = append(*o, py.KV{K: name, V: v})
	}
	return nil
}

func (l *loader) key(k any) string {
	if l.forJSON {
		switch k {
		case nil:
			return "null"
		case true:
			return "true"
		case false:
			return "false"
		}
	}
	return py.Str(k)
}

var (
	boolean   = regexp.MustCompile(`^(?:yes|Yes|YES|no|No|NO|true|True|TRUE|false|False|FALSE|on|On|ON|off|Off|OFF)$`)
	null      = regexp.MustCompile(`^(?:~|null|Null|NULL|)$`)
	integer   = regexp.MustCompile(`^(?:[-+]?0b[0-1_]+|[-+]?0[0-7_]+|[-+]?(?:0|[1-9][0-9_]*)|[-+]?0x[0-9a-fA-F_]+|[-+]?[1-9][0-9_]*(?::[0-5]?[0-9])+)$`)
	float     = regexp.MustCompile(`^(?:[-+]?(?:[0-9][0-9_]*)\.[0-9_]*(?:[eE][-+][0-9]+)?|\.[0-9][0-9_]*(?:[eE][-+][0-9]+)?|[-+]?[0-9][0-9_]*(?::[0-5]?[0-9])+\.[0-9_]*|[-+]?\.(?:inf|Inf|INF)|\.(?:nan|NaN|NAN))$`)
	timestamp = regexp.MustCompile(`^(\d{4})-(\d\d?)-(\d\d?)(?:(?:[Tt]|[ \t]+)(\d\d?):(\d\d):(\d\d)(?:\.(\d*))?(?:[ \t]*(Z|([-+])(\d\d?)(?::(\d\d))?))?)?$`)
	shortDate = regexp.MustCompile(`^\d{4}-\d\d-\d\d$`)
)

// tagOf is the type of a plain scalar.
func tagOf(s string) string {
	switch {
	case null.MatchString(s):
		return "!!null"
	case boolean.MatchString(s):
		return "!!bool"
	case integer.MatchString(s):
		return "!!int"
	case float.MatchString(s):
		return "!!float"
	case shortDate.MatchString(s) || strings.Contains(s, ":") && timestamp.MatchString(s):
		return "!!timestamp"
	case s == "<<":
		return "!!merge"
	case s == "=":
		return "!!value"
	}
	return "!!str"
}

func (l *loader) scalar(n *yaml.Node) (any, error) {
	tag := "!!str"
	if n.Style&yaml.TaggedStyle != 0 && n.Tag != "!" {
		tag = n.ShortTag()
	} else if n.Tag != "!" && n.Style&(yaml.SingleQuotedStyle|yaml.DoubleQuotedStyle|yaml.LiteralStyle|yaml.FoldedStyle) == 0 {
		tag = tagOf(n.Value)
	}
	s := n.Value
	invalid := fmt.Errorf("yaml: line %d: invalid %s", n.Line, tag)
	switch tag {
	case "!!str":
		return s, nil
	case "!!null":
		return nil, nil
	case "!!bool":
		switch strings.ToLower(s) {
		case "yes", "true", "on":
			return true, nil
		case "no", "false", "off":
			return false, nil
		}
		return nil, invalid
	case "!!int":
		if v, ok := parseInt(s); ok {
			return v, nil
		}
		return nil, invalid
	case "!!float":
		if v, ok := parseFloat(s); ok {
			return v, nil
		}
		return nil, invalid
	case "!!timestamp":
		if v, ok := l.date(s); ok {
			return v, nil
		}
		return nil, invalid
	case "!!binary":
		b, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(s), ""))
		if err != nil {
			return nil, invalid
		}
		return string(b), nil
	}
	return nil, unknownTag(n)
}

func parseInt(s string) (any, bool) {
	s = strings.ReplaceAll(s, "_", "")
	negative := strings.HasPrefix(s, "-")
	s = strings.TrimLeft(s, "+-")
	base := 10
	switch {
	case s == "0":
	case strings.HasPrefix(s, "0b"):
		s, base = s[2:], 2
	case strings.HasPrefix(s, "0x"):
		s, base = s[2:], 16
	case strings.HasPrefix(s, "0"):
		base = 8
	}
	n := new(big.Int)
	for _, digits := range strings.Split(s, ":") {
		d, ok := new(big.Int).SetString(digits, base)
		if !ok {
			return nil, false
		}
		n.Add(n.Mul(n, big.NewInt(60)), d)
	}
	if negative {
		n.Neg(n)
	}
	if n.IsInt64() {
		return n.Int64(), true
	}
	return json.Number(n.String()), true
}

func parseFloat(s string) (float64, bool) {
	s = strings.ToLower(strings.ReplaceAll(s, "_", ""))
	sign := 1.0
	if strings.HasPrefix(s, "-") {
		sign = -1
	}
	s = strings.TrimLeft(s, "+-")
	switch s {
	case ".inf":
		return math.Inf(int(sign)), true
	case ".nan":
		return math.NaN(), true
	}
	total := 0.0
	for _, part := range strings.Split(s, ":") {
		f, err := strconv.ParseFloat(part, 64)
		if err != nil && !math.IsInf(f, 0) {
			return 0, false
		}
		total = total*60 + f
	}
	return sign * total, true
}

// date is the text of the date, or of the date and time.
func (l *loader) date(s string) (string, bool) {
	m := timestamp.FindStringSubmatch(s)
	if m == nil {
		return "", false
	}
	n := func(i int) int { v, _ := strconv.Atoi(m[i]); return v }
	zone := time.UTC
	if m[9] != "" {
		offset := n(10)*3600 + n(11)*60
		if m[9] == "-" {
			offset = -offset
		}
		zone = time.FixedZone("", offset)
	}
	fraction := (m[7] + "000000")[:6]
	micro, _ := strconv.Atoi(fraction)
	t := time.Date(n(1), time.Month(n(2)), n(3), n(4), n(5), n(6), micro*1000, zone)
	if t.Month() != time.Month(n(2)) || t.Day() != n(3) || t.Hour() != n(4) || t.Minute() != n(5) || t.Second() != n(6) {
		return "", false
	}
	if m[4] == "" {
		return t.Format(time.DateOnly), true
	}
	out := py.ISO(t)
	if m[8] != "" {
		out = py.ISOTZ(t)
	}
	if !l.forJSON {
		out = strings.Replace(out, "T", " ", 1)
	}
	return out, true
}
