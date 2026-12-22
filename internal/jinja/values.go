package jinja

import (
	"encoding/json"
	"fmt"
	"iter"
	"math"
	"math/big"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"cwcloud-api/internal/py"
)

// The values of a template are those of python: nil, bool, int64 (*big.Int beyond),
// float64, string, Markup, time.Time and the types below.
type (
	// Markup is a string which is safe HTML.
	Markup string

	list  struct{ v []any }
	tuple struct {
		v     []any
		names []string // of a named tuple
	}
	entry struct{ k, v any }
	// dict keeps the order of its keys.
	dict struct {
		m map[string]*entry
		o []*entry
	}
	undef struct {
		hint   string
		obj    any
		hasObj bool
		name   any
		strict bool
	}
	// generator is consumed by the first loop, like those of python.
	generator struct {
		v    []any
		pos  int
		name string
	}
	rng  struct{ start, stop, step int64 }
	view struct {
		d    *dict
		kind string
	}
	fn struct {
		name string
		call func(f *frame, args []any, kw *dict) any
	}
	namespace struct{ d *dict }
	// object is a structure of the application.
	object struct{ rv reflect.Value }
)

// Error is an exception of the template: Class is the name of the python one.
type Error struct{ Class, Msg string }

func (e *Error) Error() string { return e.Msg }

const (
	syntaxError    = "TemplateSyntaxError"
	undefinedError = "UndefinedError"
	typeError      = "TypeError"
	valueError     = "ValueError"
	maxSize        = 1 << 28 // of a string or a list built by an operator
)

func raise(class, format string, args ...any) {
	panic(&Error{class, fmt.Sprintf(format, args...)})
}

func (u *undef) message() string {
	switch {
	case u.hint != "":
		return u.hint
	case !u.hasObj:
		return repr(u.name) + " is undefined"
	}
	t := typeName(u.obj)
	if u.obj != nil {
		t += " object"
	}
	if s, ok := text(u.name); ok {
		return repr(t) + " has no attribute " + repr(s)
	}
	return t + " has no element " + repr(u.name)
}

func (u *undef) fail() { raise(undefinedError, "%s", u.message()) }

// use is an operation that only a strict undefined value refuses.
func (u *undef) use() {
	if u.strict {
		u.fail()
	}
}

func newList(v []any) *list { return &list{v: v} }

func newDict() *dict { return &dict{m: map[string]*entry{}} }

// hash is the identity of a key of a dict: 1, 1.0 and True are the same one.
func hash(k any) string {
	switch t := k.(type) {
	case nil:
		return "n"
	case string:
		return "s" + t
	case Markup:
		return "s" + string(t)
	case bool:
		if t {
			return "i1"
		}
		return "i0"
	case int64:
		return "i" + strconv.FormatInt(t, 10)
	case *big.Int:
		return "i" + t.String()
	case float64:
		if t == math.Trunc(t) && !math.IsInf(t, 0) {
			b, _ := big.NewFloat(t).Int(nil)
			return "i" + b.String()
		}
		return "f" + strconv.FormatFloat(t, 'g', -1, 64)
	case *tuple:
		s := "t"
		for _, x := range t.v {
			h := hash(x)
			s += strconv.Itoa(len(h)) + ":" + h
		}
		return s
	case time.Time:
		return "d" + t.String()
	case *undef:
		t.use()
		return "u"
	case *list, *dict:
		raise(typeError, "unhashable type: '%s'", typeName(k))
	}
	return fmt.Sprintf("p%p", k)
}

func (d *dict) get(k any) (any, bool) {
	if e := d.m[hash(k)]; e != nil {
		return e.v, true
	}
	return nil, false
}

func (d *dict) set(k, v any) {
	h := hash(k)
	if e := d.m[h]; e != nil {
		e.v = v
		return
	}
	e := &entry{k, v}
	d.m[h] = e
	d.o = append(d.o, e)
}

func (d *dict) del(k any) {
	h := hash(k)
	if e := d.m[h]; e != nil {
		delete(d.m, h)
		d.o = slices.DeleteFunc(slices.Clone(d.o), func(x *entry) bool { return x == e })
	}
}

