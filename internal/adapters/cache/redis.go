package cache

import (
	"context"
	"errors"
	"time"

	"github.com/redis/go-redis/v9"

	"cwcloud-api/internal/redisdb"
)

func init() { Register("redis", func() Adapter { return redisAdapter{} }) }

type redisAdapter struct{}

func (redisAdapter) Get(ctx context.Context, key string) (string, error) {
	v, err := redisdb.Client().Get(ctx, key).Result()
	if errors.Is(err, redis.Nil) {
		return "", nil
	}
	return v, err
}

func (redisAdapter) Put(ctx context.Context, key, value string, ttl time.Duration) error {
	return redisdb.Client().Set(ctx, key, value, ttl).Err()
}

func (redisAdapter) Delete(ctx context.Context, key string) error {
	return redisdb.Client().Del(ctx, key).Err()
}
