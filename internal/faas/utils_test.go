package faas

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
	"time"

	"cwcloud-api/internal/py"
)

// The expected values were produced by the python functions of utils/faas and utils/date.
func TestUtilsParity(t *testing.T) {
	b, err := os.ReadFile("testdata/utils.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases struct {
		Known []struct {
			In                              any
			Language, Callback, State, Kind bool
			Ext                             *string
		}
		Restructure []struct {
			In  string
			Out any
		}
	}
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases.Known {
		got := []bool{IsLanguage(c.In), IsCallbackType(c.In), IsState(c.In), IsTriggerKind(c.In)}
		if want := []bool{c.Language, c.Callback, c.State, c.Kind}; !reflect.DeepEqual(got, want) {
			t.Errorf("%#v: got %v, want %v", c.In, got, want)
		}
		if c.Ext != nil && Ext(c.In.(string)) != *c.Ext {
			t.Errorf("Ext(%q) = %s, want %s", c.In, Ext(c.In.(string)), *c.Ext)
		}
	}
	for _, c := range cases.Restructure {
		var in py.Dict
		_ = json.Unmarshal([]byte(c.In), &in)
		if got := RestructureCallbacks(in); !reflect.DeepEqual(any(got), c.Out) {
			t.Errorf("RestructureCallbacks(%s) = %v, want %v", c.In, got, c.Out)
		}
	}
}

// The dates were read by dateutil, which the scheduler has always used.
func TestExecutionTimeParity(t *testing.T) {
	b, err := os.ReadFile("testdata/dates.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		In, ISO string
		Offset  *int
	}
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	local := time.FixedZone("local", 2*3600)
	now := time.Date(2026, 6, 15, 12, 30, 45, 600, local)
	for _, c := range cases {
		got, ok := ExecutionTime(c.In, now)
		if !ok || c.ISO == "" {
			if ok != (c.ISO != "") {
				t.Errorf("ExecutionTime(%q) = %v, %v, want %q", c.In, got, ok, c.ISO)
			}
			continue
		}
		loc := local
		if c.Offset != nil {
			loc = time.FixedZone("", *c.Offset)
		}
		if want, err := time.ParseInLocation("2006-01-02T15:04:05", c.ISO, loc); err != nil || !got.Equal(want) {
			t.Errorf("ExecutionTime(%q) = %v, want %v, %v", c.In, got, want, err)
		}
	}
}