func (d *dict) copy() *dict {
	c := newDict()
	for _, e := range d.o {
		c.set(e.k, e.v)
	}
	return c
}

func (r rng) len() int64 {
	if r.step > 0 && r.start < r.stop {
		return (r.stop-r.start-1)/r.step + 1
	}
	if r.step < 0 && r.start > r.stop {
		return (r.start-r.stop-1)/-r.step + 1
	}
	return 0
}

func (v view) items() []any {
	out := make([]any, len(v.d.o))
	for i, e := range v.d.o {
		switch v.kind {
		case "keys":
			out[i] = e.k
		case "values":
			out[i] = e.v
		default:
			out[i] = &tuple{v: []any{e.k, e.v}}
		}
	}
	return out
}

// norm is the smallest integer type.
func norm(b *big.Int) any {
	if b.IsInt64() {
		return b.Int64()
	}
	return b
}

// fromGo converts a value of the application. The keys of the Go maps are sorted.
func fromGo(v any) any {
	switch t := v.(type) {
	case nil, bool, int64, float64, string, Markup, *big.Int, time.Time, *list, *dict, *undef, *fn, *tuple, *generator:
		return v
	case int:
		return int64(t)
	case json.Number:
		if b, ok := new(big.Int).SetString(t.String(), 10); ok {
			return norm(b)
		}
		f, _ := t.Float64()
		return f
	case py.Obj:
		d := newDict()
		for _, kv := range t {
			d.set(kv.K, fromGo(kv.V))
		}
		return d
	case interface{ Unwrap() any }:
		return fromGo(t.Unwrap())
	case func(args ...any) (any, error):
		return goFunc("function", t)
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Pointer:
		if rv.IsNil() {
			return nil
		}
		if rv.Elem().Kind() == reflect.Struct {
			if _, ok := rv.Elem().Interface().(time.Time); !ok {
				if u, ok := rv.Elem().Interface().(interface{ Unwrap() any }); ok {
					return fromGo(u.Unwrap())
				}
				return &object{rv.Elem()}
			}
		}
		return fromGo(rv.Elem().Interface())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return rv.Int()
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return norm(new(big.Int).SetUint64(rv.Uint()))
	case reflect.Float32, reflect.Float64:
		return rv.Float()
	case reflect.Bool:
		return rv.Bool()
	case reflect.String:
		return rv.String()
	case reflect.Slice, reflect.Array:
		l := make([]any, rv.Len())
		for i := range l {
			l[i] = fromGo(rv.Index(i).Interface())
		}
		return newList(l)
	case reflect.Map:
		keys := rv.MapKeys()
		sort.Slice(keys, func(i, j int) bool { return fmt.Sprint(keys[i]) < fmt.Sprint(keys[j]) })
		d := newDict()
		for _, k := range keys {
			d.set(fromGo(k.Interface()), fromGo(rv.MapIndex(k).Interface()))
		}
		return d
	case reflect.Struct:
		return &object{rv}
	}
	return py.Str(v)
}

// toGo is the opposite, for the functions of the application.
func toGo(v any) any {
	switch t := v.(type) {
	case Markup:
		return string(t)
	case *undef:
		return nil
	case *dict:
		o := py.Obj{}
		for _, e := range t.o {
			o = append(o, py.KV{K: str(e.k), V: toGo(e.v)})
		}
		return o
	case *list, *tuple, *generator, rng, view:
		out := []any{}
		for x := range all(v) {
			out = append(out, toGo(x))
		}
		return out
	}
	return v
}

func goFunc(name string, g func(args ...any) (any, error)) *fn {
	return &fn{name, func(_ *frame, args []any, kw *dict) any {
		in := make([]any, 0, len(args))
		for _, a := range args {
			in = append(in, toGo(a))
		}
		for _, e := range kw.o {
			in = append(in, toGo(e.v))
		}
		out, err := g(in...)
		if err != nil {
			raise("Exception", "%s", err)
		}
		return fromGo(out)
	}}
}

