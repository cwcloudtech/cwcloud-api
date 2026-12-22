package tracker

import (
	"encoding/json"
	"os"
	"testing"

	"cwcloud-api/internal/py"
)

// The expected values come from the former Python implementation.
func TestAgentParity(t *testing.T) {
	b, err := os.ReadFile(py.Env("AGENTS_CORPUS", "testdata/agents.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		UA  string
		Out py.Dict
	}
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		got := Agent(c.UA)
		details, want := got["details"].(py.Dict), c.Out["details"].(py.Dict)
		for _, k := range []string{"device", "os", "browser"} {
			if got[k] != c.Out[k] {
				t.Errorf("Agent(%q): %s = %v, want %v", c.UA, k, got[k], c.Out[k])
			}
		}
		if details["brand"] != want["brand"] || details["type"] != want["type"] {
			t.Errorf("Agent(%q): details = %v, want %v", c.UA, details, want)
		}
	}
}
