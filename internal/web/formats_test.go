package web

import (
	"encoding/json"
	"os"
	"testing"

	"cwcloud-api/internal/py"
)

// testdata/formats.json holds what the former implementation (pydantic) answers.
func TestFormats(t *testing.T) {
	b, err := os.ReadFile("testdata/formats.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Format, Value, Type, Msg string
		Input                    json.RawMessage
	}
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		in, err := py.Decode(c.Input)
		if err != nil {
			t.Fatal(err)
		}
		v := &validator{}
		out := v.check(&schema{Type: "string", Format: c.Format}, in, nil)
		switch {
		case c.Msg == "" && (len(v.errs) > 0 || out != c.Value):
			t.Errorf("%s %s: got %v %v, want %s", c.Format, c.Input, out, v.errs, c.Value)
		case c.Msg != "" && len(v.errs) == 0:
			t.Errorf("%s %s: accepted, want %s", c.Format, c.Input, c.Msg)
		case c.Msg != "" && (v.errs[0].Msg != c.Msg || v.errs[0].Type != c.Type):
			t.Errorf("%s %s: got %s, want %s", c.Format, c.Input, v.errs[0].Msg, c.Msg)
		}
	}
}
