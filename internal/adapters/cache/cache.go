// Package cache is the cache used for the sessions, the rate limits and the short
// lived values. The implementation is chosen by adapters.cache in
// cloud_environments.yml.
//
// To add one: implement Adapter in a new file and register it in its init().
package cache

import (
	"context"
	"sync"
	"time"

	"cwcloud-api/internal/config"
	"cwcloud-api/internal/logger"
)

// Adapter is a cache.
type Adapter interface {
	// Get is the value of the key, "" when it's missing or expired.
	Get(ctx context.Context, key string) (string, error)
	Put(ctx context.Context, key, value string, ttl time.Duration) error
	Delete(ctx context.Context, key string) error
}

var (
	factories = map[string]func() Adapter{}
	mu        sync.Mutex
	instances = map[string]Adapter{}
)

// Register declares an implementation under the name used in the configuration.
func Register(name string, factory func() Adapter) { factories[name] = factory }

// Default is the configured adapter.
func Default() Adapter { return ByName(config.AdapterType("cache")) }

// ByName is the adapter of that name, the log one when it's unknown.
func ByName(name string) Adapter {
	mu.Lock()
	defer mu.Unlock()
	if a, ok := instances[name]; ok {
		return a
	}
	f, ok := factories[name]
	if !ok {
		f = factories["log"]
	}
	a := f()
	instances[name] = a
	return a
}

func init() { Register("log", func() Adapter { return logAdapter{} }) }

// logAdapter only logs: nothing is kept.
type logAdapter struct{}

func (logAdapter) Get(ctx context.Context, key string) (string, error) {
	logger.Infof(ctx, "[cache][LogAdapater][get] key = %s", key)
	return "", nil
}

func (logAdapter) Put(ctx context.Context, key, _ string, ttl time.Duration) error {
	logger.Infof(ctx, "[cache][LogAdapater][put] key = %s, ttl = %s", key, ttl)
	return nil
}

func (logAdapter) Delete(ctx context.Context, key string) error {
	logger.Infof(ctx, "[cache][LogAdapater][delete] key = %s", key)
	return nil
}
