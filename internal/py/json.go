package py

import (
	"bytes"
	"encoding"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

// KV is an entry of an Obj.
type KV struct {
	K string
	V any
}

// Obj is a JSON object which keeps the order of its keys.
type Obj []KV

// Get is the value of the key, nil when it's missing.
func (o Obj) Get(k string) any {
	for _, kv := range o {
		if kv.K == k {
			return kv.V
		}
	}
	return nil
}

// Dict loses the order.
func (o Obj) Dict() Dict {
	d := Dict{}
	for _, kv := range o {
		d[kv.K] = kv.V
	}
	return d
}

type encoder struct {
	buf        bytes.Buffer
	item, key  string
	ascii      bool
	depthGuard int
}

// JSON is the compact encoding of the HTTP answers: no HTML escaping, the
// non ASCII characters as they are, and the floats written like Python (20.0).
func JSON(v any) ([]byte, error) {
	e := encoder{item: ",", key: ":"}
	if err := e.encode(reflect.ValueOf(v)); err != nil {
		return nil, err
	}
	return e.buf.Bytes(), nil
}

// Dumps is Python's json.dumps(v): ", " and ": " separators, ASCII only.
func Dumps(v any) (string, error) {
	e := encoder{item: ", ", key: ": ", ascii: true}
	if err := e.encode(reflect.ValueOf(v)); err != nil {
		return "", err
	}
	return e.buf.String(), nil
}

// DumpsUnicode is json.dumps(v, ensure_ascii=False), for the values known to be serializable.
func DumpsUnicode(v any) string {
	e := encoder{item: ", ", key: ": "}
	if err := e.encode(reflect.ValueOf(v)); err != nil {
		return fmt.Sprintf("%v", v)
	}
	return e.buf.String()
}

// MustDumps is Dumps for the values known to be serializable.
func MustDumps(v any) string {
	s, err := Dumps(v)
	if err != nil {
		return fmt.Sprintf("%v", v)
	}
	return s
}

// CompactDumps is json.dumps(v, separators=(',', ':')).
func CompactDumps(v any) (string, error) {
	e := encoder{item: ",", key: ":", ascii: true}
	if err := e.encode(reflect.ValueOf(v)); err != nil {
		return "", err
	}
	return e.buf.String(), nil
}

var timeType = reflect.TypeOf(time.Time{})

func (e *encoder) encode(rv reflect.Value) error {
	e.depthGuard++
	defer func() { e.depthGuard-- }()
	if e.depthGuard > 500 {
		return errors.New("json: value too deep")
	}
	for rv.IsValid() && (rv.Kind() == reflect.Pointer || rv.Kind() == reflect.Interface) {
		if rv.IsNil() {
			e.buf.WriteString("null")
			return nil
		}
		if rv.Kind() == reflect.Pointer {
			if ok, err := e.custom(rv); ok {
				return err
			}
		}
		rv = rv.Elem()
	}
	if !rv.IsValid() {
		e.buf.WriteString("null")
		return nil
	}
	if ok, err := e.custom(rv); ok {
		return err
	}
	switch rv.Kind() {
	case reflect.Bool:
		e.buf.WriteString(strconv.FormatBool(rv.Bool()))
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		e.buf.WriteString(strconv.FormatInt(rv.Int(), 10))
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		e.buf.WriteString(strconv.FormatUint(rv.Uint(), 10))
	case reflect.Float32, reflect.Float64:
		f := rv.Float()
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return errors.New("Out of range float values are not JSON compliant")
		}
		e.buf.WriteString(Float(f))
	case reflect.String:
		e.str(rv.String())
	case reflect.Slice, reflect.Array:
		if rv.Kind() == reflect.Slice && rv.IsNil() && rv.Type().Elem().Kind() != reflect.Interface && rv.Type().Elem().Kind() != reflect.Struct {
			// an empty list stays a list
			e.buf.WriteString("[]")
			return nil
		}
		e.buf.WriteByte('[')
		for i := range rv.Len() {
			if i > 0 {
				e.buf.WriteString(e.item)
			}
			if err := e.encode(rv.Index(i)); err != nil {
				return err
			}
		}
		e.buf.WriteByte(']')
	case reflect.Map:
		if rv.IsNil() {
			e.buf.WriteString("null")
			return nil
		}
		keys := rv.MapKeys()
		sort.Slice(keys, func(i, j int) bool { return fmt.Sprint(keys[i].Interface()) < fmt.Sprint(keys[j].Interface()) })
		e.buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				e.buf.WriteString(e.item)
			}
			e.str(fmt.Sprint(k.Interface()))
			e.buf.WriteString(e.key)
			if err := e.encode(rv.MapIndex(k)); err != nil {
				return err
			}
		}
		e.buf.WriteByte('}')
	case reflect.Struct:
		e.buf.WriteByte('{')
		first := true
		if err := e.fields(rv, &first); err != nil {
			return err
		}
		e.buf.WriteByte('}')
	default:
		return fmt.Errorf("Object of type %s is not JSON serializable", rv.Type())
	}
	return nil
}

