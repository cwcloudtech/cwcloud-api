package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"cwcloud-api/internal/openapi"
	"cwcloud-api/internal/py"
)

// schema is the part of a JSON schema which is checked.
type schema struct {
	Ref         string     `json:"$ref"`
	Type        string     `json:"type"`
	Format      string     `json:"format"`
	AnyOf       []*schema  `json:"anyOf"`
	Enum        []string   `json:"enum"`
	Const       *string    `json:"const"`
	Items       *schema    `json:"items"`
	Properties  properties `json:"properties"`
	Required    []string   `json:"required"`
	Default     *defValue  `json:"default"`
	DefaultEnv  string     `json:"x-default-env"`
	Split       bool       `json:"x-split"`
	MinLength   *int       `json:"minLength"`
	MaxLength   *int       `json:"maxLength"`
	MinItems    *int       `json:"minItems"`
	Minimum     *float64   `json:"minimum"`
	Maximum     *float64   `json:"maximum"`
	ExclMinimum *float64   `json:"exclusiveMinimum"`
	Pattern     string     `json:"pattern"`

	name    string
	target  *schema
	pattern *regexp.Regexp
}

type defValue struct{ v any }

func (d *defValue) UnmarshalJSON(b []byte) (err error) { d.v, err = py.Decode(b); return }

type property struct {
	name   string
	schema *schema
}

// properties keeps the order of the document: the errors are reported in it.
type properties []property

func (p *properties) UnmarshalJSON(b []byte) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	if _, err := dec.Token(); err != nil {
		return err
	}
	for dec.More() {
		k, err := dec.Token()
		if err != nil {
			return err
		}
		s := &schema{}
		if err := dec.Decode(s); err != nil {
			return err
		}
		*p = append(*p, property{k.(string), s})
	}
	return nil
}

type parameter struct {
	Name     string  `json:"name"`
	In       string  `json:"in"`
	Required bool    `json:"required"`
	Schema   *schema `json:"schema"`
}

type operation struct {
	Parameters  []parameter `json:"parameters"`
	RequestBody *struct {
		Required *bool `json:"required"`
		Content  map[string]struct {
			Schema *schema `json:"schema"`
		} `json:"content"`
	} `json:"requestBody"`
	RawBody bool `json:"x-raw-body"`

	body         *schema
	bodyRequired bool
	form         bool
}

type contract struct {
	Paths      map[string]map[string]*operation `json:"paths"`
	Components struct {
		Schemas map[string]*schema `json:"schemas"`
	} `json:"components"`
}

func loadContract() *contract {
	c := &contract{}
	if err := json.Unmarshal(openapi.Document(), c); err != nil {
		panic(fmt.Errorf("openapi.json: %w", err))
	}
	for n, s := range c.Components.Schemas {
		s.name = n
		c.link(s)
	}
	for _, item := range c.Paths {
		for _, op := range item {
			for _, p := range op.Parameters {
				c.link(p.Schema)
			}
			if op.RequestBody == nil {
				continue
			}
			for ct, m := range op.RequestBody.Content {
				c.link(m.Schema)
				op.body, op.form = m.Schema, ct != "application/json"
			}
			op.bodyRequired = op.RequestBody.Required != nil && *op.RequestBody.Required
		}
	}
	return c
}

// isList tells whether the property is an array.
func (s *schema) isList(name string) bool {
	if s.target != nil {
		s = s.target
	}
	for _, p := range s.Properties {
		if p.name == name {
			return p.schema.Type == "array"
		}
	}
	return false
}

func (c *contract) link(s *schema) {
	if s == nil {
		return
	}
	if s.Ref != "" {
		s.target = c.Components.Schemas[s.Ref[strings.LastIndex(s.Ref, "/")+1:]]
		if s.target == nil {
			panic("openapi.json: unknown reference " + s.Ref)
		}
	}
	if s.Pattern != "" {
		s.pattern = regexp.MustCompile(s.Pattern)
	}
	for _, a := range s.AnyOf {
		c.link(a)
	}
	c.link(s.Items)
	for _, p := range s.Properties {
		c.link(p.schema)
	}
}

// Before is called with the raw value of a schema of the components, before its
// validation, and returns the one to check: it accepts other shapes of a payload.
var before = map[string]func(v any) any{}

// after returns the error message of an invalid value of a field, "" otherwise.
var after = map[string]func(v any) string{}

