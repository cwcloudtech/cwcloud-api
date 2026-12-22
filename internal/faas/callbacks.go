package faas

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"

	paho5 "github.com/eclipse/paho.golang/paho"
	paho3 "github.com/eclipse/paho.mqtt.golang"

	"cwcloud-api/internal/config"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/py"
)

var callbackClient = &http.Client{Timeout: time.Duration(config.HTTPTimeout) * time.Second}

// PostCallback sends the payload to a http callback. The status of the answer
// doesn't matter.
func PostCallback(ctx context.Context, endpoint string, token any, payload any) error {
	b, err := py.Dumps(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader([]byte(b)))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if py.IsNotEmpty(token) {
		req.Header.Set("Authorization", py.Str(token))
	}
	res, err := callbackClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 1<<20))
	return nil
}

// SendCallbacks sends the finished invocation to the callbacks of its function, without
// the environment nor the credential of the caller. The first failure stops them.
func SendCallbacks(ctx context.Context, function, invocation py.Dict) error {
	content := py.Dict{}
	for k, v := range py.AsDict(invocation["content"]) {
		if k != "env" && k != "user_auth" {
			content[k] = v
		}
	}
	payload := py.Dict{}
	for k, v := range invocation {
		payload[k] = v
	}
	payload["content"] = content

	// the single callback of the oldest functions
	if url := function["callback_url"]; py.IsNotEmpty(url) {
		logger.Debugf(ctx, "[send_result_to_callbacks] invoke callback: %s", py.Str(url))
		return PostCallback(ctx, py.Str(url), function["callback_authorization_header"], payload)
	}
	for _, v := range py.AsList(function["callbacks"]) {
		cb := py.AsDict(v)
		if py.IsEmpty(cb["endpoint"]) {
			continue
		}
		var err error
		switch cb["type"] {
		case "http":
			logger.Infof(ctx, "[send_result_to_callbacks] invoke callback: type=%s, endpoint=%s", cb["type"], py.Str(cb["endpoint"]))
			err = PostCallback(ctx, py.Str(cb["endpoint"]), cb["token"], payload)
		case "websocket", "mqtt":
			logger.Infof(ctx, "[send_result_to_callbacks] invoke callback: type=%s, endpoint=%s", cb["type"], py.Str(cb["endpoint"]))
			err = PublishMQTT(ctx, cb, payload)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

const mqttTimeout = 10 * time.Second

// tlsConfig is the one of a MQTT callback, with its own certificates if any.
func tlsConfig(cb py.Dict, host string) (*tls.Config, error) {
	c := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	if !py.IsTrue(cb["certificates_are_required"]) {
		return c, nil
	}
	certs := py.AsDict(cb["certificates"])
	c.RootCAs = x509.NewCertPool()
	if !c.RootCAs.AppendCertsFromPEM([]byte(py.AsStr(certs["iot_hub_certificate"]))) {
		return nil, errors.New("the iot_hub_certificate isn't valid")
	}
	pair, err := tls.X509KeyPair([]byte(py.AsStr(certs["device_certificate"])), []byte(py.AsStr(certs["device_key_certificate"])))
	if err != nil {
		return nil, fmt.Errorf("the certificate of the device isn't valid: %w", err)
	}
	c.Certificates = []tls.Certificate{pair}
	return c, nil
}

// PublishMQTT publishes the payload on the topic of a mqtt callback (MQTT 5 over TLS)
// or of a websocket one (MQTT 3.1.1 over wss).
func PublishMQTT(ctx context.Context, cb, payload py.Dict) error {
	get := func(key, def string) string { return py.Str(py.GetOrElse(cb, key, def)) }
	host, topic, subscription := get("endpoint", ""), get("topic", "faas/test"), get("subscription", "faas/#")
	port, err := strconv.ParseUint(get("port", "8883"), 10, 16)
	if err != nil {
		return fmt.Errorf("the port of the callback isn't valid: %w", err)
	}
	qos, err := strconv.ParseUint(get("qos", "1"), 10, 8)
	if err != nil || qos > 2 {
		return errors.New("the qos of the callback isn't valid")
	}
	body, err := py.Dumps(payload)
	if err != nil {
		return err
	}
	conf, err := tlsConfig(cb, host)
	if err != nil {
		return err
	}
	ctx, stop := context.WithTimeout(ctx, mqttTimeout)
	defer stop()
	addr := net.JoinHostPort(host, strconv.FormatUint(port, 10))
	m := message{addr, get("client_id", ""), get("username", ""), get("password", ""), topic, subscription, byte(qos), []byte(body)}
	logger.Debugf(ctx, "[consume][handle] invoke %s callback: %s", py.Str(cb["type"]), host)
	if cb["type"] == "websocket" {
		return m.publish3(ctx, conf)
	}
	return m.publish5(ctx, conf)
}

type message struct {
	addr, clientID, username, password, topic, subscription string
	qos                                                     byte
	body                                                    []byte
}

func (m message) publish5(ctx context.Context, conf *tls.Config) error {
	conn, err := (&tls.Dialer{Config: conf}).DialContext(ctx, "tcp", m.addr)
	if err != nil {
		return err
	}
	defer conn.Close()
	client := paho5.NewClient(paho5.ClientConfig{Conn: conn, PacketTimeout: mqttTimeout})
	ack, err := client.Connect(ctx, &paho5.Connect{
		ClientID: m.clientID, KeepAlive: 60, CleanStart: true,
		Username: m.username, UsernameFlag: true, Password: []byte(m.password), PasswordFlag: true,
	})
	if err != nil {
		return m.refused(ctx, err)
	}
	logger.Debugf(ctx, "[on_connect] CONNACK received with code %d.", ack.ReasonCode)
	defer func() { _ = client.Disconnect(&paho5.Disconnect{}) }()
	// a refused subscription doesn't prevent from publishing
	if _, err := client.Subscribe(ctx, &paho5.Subscribe{Subscriptions: []paho5.SubscribeOptions{{Topic: m.subscription, QoS: m.qos}}}); err != nil {
		logger.Debugf(ctx, "[on_subscribe] %v", err)
	}
	if _, err = client.Publish(ctx, &paho5.Publish{Topic: m.topic, QoS: m.qos, Payload: m.body}); err != nil {
		return m.refused(ctx, err)
	}
	return nil
}

// refused logs the answer of a broker which was reached: only an unreachable one is
// an error for the caller.
func (m message) refused(ctx context.Context, err error) error {
	logger.Warnf(ctx, "[send_payload_in_realtime] the broker %s refused the message: %v", m.addr, err)
	return nil
}

func (m message) publish3(ctx context.Context, conf *tls.Config) error {
	client := paho3.NewClient(paho3.NewClientOptions().AddBroker("wss://" + m.addr + "/mqtt").SetClientID(m.clientID).
		SetUsername(m.username).SetPassword(m.password).SetTLSConfig(conf).SetConnectTimeout(mqttTimeout).
		SetAutoReconnect(false).SetProtocolVersion(4))
	wait := func(t paho3.Token) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.Done():
			return t.Error()
		}
	}
	connected := client.Connect()
	if err := wait(connected); err != nil {
		client.Disconnect(0)
		if t, ok := connected.(*paho3.ConnectToken); ok && t.ReturnCode() >= 1 && t.ReturnCode() <= 5 {
			return m.refused(ctx, err)
		}
		return err
	}
	defer client.Disconnect(250)
	if err := wait(client.Subscribe(m.subscription, m.qos, nil)); err != nil {
		logger.Debugf(ctx, "[on_subscribe] %v", err)
	}
	if err := wait(client.Publish(m.topic, m.qos, false, m.body)); err != nil {
		return m.refused(ctx, err)
	}
	return nil
}
