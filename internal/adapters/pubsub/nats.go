package pubsub

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"regexp"
	"sync"
	"time"

	"github.com/nats-io/nats.go"

	"cwcloud-api/internal/cid"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/py"
)

const (
	natsTimeout = 10 * time.Second
	// ackHeartbeat keeps a JetStream message from being delivered again (after 30
	// seconds by default) while its function is still running.
	ackHeartbeat = 10 * time.Second
)

var notBase64 = regexp.MustCompile(`[^A-Za-z0-9+/=]`)

func init() {
	Register("nats", func() Adapter { return &natsAdapter{} })
	Register("jetstream", func() Adapter { return &jetstreamAdapter{} })
}

// natsConn is a connection which is opened once, then reconnects by itself.
type natsConn struct {
	mu   sync.Mutex
	conn *nats.Conn
}

func (n *natsConn) get() (*nats.Conn, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.conn != nil && !n.conn.IsClosed() {
		return n.conn, nil
	}
	opts := []nats.Option{
		nats.Name("cwcloud-api"), nats.Timeout(natsTimeout), nats.MaxReconnects(-1), nats.ReconnectWait(2 * time.Second),
		nats.DisconnectErrHandler(func(_ *nats.Conn, err error) {
			if err != nil {
				logger.Warnf(cid.Background(), "[Pubsub][Nats] disconnected: %v", err)
			}
		}),
		nats.ReconnectHandler(func(*nats.Conn) { logger.Infof(cid.Background(), "[Pubsub][Nats] reconnected") }),
		nats.ErrorHandler(func(_ *nats.Conn, _ *nats.Subscription, err error) {
			logger.Warnf(cid.Background(), "[Pubsub][Nats] %v", err)
		}),
	}
	if c := os.Getenv("NATS_CREDS_BASE64"); py.IsEnabled(c) {
		// the characters which aren't base64 (spaces, line breaks) are ignored
		creds, err := base64.StdEncoding.DecodeString(notBase64.ReplaceAllString(c, ""))
		if err != nil {
			return nil, errors.New("NATS_CREDS_BASE64 isn't valid")
		}
		opts = append(opts, nats.UserCredentialBytes(creds))
	}
	conn, err := nats.Connect(py.Env("NATS_URL", "nats://changeit.com:4222"), opts...)
	if err != nil {
		return nil, err
	}
	n.conn = conn
	return conn, nil
}

// until blocks until the context is over or the connection is closed.
func (n *natsConn) until(ctx context.Context, conn *nats.Conn, sub *nats.Subscription) error {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			// the message being handled ends, the connection stays for its reply
			return sub.Drain()
		case <-t.C:
			if conn.IsClosed() || !sub.IsValid() {
				return errors.New("the subscription is over")
			}
		}
	}
}

func natsData(msg Message) (any, error) {
	m, ok := msg.(*nats.Msg)
	if !ok {
		return nil, fmt.Errorf("unexpected message: %T", msg)
	}
	return py.Decode(m.Data)
}

// natsAdapter is the core NATS: a message without any subscriber is lost.
type natsAdapter struct{ natsConn }

func (a *natsAdapter) Publish(ctx context.Context, group, channel string, payload any) error {
	logger.Debugf(ctx, "[Pubsub][NatsAdapter][send] channel = %s, group = %s", channel, group)
	b, err := py.Dumps(payload)
	if err != nil {
		return err
	}
	conn, err := a.get()
	if err != nil {
		return err
	}
	if err := conn.Publish(channel, []byte(b)); err != nil {
		return err
	}
	return conn.FlushTimeout(natsTimeout)
}

func (a *natsAdapter) Consume(ctx context.Context, group, channel string, handler Handler) error {
	logger.Debugf(ctx, "[Pubsub][NatsAdapter][consume] channel = %s, group = %s", channel, group)
	conn, err := a.get()
	if err != nil {
		return err
	}
	// the queue has always been the group of the functions, whatever the channel
	sub, err := conn.QueueSubscribe(channel, py.Env("CONSUMER_GROUP", "faas"), func(m *nats.Msg) { handler(context.WithoutCancel(ctx), m) })
	if err != nil {
		return err
	}
	return a.until(ctx, conn, sub)
}

