package faas

import (
	"encoding/json"
	"os"
	"testing"
	"time"
)

// The expected values come from croniter (valid) and apscheduler (next, error).
func TestCron(t *testing.T) {
	path := "testdata/cron.json"
	if p := os.Getenv("CRON_CASES"); p != "" {
		path = p
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Expr         string
		Valid, Error bool
		Next         []string
	}
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		if got := ValidCron(c.Expr); got != c.Valid {
			t.Errorf("ValidCron(%q) = %v", c.Expr, got)
			continue
		}
		cron, err := ParseCron(c.Expr)
		if (err != nil) != (c.Next == nil) {
			t.Errorf("ParseCron(%q): %v, expected %v", c.Expr, err, c.Next)
			continue
		}
		at := time.Date(2026, 12, 22, 16, 47, 30, 0, time.UTC)
		for i := 0; err == nil && i < len(c.Next); i++ {
			at = cron.Next(at)
			if got := at.Format("2006-01-02T15:04"); got != c.Next[i] {
				t.Errorf("%q: run %d at %s, expected %s", c.Expr, i, got, c.Next[i])
				break
			}
		}
	}
}
