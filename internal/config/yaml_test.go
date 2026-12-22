package config

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"cwcloud-api/internal/py"
)

// typed turns the scalars into {t: python type, v: str()}, like the reference.
func typed(v any) any {
	name := "str"
	switch t := v.(type) {
	case py.Dict:
		m := map[string]any{}
		for k, x := range t {
			m[k] = typed(x)
		}
		return m
	case []any:
		l := make([]any, len(t))
		for i, x := range t {
			l[i] = typed(x)
		}
		return l
	case nil:
		name = "NoneType"
	case bool:
		name = "bool"
	case int64:
		name = "int"
	case float64:
		name = "float"
	}
	return map[string]any{"t": name, "v": py.Str(v)}
}

// The reference is the output of PyYAML's safe_load.
func TestParseYAML(t *testing.T) {
	b, err := os.ReadFile("testdata/yaml.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		In  string
		Out any
		Err bool
	}
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		v, err := ParseYAML([]byte(c.In))
		if (err != nil) != c.Err {
			t.Errorf("%q: %v", c.In, err)
		} else if got := typed(v); err == nil && !reflect.DeepEqual(got, c.Out) {
			t.Errorf("%.80q\n got %v\nwant %v", c.In, got, c.Out)
		}
	}
}
