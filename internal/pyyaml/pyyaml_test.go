package pyyaml

import (
	"os"
	"testing"

	"cwcloud-api/internal/py"
)

// The expected values of testdata/cases.json were written by PyYAML 6.0.5.
func cases(t *testing.T, name string) []any {
	b, err := os.ReadFile("testdata/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	v, err := py.DecodeOrdered(b)
	if err != nil {
		t.Fatal(err)
	}
	return py.AsList(v.(py.Obj).Get(name))
}

func TestDump(t *testing.T) {
	for _, c := range cases(t, "dump") {
		c := py.AsList(c)
		if got := Dump(c[0]); got != c[1] {
			t.Errorf("%s\npython %q\ngo     %q", py.MustDumps(c[0]), c[1], got)
		}
		if back, err := LoadJSON([]byte(py.AsStr(c[1]))); err != nil || Dump(back) != c[1] {
			t.Errorf("%q is read as %s, %v", c[1], py.MustDumps(back), err)
		}
	}
}

func TestLoad(t *testing.T) {
	for _, c := range cases(t, "load") {
		c := py.AsList(c)
		got, err := LoadJSON([]byte(py.AsStr(c[0])))
		if refused := c[1] == "ERR" || c[1] == "VAL"; refused != (err != nil) {
			t.Errorf("%q: python %s, go %v %v", c[0], c[1], got, err)
		} else if s := py.MustDumps(got); err == nil && s != c[1] {
			t.Errorf("%q\npython %s\ngo     %s", c[0], c[1], s)
		}
	}
}
