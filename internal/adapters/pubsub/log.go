package pubsub

import (
	"context"

	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/py"
)

func init() { Register("log", func() Adapter { return logAdapter{} }) }

// logAdapter only logs: the messages aren't delivered.
type logAdapter struct{}

func (logAdapter) Publish(ctx context.Context, group, channel string, payload any) error {
	logger.Infof(ctx, "[Pubsub][LogAdapter][publish] payload = %s, channel = %s, group = %s", py.Str(payload), channel, group)
	return nil
}

func (logAdapter) Consume(ctx context.Context, group, channel string, _ Handler) error {
	logger.Infof(ctx, "[Pubsub][LogAdapter][consume] consuming channel = %s, group = %s", channel, group)
	return nil
}

func (logAdapter) Decode(msg Message) (any, error) { return msg, nil }

func (logAdapter) Reply(ctx context.Context, msg Message, payload any) error {
	logger.Debugf(ctx, "[Pubsub][LogAdapter][consume] replying to msg = %s with payload = %s", py.Str(msg), py.Str(payload))
	return nil
}
