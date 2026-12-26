package infra

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"cwcloud-api/internal/py"
)

type memoryCache struct{ sync.Map }

func (m *memoryCache) Get(_ context.Context, key string) (string, error) {
	v, _ := m.Load(key)
	s, _ := v.(string)
	return s, nil
}

func (m *memoryCache) Put(_ context.Context, key, value string, _ time.Duration) error {
	m.Store(key, value)
	return nil
}

func (m *memoryCache) Delete(_ context.Context, key string) error {
	m.Map.Delete(key)
	return nil
}

func TestCreateInBackground(t *testing.T) {
	ctx, asked := context.Background(), py.Dict{"record": "www"}
	quick := func(context.Context) (any, error) { return "made", nil }
	if job, r := createInBackground(ctx, &memoryCache{}, "p", asked, time.Minute, quick); job != nil || r.record != "made" || r.err != nil {
		t.Errorf("a quick creation answers its result: %v, %v", job, r)
	}
	for _, c := range []struct {
		name, state string
		err         error
	}{{"created", dnsComplete, nil}, {"refused", dnsFailed, errors.New("refused")}} {
		t.Run(c.name, func(t *testing.T) {
			store, release := &memoryCache{}, make(chan struct{})
			// the request ends before the creation
			request, end := context.WithCancel(ctx)
			job, _ := createInBackground(request, store, "p", asked, time.Millisecond, func(ctx context.Context) (any, error) {
				<-release
				return nil, errors.Join(ctx.Err(), c.err)
			})
			end()
			if job["state"] != dnsInProgress || job["record"] != "www" {
				t.Fatalf("got %v", job)
			}
			read := func() py.Dict {
				s, _ := store.Get(ctx, dnsJobKey("p", py.AsStr(job["job_id"])))
				v, _ := py.Decode([]byte(s))
				return py.AsDict(v)
			}
			if s := read()["state"]; s != dnsInProgress {
				t.Errorf("state %v before the end", s)
			}
			close(release)
			for end := time.Now().Add(5 * time.Second); read()["state"] == dnsInProgress && time.Now().Before(end); time.Sleep(time.Millisecond) {
			}
			got := read()
			if got["state"] != c.state || (got["message"] != nil) != (c.err != nil) {
				t.Errorf("got %v", got)
			}
		})
	}
}