func (a *natsAdapter) Decode(msg Message) (any, error) { return natsData(msg) }

func (a *natsAdapter) Reply(ctx context.Context, msg Message, payload any) error {
	m, ok := msg.(*nats.Msg)
	if !ok || m.Reply == "" {
		return nil
	}
	b, err := py.Dumps(payload)
	if err != nil {
		return err
	}
	return m.Respond([]byte(b))
}

// jetstreamAdapter keeps the messages in the stream named after the channel, read by
// a durable consumer named after the group.
type jetstreamAdapter struct {
	natsConn
	streams sync.Map
}

// stream opens the stream, created when it's missing. An existing one is left as it is.
func (a *jetstreamAdapter) stream(group, channel string) (*nats.Conn, nats.JetStreamContext, error) {
	conn, err := a.get()
	if err != nil {
		return nil, nil, err
	}
	js, err := conn.JetStream(nats.MaxWait(natsTimeout))
	if err != nil {
		return nil, nil, err
	}
	if _, known := a.streams.Load(channel); known {
		return conn, js, nil
	}
	if _, err = js.StreamInfo(channel); errors.Is(err, nats.ErrStreamNotFound) {
		_, err = js.AddStream(&nats.StreamConfig{Name: channel, Subjects: []string{group}})
	}
	if err == nil {
		a.streams.Store(channel, true)
	}
	return conn, js, err
}

func (a *jetstreamAdapter) Publish(ctx context.Context, group, channel string, payload any) error {
	logger.Debugf(ctx, "[Pubsub][JetstreamAdapter][send] channel = %s, group = %s", channel, group)
	b, err := py.Dumps(payload)
	if err != nil {
		return err
	}
	_, js, err := a.stream(group, channel)
	if err != nil {
		return err
	}
	if _, err = js.Publish(channel, []byte(b)); err != nil {
		// the stream may have been removed since
		a.streams.Delete(channel)
	}
	return err
}

func (a *jetstreamAdapter) Consume(ctx context.Context, group, channel string, handler Handler) error {
	logger.Debugf(ctx, "[Pubsub][JetstreamAdapter][consume] channel = %s, group = %s", channel, group)
	a.streams.Delete(channel)
	conn, js, err := a.stream(group, channel)
	if err != nil {
		return err
	}
	info, err := js.ConsumerInfo(channel, group)
	if errors.Is(err, nats.ErrConsumerNotFound) {
		info, err = js.AddConsumer(channel, &nats.ConsumerConfig{
			Durable: group, DeliverGroup: group, DeliverSubject: nats.NewInbox(), FilterSubject: channel,
			DeliverPolicy: nats.DeliverAllPolicy, AckPolicy: nats.AckExplicitPolicy, ReplayPolicy: nats.ReplayInstantPolicy,
		})
	}
	if err != nil {
		return err
	}
	if info.Config.DeliverSubject == "" {
		return fmt.Errorf("the consumer %s of the stream %s isn't a push one", group, channel)
	}
	// bound: the durable consumer isn't deleted with the subscription
	sub, err := js.QueueSubscribe(channel, info.Config.DeliverGroup, func(m *nats.Msg) { a.handle(context.WithoutCancel(ctx), m, handler) },
		nats.Bind(channel, group), nats.ManualAck())
	if err != nil {
		return err
	}
	return a.until(ctx, conn, sub)
}

func (a *jetstreamAdapter) handle(ctx context.Context, m *nats.Msg, handler Handler) {
	done := make(chan struct{})
	defer close(done)
	go func() {
		t := time.NewTicker(ackHeartbeat)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				_ = m.InProgress()
			}
		}
	}()
	handler(ctx, m)
	if err := m.Ack(); err != nil && !errors.Is(err, nats.ErrMsgAlreadyAckd) {
		logger.Warnf(ctx, "[Pubsub][JetstreamAdapter][consume] the message can't be acknowledged: %v", err)
	}
}

func (a *jetstreamAdapter) Decode(msg Message) (any, error) { return natsData(msg) }

// Reply has nobody to answer to: the message is acknowledged once handled.
func (a *jetstreamAdapter) Reply(context.Context, Message, any) error { return nil }