// field finds an attribute of a structure: by its json name, or its Go one.
func (o *object) field(name string) (any, bool) {
	t := o.rv.Type()
	for _, f := range reflect.VisibleFields(t) {
		if !f.IsExported() || f.Anonymous {
			continue
		}
		tag, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if tag == name || tag == "" && strings.EqualFold(f.Name, strings.ReplaceAll(name, "_", "")) {
			if fv, err := o.rv.FieldByIndexErr(f.Index); err == nil {
				return fromGo(fv.Interface()), true
			}
			return nil, true
		}
	}
	return nil, false
}

func typeName(v any) string {
	switch t := v.(type) {
	case nil:
		return "None"
	case bool:
		return "bool"
	case int64, *big.Int:
		return "int"
	case float64:
		return "float"
	case string:
		return "str"
	case Markup:
		return "markupsafe.Markup"
	case *list:
		return "list"
	case *tuple:
		return "tuple"
	case *dict:
		return "dict"
	case *undef:
		if t.strict {
			return "StrictUndefined"
		}
		return "Undefined"
	case *generator:
		return "generator"
	case rng:
		return "range"
	case view:
		return "dict_" + t.kind
	case *fn:
		return "function"
	case *macro:
		return "Macro"
	case *namespace:
		return "Namespace"
	case time.Time:
		return "datetime.datetime"
	case *object:
		return t.rv.Type().Name()
	}
	return "object"
}

// shortType is the name of the type in the messages of python.
func shortType(v any) string {
	if v == nil {
		return "NoneType"
	}
	n := typeName(v)
	return n[strings.LastIndexByte(n, '.')+1:]
}

func text(v any) (string, bool) {
	switch t := v.(type) {
	case string:
		return t, true
	case Markup:
		return string(t), true
	}
	return "", false
}

// like gives the type of the first string to the result of its method.
func like(v any, s string) any {
	if _, ok := v.(Markup); ok {
		return Markup(s)
	}
	return s
}

func str(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case Markup:
		return string(t)
	case *undef:
		t.use()
		return ""
	case time.Time:
		if _, off := t.Zone(); t.Location() != time.UTC && t.Location() != time.Local && off != 0 {
			return strings.Replace(py.ISOTZ(t), "T", " ", 1)
		}
		return py.Str(t)
	case *object:
		return strings.TrimSuffix(strings.TrimPrefix(repr(t), t.rv.Type().Name()+"("), ")")
	}
	return repr(v)
}

// classes are the globals which are classes: a template prints them when it forgets
// that "namespace" is one of them.
var classes = map[string]string{"range": "range", "dict": "dict", "namespace": "jinja2.utils.Namespace", "cycler": "jinja2.utils.Cycler", "joiner": "jinja2.utils.Joiner"}

func floatRepr(f float64) string {
	switch {
	case math.IsNaN(f):
		return "nan"
	case math.IsInf(f, 1):
		return "inf"
	case math.IsInf(f, -1):
		return "-inf"
	}
	return py.Float(f)
}

func repr(v any) string { return reprIn(v, nil) }

