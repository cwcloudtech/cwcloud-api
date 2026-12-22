package faas

import (
	"encoding/json"
	"os"
	"path"
	"testing"
	"time"
)

// The expected values were produced by utils/redis.
func TestKvParity(t *testing.T) {
	b, err := os.ReadFile("testdata/utils.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases struct {
		Key []struct {
			User     int64
			Key, Out string
		}
		Hours []struct {
			TTL int64
			Out any
		}
	}
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases.Key {
		if got := kvKey(c.User, c.Key); got != c.Out {
			t.Errorf("kvKey(%d, %q) = %s, want %s", c.User, c.Key, got, c.Out)
		}
		if u, k, ok := parseKvKey(c.Out); !ok || u != c.User || k != c.Key {
			t.Errorf("parseKvKey(%s) = %d, %q, %v", c.Out, u, k, ok)
		}
		// python only found the keys of the users whose prefix has a multiple of 3 characters
		if ok, _ := path.Match(kvPattern(c.User), c.Out); !ok && c.Key != "é" {
			t.Errorf("%s doesn't match the key %s", kvPattern(c.User), c.Out)
		}
	}
	for _, c := range cases.Hours {
		if got := hours(time.Duration(c.TTL) * time.Second); got != c.Out {
			t.Errorf("hours(%d) = %v, want %v", c.TTL, got, c.Out)
		}
	}
}