// Before registers a normalization of a schema, by its name.
func Before(name string, fn func(v any) any) { before[name] = fn }

// After registers an additional check of a field ("Schema.field"). It isn't called
// for a missing one.
func After(field string, fn func(v any) string) { after[field] = fn }

// fieldError is an entry of the detail of a 422.
type fieldError struct {
	Type  string `json:"type"`
	Loc   []any  `json:"loc"`
	Msg   string `json:"msg"`
	Input any    `json:"input"`
	Ctx   py.Obj `json:"ctx,omitempty"`
}

type validator struct{ errs []fieldError }

func (v *validator) add(loc []any, kind, msg string, input any, ctx ...py.KV) {
	v.errs = append(v.errs, fieldError{Type: kind, Loc: append([]any{}, loc...), Msg: msg, Input: input, Ctx: ctx})
}

func at(loc []any, k any) []any { return append(append([]any{}, loc...), k) }

// def is the default value of a missing field.
func (v *validator) def(s *schema, loc []any) any {
	if s.DefaultEnv != "" {
		if e := os.Getenv(s.DefaultEnv); py.IsNumeric(e) {
			if f, err := strconv.ParseFloat(e, 64); err == nil {
				for _, a := range s.AnyOf {
					if a.Type == "integer" {
						return int64(f)
					}
				}
				return f
			}
		}
	}
	if s.Default == nil {
		return nil
	}
	if d, ok := s.Default.v.(py.Dict); ok && len(d) == 0 && s.object() != nil {
		return v.check(s, py.Dict{}, loc)
	}
	// decoded again, so that a handler can change its own copy
	c, err := py.Normalize(s.Default.v)
	if err != nil {
		return nil
	}
	return c
}

// object is the model behind the schema, if any.
func (s *schema) object() *schema {
	if s.target != nil {
		return s.target.object()
	}
	for _, a := range s.AnyOf {
		if o := a.object(); o != nil {
			return o
		}
	}
	if s.Properties != nil {
		return s
	}
	return nil
}

func (s *schema) label() string {
	switch {
	case s.target != nil:
		return s.target.name
	case s.Type == "string":
		return "str"
	case s.Type == "integer":
		return "int"
	case s.Type == "number":
		return "float"
	case s.Type == "boolean":
		return "bool"
	case s.Type == "array":
		if s.Items == nil || (s.Items.Type == "" && s.Items.target == nil) {
			return "list[any]"
		}
		return "list[" + s.Items.label() + "]"
	case s.Type == "object":
		return "dict[str,any]"
	}
	return "any"
}

// check returns the value converted to its type, and collects the errors.
func (v *validator) check(s *schema, in any, loc []any) any {
	if s.Split && in != nil {
		if _, list := in.([]any); !list {
			parts := []any{}
			for _, p := range strings.FieldsFunc(py.Str(in), func(r rune) bool { return r == ',' || r == ';' }) {
				if p = strings.TrimSpace(p); p != "" {
					parts = append(parts, p)
				}
			}
			in = parts
		}
	}
	if len(s.AnyOf) > 0 {
		return v.anyOf(s, in, loc)
	}
	if s.target != nil {
		s = s.target
	}
	if fn := before[s.name]; fn != nil && s.name != "" {
		in = fn(in)
	}
	if len(s.Enum) > 0 || s.Const != nil {
		return v.enum(s, in, loc)
	}
	switch s.Type {
	case "string":
		return v.str(s, in, loc)
	case "integer":
		return v.integer(s, in, loc)
	case "number":
		return v.number(s, in, loc)
	case "boolean":
		return v.boolean(in, loc)
	case "array":
		return v.array(s, in, loc)
	case "object":
		if s.Properties == nil {
			if _, ok := in.(py.Dict); !ok {
				v.add(loc, "dict_type", "Input should be a valid dictionary", in)
			}
			return in
		}
		return v.model(s, in, loc)
	}
	return in
}