func reprIn(v any, parents []any) string {
	switch t := v.(type) {
	case nil:
		return "None"
	case bool:
		if t {
			return "True"
		}
		return "False"
	case int64:
		return strconv.FormatInt(t, 10)
	case *big.Int:
		return t.String()
	case float64:
		return floatRepr(t)
	case string:
		return reprStr(t)
	case Markup:
		return "Markup(" + reprStr(string(t)) + ")"
	case *undef:
		return "Undefined"
	case rng:
		if t.step != 1 {
			return fmt.Sprintf("range(%d, %d, %d)", t.start, t.stop, t.step)
		}
		return fmt.Sprintf("range(%d, %d)", t.start, t.stop)
	case time.Time:
		s := fmt.Sprintf("datetime.datetime(%d, %d, %d, %d, %d", t.Year(), int(t.Month()), t.Day(), t.Hour(), t.Minute())
		if us := t.Nanosecond() / 1000; us != 0 || t.Second() != 0 {
			s += fmt.Sprintf(", %d", t.Second())
			if us != 0 {
				s += fmt.Sprintf(", %d", us)
			}
		}
		return s + ")"
	case *macro:
		return "<Macro " + repr(t.def.name) + ">"
	case *fn:
		if c := classes[t.name]; c != "" {
			return "<class '" + c + "'>"
		}
		return "<function " + t.name + ">"
	case *loop:
		return fmt.Sprintf("<LoopContext %d/%d>", t.index0+1, t.length())
	case *generator:
		return "<generator object " + t.name + ">"
	case *namespace:
		return "<Namespace " + reprIn(t.d, parents) + ">"
	case *object:
		var parts []string
		for _, f := range reflect.VisibleFields(t.rv.Type()) {
			if f.IsExported() && !f.Anonymous {
				name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
				if name == "" {
					name = strings.ToLower(f.Name)
				}
				x, _ := t.field(name)
				parts = append(parts, name+"="+repr(x))
			}
		}
		return t.rv.Type().Name() + "(" + strings.Join(parts, " ") + ")"
	}
	for _, p := range parents {
		if p == v {
			switch v.(type) {
			case *list:
				return "[...]"
			case *dict:
				return "{...}"
			}
			return "(...)"
		}
	}
	if len(parents) > maxDepth {
		raise("RecursionError", "maximum recursion depth exceeded while getting the repr of an object")
	}
	var open, end string
	var items []any
	switch t := v.(type) {
	case *list:
		open, end, items = "[", "]", t.v
	case *tuple:
		if open, end, items = "(", ")", t.v; len(items) == 1 {
			end = ",)"
		}
	case view:
		open, end, items = "dict_"+t.kind+"([", "])", t.items()
	case *dict:
		parents = append(parents, v)
		var b strings.Builder
		b.WriteByte('{')
		for i, e := range t.o {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(reprIn(e.k, parents) + ": " + reprIn(e.v, parents))
		}
		return b.String() + "}"
	default:
		return "<" + typeName(v) + " object>"
	}
	if _, isView := v.(view); !isView {
		parents = append(parents, v)
	}
	var b strings.Builder
	b.WriteString(open)
	for i, x := range items {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(reprIn(x, parents))
	}
	return b.String() + end
}

