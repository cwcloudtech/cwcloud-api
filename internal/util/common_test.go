package util

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"cwcloud-api/internal/py"
)

// The reference is the output of the helpers of the Python version (utils/common.py,
// date.py, list.py and security.py), extended booleans in any case included.
func TestCommonHelpers(t *testing.T) {
	b, err := os.ReadFile("testdata/common.json")
	if err != nil {
		t.Fatal(err)
	}
	v, err := py.Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	date := func(last bool) func(any) any {
		return func(v any) any {
			d, ok := ParseDate(context.Background(), v, last)
			if !ok {
				return []any{false, nil}
			}
			return []any{true, py.Str(d)}
		}
	}
	env := func(read func() any) func(any) any {
		return func(v any) any {
			if v == nil {
				os.Unsetenv("XX_T")
			} else {
				t.Setenv("XX_T", v.(string))
			}
			return read()
		}
	}
	str := func(f func(string) any) func(any) any { return func(v any) any { return f(py.AsStr(v)) } }
	helpers := map[string]func(any) any{
		"IsBoolean": func(v any) any { return py.IsBoolean(v) }, "IsNotEmpty": func(v any) any { return py.IsNotEmpty(v) },
		"IsEmpty": func(v any) any { return py.IsEmpty(v) }, "IsTrue": func(v any) any { return py.IsTrue(v) },
		"IsFalse": func(v any) any { return py.IsFalse(v) }, "IsNumeric": func(v any) any { return py.IsNumeric(v) },
		"IsDisabled": func(v any) any { return py.IsDisabled(v) }, "IsUUID": str(func(s string) any { return py.IsUUID(s) }),
		"SanitizeMetricName": str(func(s string) any { return py.SanitizeMetricName(s) }),
		"SanitizeHeaderName": str(func(s string) any { return py.SanitizeHeaderName(s) }),
		"IsHTTPStatusCode":   func(v any) any { s, ok := v.(string); return ok && py.IsHTTPStatusCode(s) },
		"IsDurationValid":    func(v any) any { return py.IsNotEmpty(v) && v != int64(-1) },
		"JoinList":           func(v any) any { return JoinList(v) }, "SplitList": func(v any) any { return SplitList(v) },
		"IsEmail":     func(v any) any { return IsEmail(v) },
		"IsForbidden": str(func(s string) any { return IsForbidden(s) }),
		"CheckPassword": str(func(s string) any {
			if code := CheckPassword(s); code != "" {
				return py.Dict{"status": false, "i18n_code": code}
			}
			return py.Dict{"status": true}
		}),
		"ParseDate": date(false), "ParseDateLastHour": date(true),
		"IsResponseOK": func(v any) any { n, _ := py.Int(v); return py.IsResponseOK(int(n)) },
		"EnvInt":       env(func() any { return py.EnvInt("XX_T", 7) }), "EnvFloat": env(func() any { return py.EnvFloat("XX_T", py.Ptr(1.5)) }),
		"EnvBool": env(func() any { return py.EnvBool("XX_T", false) }), "EnvBoolTrue": env(func() any { return py.EnvBool("XX_T", true) }),
	}
	norm := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	for _, c := range v.([]any) {
		c := c.([]any)
		name, in, want := c[0].(string), c[1], c[2]
		if got := helpers[name](in); norm(got) != norm(want) && !reflect.DeepEqual(got, want) {
			t.Errorf("%s(%#v) = %s, want %s", name, in, norm(got), norm(want))
		}
	}
}
