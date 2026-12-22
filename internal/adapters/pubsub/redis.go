package pubsub

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/redisdb"
)

func init() {
	Register("redis", func() Adapter { return redisAdapter{} })
	Register("redisstream", func() Adapter { return redisStreamAdapter{consumer: "consumer_" + uuid.NewString()} })
}

func decodeText(msg Message) (any, error) {
	s, ok := msg.(string)
	if !ok {
		return nil, nil
	}
	return py.Decode([]byte(s))
}

// redisAdapter is the PUBLISH/SUBSCRIBE of Redis: every consumer receives every
// message, which is lost when there's none.
type redisAdapter struct{}

func (redisAdapter) Publish(ctx context.Context, group, channel string, payload any) error {
	logger.Debugf(ctx, "[Pubsub][RedisAdapter][send] channel = %s, group = %s", channel, group)
	b, err := py.Dumps(payload)
	if err != nil {
		return err
	}
	return redisdb.Client().Publish(ctx, channel, b).Err()
}

func (redisAdapter) Consume(ctx context.Context, group, channel string, handler Handler) error {
	logger.Debugf(ctx, "[Pubsub][RedisAdapter][consume] channel = %s, group = %s", channel, group)
	sub := redisdb.Client().Subscribe(ctx, channel)
	defer sub.Close()
	if _, err := sub.Receive(ctx); err != nil {
		return stopped(ctx, err)
	}
	// it subscribes again by itself after a disconnection. A function may be long: its
	// followers wait in the buffer instead of being dropped.
	messages := sub.Channel(redis.WithChannelSize(1000), redis.WithChannelSendTimeout(24*time.Hour))
	for {
		select {
		case <-ctx.Done():
			return nil
		case m, ok := <-messages:
			if !ok {
				return stopped(ctx, errors.New("the subscription is over"))
			}
			handler(context.WithoutCancel(ctx), m.Payload)
		}
	}
}

func (redisAdapter) Decode(msg Message) (any, error) { return decodeText(msg) }

func (redisAdapter) Reply(context.Context, Message, any) error { return nil }

// redisStreamAdapter shares the messages of a stream between the consumers of a group.
type redisStreamAdapter struct{ consumer string }

func (redisStreamAdapter) Publish(ctx context.Context, group, channel string, payload any) error {
	logger.Debugf(ctx, "[Pubsub][RedisstreamAdapter][send] channel = %s, group = %s", channel, group)
	b, err := py.Dumps(payload)
	if err != nil {
		return err
	}
	return redisdb.Client().XAdd(ctx, &redis.XAddArgs{Stream: channel, Values: []any{"data", b}}).Err()
}

func (a redisStreamAdapter) Consume(ctx context.Context, group, channel string, handler Handler) error {
	logger.Debugf(ctx, "[Pubsub][RedisstreamAdapter][consume] channel = %s, group = %s", channel, group)
	db := redisdb.Client()
	create := func(from string) error {
		err := db.XGroupCreateMkStream(ctx, channel, group, from).Err()
		if err != nil && strings.HasPrefix(err.Error(), "BUSYGROUP") {
			return nil
		}
		return err
	}
	if err := create("$"); err != nil {
		return stopped(ctx, err)
	}
	for ctx.Err() == nil {
		streams, err := db.XReadGroup(ctx, &redis.XReadGroupArgs{Group: group, Consumer: a.consumer, Streams: []string{channel, ">"}, Count: 1, Block: time.Second}).Result()
		if errors.Is(err, redis.Nil) {
			continue
		}
		if err != nil && strings.HasPrefix(err.Error(), "NOGROUP") {
			// the server lost its data: what was published since is still to be read
			err = create("0")
		}
		if err != nil {
			return stopped(ctx, err)
		}
		for _, s := range streams {
			for _, m := range s.Messages {
				handler(context.WithoutCancel(ctx), m.Values["data"])
				if err := db.XAck(context.WithoutCancel(ctx), channel, group, m.ID).Err(); err != nil {
					logger.Warnf(ctx, "[Pubsub][RedisstreamAdapter][consume] the message can't be acknowledged: %v", err)
				}
			}
		}
	}
	return nil
}

func (redisStreamAdapter) Decode(msg Message) (any, error) { return decodeText(msg) }

func (redisStreamAdapter) Reply(context.Context, Message, any) error { return nil }

// stopped hides the error of a wanted stop.
func stopped(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return nil
	}
	return err
}
