package monitor

import (
	"encoding/json"
	"os"
	"testing"
)

// The expected values were produced by the python functions of utils/observability/monitor.
func TestUtilsParity(t *testing.T) {
	b, err := os.ReadFile("testdata/utils.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases struct {
		Status []struct {
			Pattern string
			Status  int
			OK      any // an object when python raised an error
		}
		TCP []struct {
			In string
			OK bool
		}
	}
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases.Status {
		if got := matches(c.Status, c.Pattern); got != (c.OK == true) {
			t.Errorf("matches(%d, %q) = %v, want %v", c.Status, c.Pattern, got, c.OK)
		}
	}
	for _, c := range cases.TCP {
		if got := IsTCPURL(c.In); got != c.OK {
			t.Errorf("IsTCPURL(%q) = %v, want %v", c.In, got, c.OK)
		}
	}
}
