package pubsub

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/apache/pulsar-client-go/pulsar"
	"github.com/apache/pulsar-client-go/pulsar/log"
	"github.com/prometheus/client_golang/prometheus"

	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/py"
)

const pulsarTimeout = 10 * time.Second

func init() { Register("pulsar", func() Adapter { return &pulsarAdapter{} }) }

// pulsarAdapter keeps the messages in the topic named after the channel, read by a
// subscription named after the group and shared between its consumers.
type pulsarAdapter struct {
	mu        sync.Mutex
	conn      pulsar.Client
	producers map[string]pulsar.Producer
}

// client opens the client when there's none. The lock is held.
func (a *pulsarAdapter) client() (pulsar.Client, error) {
	if a.conn != nil {
		return a.conn, nil
	}
	c, err := tlsConfig("PULSAR_CA_CERT_BASE64")
	if err != nil {
		return nil, err
	}
	opts := pulsar.ClientOptions{
		URL: py.EnvOr("PULSAR_URL", "pulsar://localhost:6650"), ConnectionTimeout: pulsarTimeout, OperationTimeout: pulsarTimeout,
		TLSConfig: c, TLSValidateHostname: true,
		// its metrics aren't those of the API
		MetricsRegisterer: prometheus.NewRegistry(),
		Logger:            log.NewLoggerWithSlog(slog.New(pulsarLogs{})),
	}
	if token := os.Getenv("PULSAR_TOKEN"); py.IsEnabled(token) {
		opts.Authentication = pulsar.NewAuthenticationToken(token)
	}
	if a.conn, err = pulsar.NewClient(opts); err != nil {
		a.conn = nil
		return nil, err
	}
	a.producers = map[string]pulsar.Producer{}
	return a.conn, nil
}

func pulsarTopic(channel string) string {
	return "persistent://" + strings.Trim(py.EnvOr("PULSAR_NAMESPACE", "public/default"), "/") + "/" + channel
}

// producer reconnects by itself once created.
func (a *pulsarAdapter) producer(channel string) (pulsar.Producer, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	c, err := a.client()
	if err != nil {
		return nil, err
	}
	if p, ok := a.producers[channel]; ok {
		return p, nil
	}
	p, err := c.CreateProducer(pulsar.ProducerOptions{Topic: pulsarTopic(channel), SendTimeout: pulsarTimeout, DisableBatching: true})
	if err != nil {
		return nil, err
	}
	a.producers[channel] = p
	return p, nil
}

func (a *pulsarAdapter) Publish(ctx context.Context, group, channel string, payload any) error {
	logger.Debugf(ctx, "[Pubsub][PulsarAdapter][send] channel = %s, group = %s", channel, group)
	b, err := py.Dumps(payload)
	if err != nil {
		return err
	}
	p, err := a.producer(channel)
	if err != nil {
		return err
	}
	_, err = p.Send(ctx, &pulsar.ProducerMessage{Payload: []byte(b)})
	return err
}

func (a *pulsarAdapter) subscribe(group, channel string) (pulsar.Consumer, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	c, err := a.client()
	if err != nil {
		return nil, err
	}
	topic := pulsarTopic(channel)
	partitions, err := c.TopicPartitions(topic)
	if err != nil {
		return nil, err
	}
	return c.Subscribe(pulsar.ConsumerOptions{
		Topic: topic, SubscriptionName: group, Type: pulsar.Shared, SubscriptionInitialPosition: pulsar.SubscriptionPositionEarliest,
		// the messages wait in the topic, for a consumer which is free. The client can't do
		// it for a partitioned topic: one message by partition waits here.
		EnableZeroQueueConsumer: len(partitions) <= 1, ReceiverQueueSize: 1, AckWithResponse: true,
	})
}

func (a *pulsarAdapter) Consume(ctx context.Context, group, channel string, handler Handler) error {
	logger.Debugf(ctx, "[Pubsub][PulsarAdapter][consume] channel = %s, group = %s", channel, group)
	consumer, err := a.subscribe(group, channel)
	if err != nil {
		return stopped(ctx, err)
	}
	defer consumer.Close()
	for ctx.Err() == nil {
		m, err := consumer.Receive(ctx)
		if err != nil {
			return stopped(ctx, err)
		}
		handler(context.WithoutCancel(ctx), m)
		if err := consumer.Ack(m); err != nil {
			logger.Warnf(ctx, "[Pubsub][PulsarAdapter][consume] the message can't be acknowledged: %v", err)
		}
	}
	return nil
}

func (*pulsarAdapter) Decode(msg Message) (any, error) {
	m, ok := msg.(pulsar.Message)
	if !ok {
		return nil, fmt.Errorf("unexpected message: %T", msg)
	}
	return py.Decode(m.Payload())
}

// Reply has nobody to answer to: the message is acknowledged once handled.
func (*pulsarAdapter) Reply(context.Context, Message, any) error { return nil }

// pulsarLogs keeps the warnings and the errors of the client.
type pulsarLogs struct{}

func (pulsarLogs) Enabled(_ context.Context, level slog.Level) bool { return level >= slog.LevelWarn }

func (pulsarLogs) Handle(ctx context.Context, r slog.Record) error {
	logger.Warnf(ctx, "[Pubsub][Pulsar] %s", r.Message)
	return nil
}

func (h pulsarLogs) WithAttrs([]slog.Attr) slog.Handler { return h }

func (h pulsarLogs) WithGroup(string) slog.Handler { return h }
