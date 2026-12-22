// Package py carries the loose value semantics the API contract was built on
// (what counts as empty, true or numeric), so that every weakly typed payload,
// environment variable and jsonb column keeps being read the same way.
package py

import (
	"encoding/base64"
	"fmt"
	"math"
	"os"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Dict is a weakly typed JSON object.
type Dict = map[string]any

var (
	emptyStrings = map[string]bool{"": true, "null": true, "nil": true, "false": true, "none": true, "undef": true, "undefined": true}
	falseStrings = map[string]bool{"false": true, "ko": true, "no": true, "off": true}
	boolStrings  = map[string]bool{"true": true, "false": true, "ok": true, "ko": true, "yes": true, "no": true}

	numericRe      = regexp.MustCompile(`^[0-9\.]+\n?$`)
	uuidRe         = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89a-bA-B][0-9a-f]{3}-[0-9a-f]{12}$`)
	notMetricChars = regexp.MustCompile(`[^a-zA-Z0-9]`)
)

// Deref follows pointers: a nil pointer is nil.
func Deref(v any) any {
	if v == nil {
		return nil
	}
	rv := reflect.ValueOf(v)
	for rv.Kind() == reflect.Pointer || rv.Kind() == reflect.Interface {
		if rv.IsNil() {
			return nil
		}
		rv = rv.Elem()
	}
	return rv.Interface()
}

// unwrapper is implemented by the jsonb columns.
type unwrapper interface{ Unwrap() any }

// IsNotEmpty: false for nil, false, 0, empty collections and the strings
// "", null, nil, false, none, undef and undefined (whatever the case).
func IsNotEmpty(v any) bool {
	v = Deref(v)
	if u, ok := v.(unwrapper); ok {
		v = u.Unwrap()
	}
	switch t := v.(type) {
	case nil:
		return false
	case bool:
		return t
	case string:
		return !emptyStrings[strings.ToLower(t)]
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Bool:
		return rv.Bool()
	case reflect.String:
		return !emptyStrings[strings.ToLower(rv.String())]
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return rv.Int() != 0
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return rv.Uint() != 0
	case reflect.Float32, reflect.Float64:
		return rv.Float() != 0
	case reflect.Slice, reflect.Map, reflect.Array:
		return rv.Len() > 0
	}
	return true
}

// IsEmpty is the opposite of IsNotEmpty.
func IsEmpty(v any) bool { return !IsNotEmpty(v) }

// IsTrue: not empty, and not one of false, ko, no or off.
func IsTrue(v any) bool {
	v = Deref(v)
	if b, ok := v.(bool); ok {
		return b
	}
	return IsNotEmpty(v) && !falseStrings[strings.ToLower(Str(v))]
}

// IsFalse is the opposite of IsTrue.
func IsFalse(v any) bool { return !IsTrue(v) }

// IsBoolean tells whether the value reads as a boolean.
func IsBoolean(v any) bool {
	v = Deref(v)
	if v == nil {
		return false
	}
	if _, ok := v.(bool); ok {
		return true
	}
	return boolStrings[strings.ToLower(Str(v))]
}

// IsEmptyKey: the key is missing or its value is empty.
func IsEmptyKey(d Dict, key string) bool { return !IsNotEmptyKey(d, key) }

// IsNotEmptyKey: the key exists with a non empty value.
func IsNotEmptyKey(d Dict, key string) bool {
	v, ok := d[key]
	return ok && IsNotEmpty(v)
}

// GetOrElse is the value of the key, or def when it's empty.
func GetOrElse(d Dict, key string, def any) any {
	if IsEmptyKey(d, key) {
		return def
	}
	return d[key]
}

// DelKeyIfExists removes a non empty key.
func DelKeyIfExists(d Dict, key string) {
	if IsNotEmptyKey(d, key) {
		delete(d, key)
	}
}

// IsNumeric: a number, or a string of digits and dots.
func IsNumeric(v any) bool {
	v = Deref(v)
	if v == nil {
		return false
	}
	switch reflect.ValueOf(v).Kind() {
	case reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8,
		reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Float32, reflect.Float64:
		return true
	}
	return IsNotEmpty(v) && numericRe.MatchString(Str(v))
}

// IsNotNumeric is the opposite of IsNumeric.
func IsNotNumeric(v any) bool { return !IsNumeric(v) }

// IsDisabled: an empty setting, or one still holding the "changeit" placeholder.
func IsDisabled(v any) bool { return IsEmpty(v) || strings.Contains(Str(v), "changeit") }

// IsEnabled is the opposite of IsDisabled.
func IsEnabled(v any) bool { return !IsDisabled(v) }

// IsUUID tells whether the value is a lowercase v4 UUID.
func IsUUID(v string) bool { return uuidRe.MatchString(v) }

// SanitizeMetricName replaces everything but letters and digits with "_".
func SanitizeMetricName(name string) string { return notMetricChars.ReplaceAllString(name, "_") }

// SanitizeHeaderName capitalizes every part of a header name.
func SanitizeHeaderName(name string) string {
	parts := strings.Split(name, "-")
	for i, p := range parts {
		parts[i] = Capitalize(p)
	}
	return strings.Join(parts, "-")
}

// Capitalize upper-cases the first letter and lower-cases the others.
func Capitalize(s string) string {
	r := []rune(strings.ToLower(s))
	if len(r) > 0 {
		r[0] = unicode.ToUpper(r[0])
	}
	return string(r)
}

// IsResponseOK: a 2xx or 3xx status code.
func IsResponseOK(code int) bool { return code >= 200 && code < 400 }

// IsHTTPStatusCode accepts "200" as well as the "20*" patterns.
func IsHTTPStatusCode(code string) bool {
	if len(code) != 3 {
		return false
	}
	if strings.HasSuffix(code, "*") {
		n, err := strconv.Atoi(code[:2])
		return err == nil && n >= 10 && n <= 59
	}
	n, err := strconv.Atoi(code)
	return err == nil && n >= 100 && n <= 599
}

// Unbase64 decodes standard base64 text.
func Unbase64(s string) (string, error) {
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	return string(b), err
}

// Str renders a scalar like Python's str(): None, True, 1.0, 2026-12-22 10:00:00.
func Str(v any) string {
	v = Deref(v)
	switch t := v.(type) {
	case nil:
		return "None"
	case string:
		return t
	case bool:
		if t {
			return "True"
		}
		return "False"
	case float64:
		return Float(t)
	case float32:
		return Float(float64(t))
	case time.Time:
		return strings.Replace(ISO(t), "T", " ", 1)
	case error:
		return t.Error()
	case fmt.Stringer:
		return t.String()
	case unwrapper:
		return Str(t.Unwrap())
	}
	switch rv := reflect.ValueOf(v); rv.Kind() {
	case reflect.String:
		return rv.String()
	case reflect.Map, reflect.Slice, reflect.Struct, reflect.Array:
		s, err := Dumps(v)
		if err == nil {
			return s
		}
	}
	return fmt.Sprint(v)
}

// Float renders a float like Python's repr: 5.0, 0.1, 1e-05, 1e+16.
func Float(f float64) string {
	abs := f
	if abs < 0 {
		abs = -abs
	}
	if abs != 0 && (abs < 1e-4 || abs >= 1e16) {
		s := strconv.FormatFloat(f, 'e', -1, 64)
		return s
	}
	s := strconv.FormatFloat(f, 'f', -1, 64)
	if !strings.ContainsAny(s, ".IN") {
		s += ".0"
	}
	return s
}

// ISO is datetime.isoformat() of a naive datetime: the microseconds only when
// there are some.
func ISO(t time.Time) string {
	if t.Nanosecond()/1000 == 0 {
		return t.Format("2006-01-02T15:04:05")
	}
	return t.Format("2006-01-02T15:04:05.000000")
}

// ISOTZ is datetime.isoformat() of an aware datetime.
func ISOTZ(t time.Time) string { return ISO(t) + t.Format("-07:00") }

// NowISO is datetime.now().isoformat().
func NowISO() string { return ISO(time.Now()) }

// Int converts a loosely typed number (or numeric string) to an integer.
func Int(v any) (int64, bool) {
	v = Deref(v)
	switch t := v.(type) {
	case nil:
		return 0, false
	case string:
		n, err := strconv.ParseInt(strings.TrimSpace(t), 10, 64)
		return n, err == nil
	case bool:
		if t {
			return 1, true
		}
		return 0, true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return rv.Int(), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		u := rv.Uint()
		if u > math.MaxInt64 {
			return 0, false
		}
		return int64(u), true
	case reflect.Float32, reflect.Float64:
		return int64(rv.Float()), true
	}
	return 0, false
}

// ToFloat converts a loosely typed number (or numeric string) to a float.
func ToFloat(v any) (float64, bool) {
	v = Deref(v)
	switch t := v.(type) {
	case nil:
		return 0, false
	case float64:
		return t, true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
		return f, err == nil
	}
	if n, ok := Int(v); ok {
		if rv := reflect.ValueOf(v); rv.Kind() == reflect.Float32 {
			return rv.Float(), true
		}
		return float64(n), true
	}
	return 0, false
}

// Ptr is a pointer to v.
func Ptr[T any](v T) *T { return &v }

// Val is the pointed value, or the zero value of a nil pointer.
func Val[T any](p *T) T {
	if p == nil {
		var zero T
		return zero
	}
	return *p
}

// AsDict is v as a JSON object, nil when it isn't one.
func AsDict(v any) Dict {
	if u, ok := v.(unwrapper); ok {
		v = u.Unwrap()
	}
	d, _ := v.(Dict)
	return d
}

// AsList is v as a JSON array, nil when it isn't one.
func AsList(v any) []any {
	if u, ok := v.(unwrapper); ok {
		v = u.Unwrap()
	}
	l, _ := v.([]any)
	return l
}

// AsStr is v when it's a string, "" otherwise.
func AsStr(v any) string {
	s, _ := Deref(v).(string)
	return s
}

// Env is os.getenv(name, def): def only when the variable isn't set.
func Env(name, def string) string {
	if v, ok := os.LookupEnv(name); ok {
		return v
	}
	return def
}

// EnvOr is the variable, or def when it's empty.
func EnvOr(name, def string) string {
	if v := os.Getenv(name); IsNotEmpty(v) {
		return v
	}
	return def
}

// EnvInt is the variable when it's numeric, def otherwise.
func EnvInt(name string, def int) int {
	v := os.Getenv(name)
	if !IsNumeric(v) {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		panic(fmt.Sprintf("invalid integer for the environment variable %s", name))
	}
	return n
}

// EnvFloat is the variable when it's numeric, def otherwise.
func EnvFloat(name string, def *float64) *float64 {
	v := os.Getenv(name)
	if !IsNumeric(v) {
		return def
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		panic(fmt.Sprintf("invalid number for the environment variable %s", name))
	}
	return &f
}

// EnvBool is the variable read by IsTrue, def when it isn't set.
func EnvBool(name string, def bool) bool {
	if v, ok := os.LookupEnv(name); ok {
		return IsTrue(v)
	}
	return def
}
