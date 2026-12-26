package pubsub

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/sasl/plain"
	"github.com/twmb/franz-go/pkg/sasl/scram"

	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/py"
)

const kafkaTimeout = 10 * time.Second

func init() { Register("kafka", func() Adapter { return &kafkaAdapter{} }) }

// kafkaAdapter keeps the messages in the topic named after the channel, whose partitions
// are shared between the consumers of the group.
type kafkaAdapter struct {
	mu       sync.Mutex
	producer *kgo.Client
	topics   sync.Map
}

// kafkaOptions are those of the connection.
func kafkaOptions() ([]kgo.Opt, error) {
	var brokers []string
	for b := range strings.SplitSeq(py.EnvOr("KAFKA_BROKERS", "localhost:9092"), ",") {
		if b = strings.TrimSpace(b); b != "" {
			brokers = append(brokers, b)
		}
	}
	opts := []kgo.Opt{kgo.SeedBrokers(brokers...), kgo.ClientID("cwcloud-api"), kgo.DialTimeout(kafkaTimeout)}
	if py.EnvBool("KAFKA_TLS", false) {
		c, err := tlsConfig("KAFKA_CA_CERT_BASE64")
		if err != nil {
			return nil, err
		}
		opts = append(opts, kgo.DialTLSConfig(c))
	}
	user, password := os.Getenv("KAFKA_USERNAME"), os.Getenv("KAFKA_PASSWORD")
	if !py.IsEnabled(user) {
		return opts, nil
	}
	switch m := strings.ToLower(py.EnvOr("KAFKA_SASL_MECHANISM", "plain")); m {
	case "plain":
		return append(opts, kgo.SASL(plain.Auth{User: user, Pass: password}.AsMechanism())), nil
	case "scram-sha-256":
		return append(opts, kgo.SASL(scram.Auth{User: user, Pass: password}.AsSha256Mechanism())), nil
	case "scram-sha-512":
		return append(opts, kgo.SASL(scram.Auth{User: user, Pass: password}.AsSha512Mechanism())), nil
	default:
		return nil, fmt.Errorf("unknown KAFKA_SASL_MECHANISM: %s", m)
	}
}

func (a *kafkaAdapter) client() (*kgo.Client, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.producer != nil {
		return a.producer, nil
	}
	opts, err := kafkaOptions()
	if err != nil {
		return nil, err
	}
	// the messages are spread, for the consumers to run the functions at the same time
	a.producer, err = kgo.NewClient(append(opts, kgo.RecordPartitioner(kgo.RoundRobinPartitioner()),
		kgo.ProducerLinger(0), kgo.RecordDeliveryTimeout(kafkaTimeout),
		// the publication fails while the brokers are down, instead of waiting for them
		kgo.AllowIdempotentProduceCancellation())...)
	return a.producer, err
}

// topic creates the topic when it's missing. An existing one is left as it is.
func (a *kafkaAdapter) topic(ctx context.Context, channel string) (*kgo.Client, error) {
	c, err := a.client()
	if err != nil {
		return nil, err
	}
	if _, known := a.topics.Load(channel); known {
		return c, nil
	}
	ctx, cancel := context.WithTimeout(ctx, kafkaTimeout)
	defer cancel()
	// not closed: it would close the client too
	admin := kadm.NewClient(c)
	found, err := admin.ListTopics(ctx, channel)
	if err != nil {
		return nil, err
	}
	if !found.Has(channel) {
		// a partition has only one consumer: they are the most functions run at the same time
		partitions, replication := py.EnvInt("KAFKA_TOPIC_PARTITIONS", 10), py.EnvInt("KAFKA_TOPIC_REPLICATION", -1)
		_, err = admin.CreateTopic(ctx, int32(partitions), int16(replication), nil, channel) // #nosec G115 -- the broker refuses the values out of range
		if err != nil && !errors.Is(err, kerr.TopicAlreadyExists) {
			return nil, fmt.Errorf("the topic %s can't be created: %w", channel, err)
		}
	}
	a.topics.Store(channel, true)
	return c, nil
}