func (v *validator) anyOf(s *schema, in any, loc []any) any {
	options := []*schema{}
	for _, a := range s.AnyOf {
		if a.Type == "null" {
			if in == nil {
				return nil
			}
			continue
		}
		options = append(options, a)
	}
	if len(options) == 1 {
		// the constraints may be on either level
		return v.check(options[0], in, loc)
	}
	var errs []fieldError
	for _, strict := range []bool{true, false} {
		for _, o := range options {
			if strict && !o.accepts(in) {
				continue
			}
			sub := &validator{}
			out := sub.check(o, in, at(loc, o.label()))
			if len(sub.errs) == 0 {
				return out
			}
			if !strict {
				errs = append(errs, sub.errs...)
			}
		}
	}
	v.errs = append(v.errs, errs...)
	return in
}

// accepts tells whether the JSON type of the value is the one of the schema.
func (s *schema) accepts(in any) bool {
	if s.target != nil {
		return s.target.accepts(in)
	}
	switch in.(type) {
	case string:
		return s.Type == "string" || s.Type == ""
	case bool:
		return s.Type == "boolean" || s.Type == ""
	case int64:
		return s.Type == "integer" || s.Type == ""
	case float64:
		return s.Type == "number" || s.Type == ""
	case []any:
		return s.Type == "array" || s.Type == ""
	case py.Dict:
		return s.Type == "object" || s.Type == ""
	}
	return s.Type == ""
}

func (v *validator) enum(s *schema, in any, loc []any) any {
	values, kind := s.Enum, "enum"
	if s.Const != nil {
		values = []string{*s.Const}
	}
	if s.name == "" {
		kind = "literal_error"
	}
	if t, ok := in.(string); ok {
		for _, e := range values {
			if e == t {
				return in
			}
		}
	}
	quoted := make([]string, len(values))
	for i, e := range values {
		quoted[i] = "'" + e + "'"
	}
	expected := quoted[len(quoted)-1]
	if len(quoted) > 1 {
		expected = strings.Join(quoted[:len(quoted)-1], ", ") + " or " + expected
	}
	v.add(loc, kind, "Input should be "+expected, in, py.KV{K: "expected", V: expected})
	return in
}

