// Package pubsub is the messages broker between the API and the FaaS consumer and
// scheduler. The implementation is chosen by adapters.pubsub in
// cloud_environments.yml.
//
// To add one: implement Adapter in a new file and register it in its init().
package pubsub

import (
	"context"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"cwcloud-api/internal/cid"
	"cwcloud-api/internal/config"
	"cwcloud-api/internal/logger"
)

// Message is a raw message, as received from the broker.
type Message any

// Handler processes a message.
type Handler func(ctx context.Context, msg Message)

// Adapter is a broker.
type Adapter interface {
	Publish(ctx context.Context, group, channel string, payload any) error
	// Consume blocks, calling the handler for each message.
	Consume(ctx context.Context, group, channel string, handler Handler) error
	// Decode is the payload of the message, nil when there's none.
	Decode(msg Message) (any, error)
	Reply(ctx context.Context, msg Message, payload any) error
}

var (
	factories = map[string]func() Adapter{}
	mu        sync.Mutex
	instances = map[string]Adapter{}
)

// Register declares an implementation under the name used in the configuration.
func Register(name string, factory func() Adapter) { factories[name] = factory }

// Default is the configured adapter.
func Default() Adapter { return ByName(config.AdapterType("pubsub")) }

// ByName is the adapter of that name, whatever its case, the log one when it's unknown.
func ByName(name string) Adapter {
	name = strings.ToLower(name)
	mu.Lock()
	defer mu.Unlock()
	if a, ok := instances[name]; ok {
		return a
	}
	f, ok := factories[name]
	if !ok {
		logger.Errorf(cid.Background(), "[Pubsub] unknown adapter %s: the messages are only logged", name)
		f = factories["log"]
	}
	a := f()
	instances[name] = a
	return a
}

// Run consumes the channel until the context is over, and starts again after an error.
// A message whose handling panics doesn't stop it.
func Run(ctx context.Context, group, channel string, handler Handler) {
	safe := func(ctx context.Context, msg Message) {
		defer func() {
			if r := recover(); r != nil {
				logger.Errorf(ctx, "[Pubsub] panic while handling a message: %v\n%s", r, debug.Stack())
			}
		}()
		handler(cid.With(ctx, uuid.NewString()), msg)
	}
	wait := minRetry
	for ctx.Err() == nil {
		start := time.Now()
		if err := Default().Consume(ctx, group, channel, safe); err != nil {
			logger.Errorf(ctx, "[Pubsub] the channel %s can't be consumed, trying again: %v", channel, err)
		}
		if time.Since(start) > maxRetry {
			wait = minRetry
		}
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
		wait = min(2*wait, maxRetry)
	}
}

const minRetry, maxRetry = time.Second, time.Minute
