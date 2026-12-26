package pubsub

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/py"
)

const rabbitTimeout = 10 * time.Second

func init() { Register("rabbitmq", func() Adapter { return &rabbitAdapter{} }) }

// rabbitAdapter keeps the messages in the durable queue named after the channel, shared
// between its consumers. AMQP 0-9-1 has no group.
type rabbitAdapter struct {
	mu        sync.Mutex
	conn      *amqp.Connection
	publisher *amqp.Channel
	returned  chan amqp.Return
	queues    map[string]bool
}

// connect opens the connection when there's none. The lock is held.
func (a *rabbitAdapter) connect() (*amqp.Connection, error) {
	if a.conn != nil && !a.conn.IsClosed() {
		return a.conn, nil
	}
	url := py.EnvOr("RABBITMQ_URL", "amqp://guest:guest@localhost:5672/")
	if _, err := amqp.ParseURI(url); err != nil {
		// the error may have the password
		return nil, errors.New("RABBITMQ_URL isn't valid")
	}
	c, err := tlsConfig("RABBITMQ_CA_CERT_BASE64")
	if err != nil {
		return nil, err
	}
	properties := amqp.NewConnectionProperties()
	properties.SetClientConnectionName("cwcloud-api")
	conn, err := amqp.DialConfig(url, amqp.Config{TLSClientConfig: c, Heartbeat: rabbitTimeout, Dial: amqp.DefaultDial(rabbitTimeout), Properties: properties})
	if err != nil {
		return nil, err
	}
	a.conn, a.publisher = conn, nil
	return conn, nil
}

// queue creates the queue when it's missing. An existing one is left as it is, whatever
// its type and its arguments.
func (*rabbitAdapter) queue(conn *amqp.Connection, channel string) error {
	ch, err := conn.Channel()
	if err != nil {
		return err
	}
	// an error closes the channel
	defer func() { _ = ch.Close() }()
	_, err = ch.QueueDeclarePassive(channel, true, false, false, false, nil)
	var e *amqp.Error
	if !errors.As(err, &e) || e.Code != amqp.NotFound {
		return err
	}
	creation, err := conn.Channel()
	if err != nil {
		return err
	}
	defer func() { _ = creation.Close() }()
	_, err = creation.QueueDeclare(channel, true, false, false, false, amqp.Table{amqp.QueueTypeArg: py.EnvOr("RABBITMQ_QUEUE_TYPE", amqp.QueueTypeClassic)})
	return err
}

func (a *rabbitAdapter) Publish(ctx context.Context, group, channel string, payload any) error {
	logger.Debugf(ctx, "[Pubsub][RabbitmqAdapter][send] channel = %s, group = %s", channel, group)
	b, err := py.Dumps(payload)
	if err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	conn, err := a.connect()
	if err != nil {
		return err
	}
	if a.publisher == nil || a.publisher.IsClosed() {
		ch, err := conn.Channel()
		if err != nil {
			return err
		}
		if err := ch.Confirm(false); err != nil {
			return err
		}
		a.publisher, a.returned, a.queues = ch, ch.NotifyReturn(make(chan amqp.Return, 1)), map[string]bool{}
	}
	if !a.queues[channel] {
		if err := a.queue(conn, channel); err != nil {
			return err
		}
		a.queues[channel] = true
	}
	ctx, cancel := context.WithTimeout(ctx, rabbitTimeout)
	defer cancel()
	confirmation, err := a.publisher.PublishWithDeferredConfirmWithContext(ctx, "", channel, true, false,
		amqp.Publishing{ContentType: "application/json", DeliveryMode: amqp.Persistent, Body: []byte(b)})
	if err != nil {
		return err
	}
	acked, err := confirmation.WaitContext(ctx)
	if err != nil {
		// a late answer isn't taken for the one of the next message
		_ = a.publisher.Close()
		return err
	}
	select {
	case <-a.returned:
		// the queue was removed since: it's created again by the next message
		delete(a.queues, channel)
		return fmt.Errorf("the queue %s is missing", channel)
	default:
	}
	if !acked {
		return errors.New("the message was refused by the broker")
	}
	return nil
}

func (a *rabbitAdapter) open(channel string) (*amqp.Channel, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	conn, err := a.connect()
	if err != nil {
		return nil, err
	}
	if err := a.queue(conn, channel); err != nil {
		return nil, err
	}
	return conn.Channel()
}

func (a *rabbitAdapter) Consume(ctx context.Context, group, channel string, handler Handler) error {
	logger.Debugf(ctx, "[Pubsub][RabbitmqAdapter][consume] channel = %s, group = %s", channel, group)
	ch, err := a.open(channel)
	if err != nil {
		return stopped(ctx, err)
	}
	defer func() { _ = ch.Close() }()
	// the messages wait in the queue, for a consumer which is free
	if err := ch.Qos(1, 0, false); err != nil {
		return stopped(ctx, err)
	}
	closed := ch.NotifyClose(make(chan *amqp.Error, 1))
	messages, err := ch.Consume(channel, "", false, false, false, false, nil)
	if err != nil {
		return stopped(ctx, err)
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case m, ok := <-messages:
			if !ok {
				select {
				case e := <-closed:
					if e != nil {
						return stopped(ctx, e)
					}
				default:
				}
				// the queue was removed
				return stopped(ctx, errors.New("the subscription is over"))
			}
			handler(context.WithoutCancel(ctx), m)
			if err := m.Ack(false); err != nil {
				logger.Warnf(ctx, "[Pubsub][RabbitmqAdapter][consume] the message can't be acknowledged: %v", err)
			}
		}
	}
}

func (*rabbitAdapter) Decode(msg Message) (any, error) {
	m, ok := msg.(amqp.Delivery)
	if !ok {
		return nil, fmt.Errorf("unexpected message: %T", msg)
	}
	return py.Decode(m.Body)
}

// Reply has nobody to answer to: the message is acknowledged once handled.
func (*rabbitAdapter) Reply(context.Context, Message, any) error { return nil }