func (a *kafkaAdapter) Publish(ctx context.Context, group, channel string, payload any) error {
	logger.Debugf(ctx, "[Pubsub][KafkaAdapter][send] channel = %s, group = %s", channel, group)
	b, err := py.Dumps(payload)
	if err != nil {
		return err
	}
	c, err := a.topic(ctx, channel)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, kafkaTimeout)
	defer cancel()
	if err = c.ProduceSync(ctx, &kgo.Record{Topic: channel, Value: []byte(b)}).FirstErr(); err != nil {
		// the topic may have been removed since
		a.topics.Delete(channel)
	}
	return err
}

// kafkaCurrent is the message being handled. Its partition may be given to another
// consumer in the meantime.
type kafkaCurrent struct {
	mu     sync.Mutex
	record *kgo.Record
}

func (k *kafkaCurrent) set(r *kgo.Record) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.record = r
}

// commit acknowledges the message, unless it's already done or no longer up to this consumer.
func (k *kafkaCurrent) commit(ctx context.Context, c *kgo.Client, only map[string][]int32) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.record == nil || only != nil && !slices.Contains(only[k.record.Topic], k.record.Partition) {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), kafkaTimeout)
	defer cancel()
	if err := c.CommitRecords(ctx, k.record); err != nil {
		logger.Warnf(ctx, "[Pubsub][KafkaAdapter][consume] the message can't be acknowledged: %v", err)
	}
	k.record = nil
}

func (k *kafkaCurrent) lost(partitions map[string][]int32) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.record != nil && slices.Contains(partitions[k.record.Topic], k.record.Partition) {
		k.record = nil
	}
}

func (a *kafkaAdapter) Consume(ctx context.Context, group, channel string, handler Handler) error {
	logger.Debugf(ctx, "[Pubsub][KafkaAdapter][consume] channel = %s, group = %s", channel, group)
	a.topics.Delete(channel)
	if _, err := a.topic(ctx, channel); err != nil {
		return stopped(ctx, err)
	}
	opts, err := kafkaOptions()
	if err != nil {
		return err
	}
	current := &kafkaCurrent{}
	c, err := kgo.NewClient(append(opts, kgo.ConsumerGroup(group), kgo.ConsumeTopics(channel), kgo.DisableAutoCommit(),
		kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()), kgo.BlockRebalanceOnPoll(),
		// a function which is running ends here: the next owner of its partition doesn't run it again
		kgo.OnPartitionsRevoked(func(ctx context.Context, c *kgo.Client, revoked map[string][]int32) { current.commit(ctx, c, revoked) }),
		kgo.OnPartitionsLost(func(_ context.Context, _ *kgo.Client, lost map[string][]int32) { current.lost(lost) }))...)
	if err != nil {
		return err
	}
	defer c.CloseAllowingRebalance()
	for ctx.Err() == nil {
		fetches := c.PollRecords(ctx, 1)
		records := fetches.Records()
		if len(records) > 0 {
			current.set(records[0])
		}
		// a long function doesn't prevent the other consumers from joining
		c.AllowRebalance()
		if len(records) > 0 {
			handler(context.WithoutCancel(ctx), records[0])
			current.commit(ctx, c, nil)
		}
		if err := fetches.Err(); err != nil {
			return stopped(ctx, err)
		}
	}
	return nil
}

func (*kafkaAdapter) Decode(msg Message) (any, error) {
	r, ok := msg.(*kgo.Record)
	if !ok {
		return nil, fmt.Errorf("unexpected message: %T", msg)
	}
	return py.Decode(r.Value)
}

// Reply has nobody to answer to: the message is acknowledged once handled.
func (*kafkaAdapter) Reply(context.Context, Message, any) error { return nil }