func reprStr(s string) string {
	q := byte('\'')
	if strings.Contains(s, "'") && !strings.Contains(s, `"`) {
		q = '"'
	}
	var b strings.Builder
	b.WriteByte(q)
	for _, r := range s {
		switch {
		case r == rune(q) || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r < 0x20 || r == 0x7f || r > 0x7f && r <= 0xff && !unicode.IsPrint(r):
			fmt.Fprintf(&b, `\x%02x`, r)
		case r > 0xff && !unicode.IsPrint(r) && r <= 0xffff:
			fmt.Fprintf(&b, `\u%04x`, r)
		case r > 0xffff && !unicode.IsPrint(r):
			fmt.Fprintf(&b, `\U%08x`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte(q)
	return b.String()
}

func truth(v any) bool {
	switch t := v.(type) {
	case nil:
		return false
	case bool:
		return t
	case int64:
		return t != 0
	case *big.Int:
		return t.Sign() != 0
	case float64:
		return t != 0
	case *undef:
		t.use()
		return false
	case string, Markup, *list, *tuple, *dict, rng, view:
		n, _ := length(v)
		return n > 0
	}
	return true
}

func length(v any) (int64, bool) {
	switch t := v.(type) {
	case string:
		return int64(utf8.RuneCountInString(t)), true
	case Markup:
		return int64(utf8.RuneCountInString(string(t))), true
	case *list:
		return int64(len(t.v)), true
	case *tuple:
		return int64(len(t.v)), true
	case *dict:
		return int64(len(t.o)), true
	case view:
		return int64(len(t.d.o)), true
	case rng:
		return t.len(), true
	case *loop:
		return t.length(), true
	case *undef:
		t.use()
		return 0, true
	}
	return 0, false
}

func mustLen(v any) int64 {
	n, ok := length(v)
	if !ok {
		raise(typeError, "object of type '%s' has no len()", shortType(v))
	}
	return n
}

// iterate is iter(v): nil when v isn't iterable.
func iterate(v any) func() (any, bool) {
	slice := func(l []any) func() (any, bool) {
		i := -1
		return func() (any, bool) {
			if i++; i < len(l) {
				return l[i], true
			}
			return nil, false
		}
	}
	switch t := v.(type) {
	case string:
		pos := 0
		return func() (any, bool) {
			if pos >= len(t) {
				return nil, false
			}
			_, n := utf8.DecodeRuneInString(t[pos:])
			pos += n
			return t[pos-n : pos], true
		}
	case Markup:
		return iterate(string(t))
	case *list:
		i := -1
		return func() (any, bool) { // the loop sees the items added meanwhile
			if i++; i < len(t.v) {
				return t.v[i], true
			}
			return nil, false
		}
	case *tuple:
		return slice(t.v)
	case view:
		return watched(t.d, slice(t.items()))
	case *dict:
		return watched(t, slice(view{t, "keys"}.items()))
	case rng:
		i, n := int64(-1), t.len()
		return func() (any, bool) {
			if i++; i < n {
				return t.start + i*t.step, true
			}
			return nil, false
		}
	case *generator:
		return func() (any, bool) {
			if t.pos < len(t.v) {
				t.pos++
				return t.v[t.pos-1], true
			}
			return nil, false
		}
	case *undef:
		t.use()
		return slice(nil)
	case *loop:
		return t.next
	}
	return nil
}

func watched(d *dict, next func() (any, bool)) func() (any, bool) {
	n := len(d.o)
	return func() (any, bool) {
		if len(d.o) != n {
			raise("RuntimeError", "dictionary changed size during iteration")
		}
		return next()
	}
}

func mustIter(v any) func() (any, bool) {
	it := iterate(v)
	if it == nil {
		raise(typeError, "'%s' object is not iterable", shortType(v))
	}
	return it
}

func all(v any) iter.Seq[any] {
	next := mustIter(v)
	return func(yield func(any) bool) {
		for {
			x, ok := next()
			if !ok || !yield(x) {
				return
			}
		}
	}
}

func collect(v any) []any {
	if r, ok := v.(rng); ok && r.len() > maxSize {
		raise("MemoryError", "")
	}
	out := []any{}
	for x := range all(v) {
		out = append(out, x)
	}
	return out
}

func isNumber(v any) bool {
	switch v.(type) {
	case bool, int64, *big.Int, float64:
		return true
	}
	return false
}

// integer is v as an integer, when it's an int or a bool.
func integer(v any) (*big.Int, bool) {
	switch t := v.(type) {
	case int64:
		return big.NewInt(t), true
	case *big.Int:
		return t, true
	case bool:
		if t {
			return big.NewInt(1), true
		}
		return new(big.Int), true
	}
	return nil, false
}

func float(v any) float64 {
	if f, ok := v.(float64); ok {
		return f
	}
	b, ok := integer(v)
	if !ok {
		if u, ok := v.(*undef); ok {
			u.fail()
		}
		raise(typeError, "must be real number, not %s", shortType(v))
	}
	f, _ := new(big.Float).SetInt(b).Float64()
	if math.IsInf(f, 0) {
		raise("OverflowError", "int too large to convert to float")
	}
	return f
}

func toInt(v any) int64 {
	b, ok := integer(v)
	if !ok {
		if u, ok := v.(*undef); ok {
			u.fail()
		}
		raise(typeError, "'%s' object cannot be interpreted as an integer", shortType(v))
	}
	if !b.IsInt64() {
		raise("OverflowError", "Python int too large to convert to C ssize_t")
	}
	return b.Int64()
}

func numCmp(a, b any) (int, bool) {
	x, ok1 := integer(a)
	y, ok2 := integer(b)
	if ok1 && ok2 {
		return x.Cmp(y), true
	}
	f, fok := a.(float64)
	g, gok := b.(float64)
	if fok && math.IsNaN(f) || gok && math.IsNaN(g) {
		return 0, false
	}
	if fok && math.IsInf(f, 0) || gok && math.IsInf(g, 0) || fok && gok {
		if !fok {
			f = 0
		}
		if !gok {
			g = 0
		}
		if f < g {
			return -1, true
		} else if f > g {
			return 1, true
		}
		return 0, true
	}
	if fok {
		return big.NewFloat(f).Cmp(new(big.Float).SetInt(y)), true
	}
	return new(big.Float).SetInt(x).Cmp(big.NewFloat(g)), true
}

func items(v any) ([]any, string) {
	switch t := v.(type) {
	case *list:
		return t.v, "list"
	case *tuple:
		return t.v, "tuple"
	}
	return nil, ""
}

func equal(a, b any) bool {
	if u, ok := a.(*undef); ok {
		u.use()
		_, ok = b.(*undef)
		return ok
	}
	if u, ok := b.(*undef); ok {
		u.use()
		return false
	}
	if isNumber(a) && isNumber(b) {
		c, ok := numCmp(a, b)
		return ok && c == 0
	}
	if x, ok := text(a); ok {
		y, ok := text(b)
		return ok && x == y
	}
	if x, kind := items(a); kind != "" {
		y, other := items(b)
		return kind == other && slices.EqualFunc(x, y, equal)
	}
	switch t := a.(type) {
	case *dict:
		o, ok := b.(*dict)
		if !ok || len(o.o) != len(t.o) {
			return false
		}
		for h, e := range t.m {
			if x := o.m[h]; x == nil || !equal(e.v, x.v) {
				return false
			}
		}
		return true
	case time.Time:
		o, ok := b.(time.Time)
		return ok && t.Equal(o)
	case rng:
		o, ok := b.(rng)
		return ok && t.len() == o.len() && (t.len() == 0 || t.start == o.start && (t.len() == 1 || t.step == o.step))
	case *object:
		o, ok := b.(*object)
		return ok && t.rv.Type() == o.rv.Type() && reflect.DeepEqual(t.rv.Interface(), o.rv.Interface())
	case view:
		o, ok := b.(view)
		return ok && equal(newList(t.items()), newList(o.items()))
	}
	return a == b
}

// compare evaluates <, <=, > and >=.
func compare(op string, a, b any) bool {
	ok := false
	c := 0
	switch {
	case isNumber(a) && isNumber(b):
		if c, ok = numCmp(a, b); !ok {
			return false
		}
	default:
		if u, is := a.(*undef); is {
			u.fail()
		}
		if u, is := b.(*undef); is {
			u.fail()
		}
		if x, is := text(a); is {
			var y string
			if y, ok = text(b); ok {
				c = strings.Compare(x, y)
			}
		} else if x, kind := items(a); kind != "" {
			y, other := items(b)
			if ok = kind == other; ok {
				for i := range min(len(x), len(y)) {
					if !equal(x[i], y[i]) {
						return compare(op, x[i], y[i])
					}
				}
				c = len(x) - len(y)
			}
		} else if x, is := a.(time.Time); is {
			var y time.Time
			if y, ok = b.(time.Time); ok {
				c = x.Compare(y)
			}
		}
	}
	if !ok {
		raise(typeError, "'%s' not supported between instances of '%s' and '%s'", op, shortType(a), shortType(b))
	}
	switch op {
	case "<":
		return c < 0
	case "<=":
		return c <= 0
	case ">":
		return c > 0
	}
	return c >= 0
}

func contains(seq, v any) bool {
	switch t := seq.(type) {
	case string, Markup:
		s, _ := text(t)
		x, ok := text(v)
		if !ok {
			raise(typeError, "'in <string>' requires string as left operand, not %s", shortType(v))
		}
		return strings.Contains(s, x)
	case *dict:
		_, ok := t.get(v)
		return ok
	case view:
		if t.kind == "keys" {
			return contains(t.d, v)
		}
	case rng:
		b, ok := integer(v)
		if f, is := v.(float64); is && f == math.Trunc(f) {
			b, ok = big.NewInt(int64(f)), true
		}
		if !ok || !b.IsInt64() {
			return false
		}
		n := b.Int64()
		if t.step > 0 && (n < t.start || n >= t.stop) || t.step < 0 && (n > t.start || n <= t.stop) {
			return false
		}
		return (n-t.start)%t.step == 0
	}
	it := iterate(seq)
	if it == nil {
		raise(typeError, "argument of type '%s' is not a container or iterable", shortType(seq))
	}
	for {
		x, ok := it()
		if !ok {
			return false
		}
		if equal(x, v) {
			return true
		}
	}
}

func arith(op string, a, b any) any {
	for _, v := range []any{a, b} {
		if u, ok := v.(*undef); ok {
			if s, isStr := text(a); isStr && op == "%" { // "%s" % undefined
				return percent(a, s, b)
			}
			u.fail()
		}
	}
	x, xi := integer(a)
	y, yi := integer(b)
	if xi && yi {
		switch op {
		case "+":
			return norm(new(big.Int).Add(x, y))
		case "-":
			return norm(new(big.Int).Sub(x, y))
		case "*":
			return norm(new(big.Int).Mul(x, y))
		case "/", "//", "%":
			if y.Sign() == 0 {
				if op == "/" {
					raise("ZeroDivisionError", "division by zero")
				}
				raise("ZeroDivisionError", "integer division or modulo by zero")
			}
			if op == "/" {
				if x.Sign() == 0 && y.Sign() < 0 {
					return math.Copysign(0, -1)
				}
				f, _ := new(big.Rat).SetFrac(x, y).Float64()
				if math.IsInf(f, 0) {
					raise("OverflowError", "integer division result too large for a float")
				}
				return f
			}
			q, r := new(big.Int).QuoRem(x, y, new(big.Int))
			if r.Sign() != 0 && r.Sign() != y.Sign() { // python rounds down
				q.Sub(q, big.NewInt(1))
				r.Add(r, y)
			}
			if op == "//" {
				return norm(q)
			}
			return norm(r)
		case "**":
			if y.Sign() >= 0 {
				if !y.IsInt64() || float64(x.BitLen())*float64(y.Int64()) > 1<<22 {
					if x.BitLen() > 1 {
						raise("MemoryError", "")
					}
					y = new(big.Int).And(y, big.NewInt(1))
					y.Add(y, big.NewInt(2))
				}
				return norm(new(big.Int).Exp(x, y, nil))
			}
			if x.Sign() == 0 {
				raise("ZeroDivisionError", "zero to a negative power")
			}
			return pow(float(a), float(b))
		}
	}
	if isNumber(a) && isNumber(b) {
		f, g := float(a), float(b)
		switch op {
		case "+":
			return f + g
		case "-":
			return f - g
		case "*":
			return f * g
		case "**":
			if f == 0 && g < 0 {
				raise("ZeroDivisionError", "zero to a negative power")
			}
			r := pow(f, g)
			if math.IsInf(r, 0) && !math.IsInf(f, 0) && !math.IsInf(g, 0) {
				raise("OverflowError", "(34, 'Result too large')")
			}
			if math.IsNaN(r) && !math.IsNaN(f) && !math.IsNaN(g) {
				raise(typeError, "the complex numbers aren't supported")
			}
			return r
		}
		if g == 0 {
			if op == "/" {
				raise("ZeroDivisionError", "division by zero")
			}
			raise("ZeroDivisionError", "division by zero")
		}
		if op == "/" {
			return f / g
		}
		m := math.Mod(f, g)
		q := (f - m) / g
		if m != 0 {
			if (g < 0) != (m < 0) {
				m += g
				q--
			}
		} else {
			m = math.Copysign(0, g)
		}
		if op == "%" {
			return m
		}
		if q == 0 {
			return math.Copysign(0, f/g)
		}
		r := math.Floor(q)
		if q-r > 0.5 {
			r++
		}
		return r
	}
	s, aStr := text(a)
	t, bStr := text(b)
	switch op {
	case "+":
		if aStr && bStr {
			if isMarkup(a) || isMarkup(b) {
				return escape(a) + escape(b)
			}
			return s + t
		}
		l, k1 := items(a)
		r, k2 := items(b)
		if k1 != "" && k1 == k2 {
			joined := slices.Concat([]any{}, l, r)
			if k1 == "tuple" {
				return &tuple{v: joined}
			}
			return newList(joined)
		}
		if aStr {
			raise(typeError, `can only concatenate str (not "%s") to str`, shortType(b))
		}
		if k1 != "" {
			raise(typeError, `can only concatenate %s (not "%s") to %s`, k1, shortType(b), k1)
		}
	case "*":
		if xi {
			a, b, y, yi, s, aStr = b, a, x, true, t, bStr
		}
		l, kind := items(a)
		if yi && (aStr || kind != "") {
			n := 0
			if y.Sign() > 0 {
				if !y.IsInt64() || float64(max(len(s), len(l)))*float64(y.Int64()) > maxSize {
					raise("MemoryError", "")
				}
				if n = int(y.Int64()); len(s)+len(l) == 0 {
					n = 0
				}
			}
			switch kind {
			case "":
				return like(a, strings.Repeat(s, n))
			case "tuple":
				return &tuple{v: slices.Repeat(l, n)}
			}
			return newList(slices.Repeat(l, n))
		}
	case "%":
		if aStr {
			return percent(a, s, b)
		}
	case "-":
		if d, ok := a.(time.Time); ok {
			if e, ok := b.(time.Time); ok {
				return py.Str(d.Sub(e))
			}
		}
	}
	name := op
	if op == "**" {
		name = "** or pow()"
	}
	raise(typeError, "unsupported operand type(s) for %s: '%s' and '%s'", name, shortType(a), shortType(b))
	return nil
}

// pow is rounded like the one of the C library for the usual exponents, the halves
// and the integers, for which math.Pow is a few units away.
func pow(x, y float64) float64 {
	n := math.Abs(2 * y)
	r := math.Pow(x, y)
	if x <= 0 && y != math.Trunc(y) || x == 0 || n != math.Trunc(n) || n > 1024 || r == 0 || math.IsInf(r, 0) || math.IsNaN(r) {
		return r
	}
	const prec = 256
	b := new(big.Float).SetPrec(prec).SetFloat64(math.Abs(x))
	if int(n)%2 == 1 {
		b.Sqrt(b)
	} else {
		n /= 2
	}
	p := new(big.Float).SetPrec(prec).SetInt64(1)
	for i := int(n); i > 0; i >>= 1 {
		if i&1 == 1 {
			p.Mul(p, b)
		}
		b.Mul(b, b)
	}
	if y < 0 {
		p.Quo(new(big.Float).SetPrec(prec).SetInt64(1), p)
	}
	f, _ := p.Float64()
	return math.Copysign(f, r)
}

func isMarkup(v any) bool { _, ok := v.(Markup); return ok }

var escaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "'", "&#39;", `"`, "&#34;")

func escape(v any) Markup {
	if m, ok := v.(Markup); ok {
		return m
	}
	return Markup(escaper.Replace(str(v)))
}

func isSpace(r rune) bool { return unicode.IsSpace(r) || r >= 0x1c && r <= 0x1f }

// sortValues is sorted(): stable, and an error for the values without an order.
func sortValues(v []any, key func(any) any, reverse bool) []any {
	type kv struct{ k, v any }
	l := make([]kv, len(v))
	for i, x := range v {
		l[i] = kv{key(x), x}
	}
	slices.SortStableFunc(l, func(a, b kv) int {
		if reverse {
			a, b = b, a
		}
		if compare("<", a.k, b.k) {
			return -1
		}
		if compare("<", b.k, a.k) {
			return 1
		}
		return 0
	})
	out := make([]any, len(v))
	for i, x := range l {
		out[i] = x.v
	}
	return out
}