func (e *encoder) fields(rv reflect.Value, first *bool) error {
	t := rv.Type()
	for i := range t.NumField() {
		f := t.Field(i)
		name, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "-" || (!f.IsExported() && !f.Anonymous) {
			continue
		}
		if f.Anonymous && name == "" && f.Type.Kind() == reflect.Struct {
			if err := e.fields(rv.Field(i), first); err != nil {
				return err
			}
			continue
		}
		if name == "" {
			name = f.Name
		}
		if strings.Contains(opts, "omitempty") && rv.Field(i).IsZero() {
			continue
		}
		if !*first {
			e.buf.WriteString(e.item)
		}
		*first = false
		e.str(name)
		e.buf.WriteString(e.key)
		if err := e.encode(rv.Field(i)); err != nil {
			return err
		}
	}
	return nil
}

func (e *encoder) custom(rv reflect.Value) (bool, error) {
	if !rv.CanInterface() {
		return false, nil
	}
	switch v := rv.Interface().(type) {
	case Obj:
		e.buf.WriteByte('{')
		for i, kv := range v {
			if i > 0 {
				e.buf.WriteString(e.item)
			}
			e.str(kv.K)
			e.buf.WriteString(e.key)
			if err := e.encode(reflect.ValueOf(kv.V)); err != nil {
				return true, err
			}
		}
		e.buf.WriteByte('}')
		return true, nil
	case json.Number:
		e.buf.WriteString(v.String())
		return true, nil
	case json.RawMessage:
		d, err := Decode(v)
		if err != nil {
			return true, err
		}
		return true, e.encode(reflect.ValueOf(d))
	case unwrapper:
		return true, e.encode(reflect.ValueOf(v.Unwrap()))
	case time.Time:
		e.str(ISO(v))
		return true, nil
	case encoding.TextMarshaler:
		if rv.Type() == timeType {
			return false, nil
		}
		b, err := v.MarshalText()
		if err != nil {
			return true, err
		}
		e.str(string(b))
		return true, nil
	case json.Marshaler:
		b, err := v.MarshalJSON()
		if err != nil {
			return true, err
		}
		d, err := Decode(b)
		if err != nil {
			return true, err
		}
		return true, e.encode(reflect.ValueOf(d))
	}
	return false, nil
}

const hexDigits = "0123456789abcdef"

func (e *encoder) str(s string) {
	e.buf.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"':
			e.buf.WriteString(`\"`)
		case r == '\\':
			e.buf.WriteString(`\\`)
		case r == '\n':
			e.buf.WriteString(`\n`)
		case r == '\r':
			e.buf.WriteString(`\r`)
		case r == '\t':
			e.buf.WriteString(`\t`)
		case r == '\b':
			e.buf.WriteString(`\b`)
		case r == '\f':
			e.buf.WriteString(`\f`)
		case r < 0x20 || (e.ascii && r == 0x7f):
			if r == 0x7f {
				e.buf.WriteRune(r)
				continue
			}
			e.buf.WriteString(`\u00`)
			e.buf.WriteByte(hexDigits[r>>4])
			e.buf.WriteByte(hexDigits[r&0xf])
		case r >= utf8.RuneSelf && e.ascii:
			for _, u := range utf16.Encode([]rune{r}) {
				fmt.Fprintf(&e.buf, `\u%04x`, u)
			}
		default:
			e.buf.WriteRune(r)
		}
	}
	e.buf.WriteByte('"')
}

// Decode parses JSON into nil, bool, int64, float64, string, []any and
// Dict: the integers and the floats stay distinct, as in Python.
func Decode(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("Extra data")
	}
	return Numbers(v), nil
}

// Numbers replaces the json.Number values with int64 or float64 ones.
func Numbers(v any) any {
	switch t := v.(type) {
	case json.Number:
		s := t.String()
		if !strings.ContainsAny(s, ".eE") {
			if n, err := strconv.ParseInt(s, 10, 64); err == nil {
				return n
			}
			return t
		}
		f, err := t.Float64()
		if err != nil {
			return t
		}
		return f
	case map[string]any:
		for k, x := range t {
			t[k] = Numbers(x)
		}
	case []any:
		for i, x := range t {
			t[i] = Numbers(x)
		}
	}
	return v
}

// Normalize turns any serializable value into the types returned by Decode.
func Normalize(v any) (any, error) {
	b, err := JSON(v)
	if err != nil {
		return nil, err
	}
	return Decode(b)
}

// DecodeOrdered decodes a document keeping the order of its keys (Obj).
func DecodeOrdered(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	v, err := ordered(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("Extra data")
	}
	return v, nil
}

func ordered(dec *json.Decoder) (any, error) {
	t, err := dec.Token()
	if err != nil {
		return nil, err
	}
	d, ok := t.(json.Delim)
	if !ok {
		return Numbers(t), nil
	}
	if d == '[' {
		l := []any{}
		for dec.More() {
			v, err := ordered(dec)
			if err != nil {
				return nil, err
			}
			l = append(l, v)
		}
		_, err := dec.Token()
		return l, err
	}
	o := Obj{}
	for dec.More() {
		k, err := dec.Token()
		if err != nil {
			return nil, err
		}
		v, err := ordered(dec)
		if err != nil {
			return nil, err
		}
		o = append(o, KV{K: k.(string), V: v})
	}
	_, err = dec.Token()
	return o, err
}