func (v *validator) str(s *schema, in any, loc []any) any {
	if s.Format == "date-time" {
		return v.dateTime(in, loc)
	}
	t, ok := in.(string)
	if !ok {
		if strings.HasPrefix(s.Format, "uuid") {
			v.add(loc, "uuid_type", "UUID input should be a string, bytes or UUID object", in)
		} else {
			v.add(loc, "string_type", "Input should be a valid string", in)
		}
		return in
	}
	switch s.Format {
	case "uuid", "uuid4":
		return v.uuid(t, loc)
	case "email":
		return v.email(t, loc)
	}
	n := utf8.RuneCountInString(t)
	switch {
	case s.MinLength != nil && n < *s.MinLength:
		v.add(loc, "string_too_short", fmt.Sprintf("String should have at least %d character%s", *s.MinLength, plural(*s.MinLength)), in, py.KV{K: "min_length", V: *s.MinLength})
	case s.MaxLength != nil && n > *s.MaxLength:
		v.add(loc, "string_too_long", fmt.Sprintf("String should have at most %d character%s", *s.MaxLength, plural(*s.MaxLength)), in, py.KV{K: "max_length", V: *s.MaxLength})
	case s.pattern != nil && !s.pattern.MatchString(t):
		v.add(loc, "string_pattern_mismatch", "String should match pattern '"+s.Pattern+"'", in, py.KV{K: "pattern", V: s.Pattern})
	}
	return in
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func (v *validator) integer(s *schema, in any, loc []any) any {
	var n int64
	switch t := in.(type) {
	case int64:
		n = t
	case bool:
		if t {
			n = 1
		}
	case float64:
		if t != math.Trunc(t) || math.Abs(t) > 1<<62 {
			v.add(loc, "int_from_float", "Input should be a valid integer, got a number with a fractional part", in)
			return in
		}
		n = int64(t)
	case string:
		c := strings.ReplaceAll(strings.TrimSpace(t), "_", "")
		if i := strings.IndexByte(c, '.'); i > 0 && strings.Trim(c[i+1:], "0") == "" {
			c = c[:i]
		}
		p, err := strconv.ParseInt(c, 10, 64)
		if err != nil {
			v.add(loc, "int_parsing", "Input should be a valid integer, unable to parse string as an integer", in)
			return in
		}
		n = p
	default:
		v.add(loc, "int_type", "Input should be a valid integer", in)
		return in
	}
	v.bounds(s, float64(n), in, loc, func(f float64) any { return int64(f) })
	return n
}

func (v *validator) number(s *schema, in any, loc []any) any {
	var f float64
	switch t := in.(type) {
	case int64:
		f = float64(t)
	case float64:
		f = t
	case bool:
		if t {
			f = 1
		}
	case string:
		p, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
		if err != nil {
			v.add(loc, "float_parsing", "Input should be a valid number, unable to parse string as a number", in)
			return in
		}
		f = p
	default:
		v.add(loc, "float_type", "Input should be a valid number", in)
		return in
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		v.add(loc, "finite_number", "Input should be a finite number", py.Str(in))
		return nil
	}
	v.bounds(s, f, in, loc, func(f float64) any { return f })
	return f
}

func (v *validator) bounds(s *schema, f float64, in any, loc []any, typed func(float64) any) {
	limit := func(f float64) string {
		if f == math.Trunc(f) {
			return strconv.FormatInt(int64(f), 10)
		}
		return py.Float(f)
	}
	switch {
	case s.ExclMinimum != nil && f <= *s.ExclMinimum:
		v.add(loc, "greater_than", "Input should be greater than "+limit(*s.ExclMinimum), in, py.KV{K: "gt", V: typed(*s.ExclMinimum)})
	case s.Minimum != nil && f < *s.Minimum:
		v.add(loc, "greater_than_equal", "Input should be greater than or equal to "+limit(*s.Minimum), in, py.KV{K: "ge", V: typed(*s.Minimum)})
	case s.Maximum != nil && f > *s.Maximum:
		v.add(loc, "less_than_equal", "Input should be less than or equal to "+limit(*s.Maximum), in, py.KV{K: "le", V: typed(*s.Maximum)})
	}
}

func (v *validator) boolean(in any, loc []any) any {
	invalid := func() any {
		v.add(loc, "bool_parsing", "Input should be a valid boolean, unable to interpret input", in)
		return in
	}
	switch t := in.(type) {
	case bool:
		return t
	case int64:
		if t == 0 || t == 1 {
			return t == 1
		}
		return invalid()
	case float64:
		if t == 0 || t == 1 {
			return t == 1
		}
		if t == math.Trunc(t) {
			return invalid()
		}
	case string:
		switch strings.ToLower(t) {
		case "1", "true", "t", "yes", "y", "on":
			return true
		case "0", "false", "f", "no", "n", "off":
			return false
		}
		return invalid()
	}
	v.add(loc, "bool_type", "Input should be a valid boolean", in)
	return in
}

func (v *validator) array(s *schema, in any, loc []any) any {
	l, ok := in.([]any)
	if !ok {
		v.add(loc, "list_type", "Input should be a valid list", in)
		return in
	}
	out := make([]any, 0, len(l))
	for i, x := range l {
		if s.Items == nil {
			out = append(out, x)
			continue
		}
		out = append(out, v.check(s.Items, x, at(loc, i)))
	}
	if s.MinItems != nil && len(l) < *s.MinItems {
		v.add(loc, "too_short", fmt.Sprintf("List should have at least %d item%s after validation, not %d", *s.MinItems, plural(*s.MinItems), len(l)), in,
			py.KV{K: "field_type", V: "List"}, py.KV{K: "min_length", V: *s.MinItems}, py.KV{K: "actual_length", V: len(l)})
	}
	return out
}

func (v *validator) model(s *schema, in any, loc []any) any {
	d, ok := in.(py.Dict)
	if !ok {
		v.add(loc, "model_attributes_type", "Input should be a valid dictionary or object to extract fields from", in)
		return in
	}
	required := map[string]bool{}
	for _, r := range s.Required {
		required[r] = true
	}
	out := py.Dict{}
	for _, p := range s.Properties {
		x, sent := d[p.name]
		if !sent {
			if required[p.name] {
				v.add(at(loc, p.name), "missing", "Field required", in)
				continue
			}
			out[p.name] = v.def(p.schema, at(loc, p.name))
			continue
		}
		n := len(v.errs)
		out[p.name] = v.check(p.schema, x, at(loc, p.name))
		if fn := after[s.name+"."+p.name]; fn != nil && len(v.errs) == n && out[p.name] != nil {
			if msg := fn(out[p.name]); msg != "" {
				v.add(at(loc, p.name), "value_error", "Value error, "+msg, x, py.KV{K: "error", V: py.Dict{}})
			}
		}
	}
	return out
}
