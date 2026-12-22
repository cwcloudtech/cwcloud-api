package obs

import (
	"fmt"
	"testing"
	"time"

	"cwcloud-api/internal/cid"
)

func series(t *testing.T) int {
	t.Helper()
	families, err := Registry.Gather()
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, f := range families {
		n += len(f.GetMetric())
	}
	return n
}

// The number of requests, and what the clients send, don't grow the number of series.
func TestSeriesAreBounded(t *testing.T) {
	c := NewCounter("bounded_api", "test")
	call := func(i int) {
		c.Inc(cid.Background(), "get", "")
		ObserveHTTP("/v1/test", fmt.Sprintf("METHOD%d", i), 405, 0, 0, time.Millisecond)
	}
	call(0)
	before := series(t)
	for i := 1; i < 100; i++ {
		call(i)
	}
	if after := series(t); after != before {
		t.Errorf("%d series after 100 requests, %d after the first one", after, before)
	}
}
