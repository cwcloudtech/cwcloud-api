package pubsub

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/sasl"
)

func TestKafkaOptions(t *testing.T) {
	for _, c := range []struct {
		name, brokers, user, mechanism string
		want                           []string
		sasl                           string
		fails                          bool
	}{
		{name: "defaults", want: []string{"localhost:9092"}},
		{name: "several brokers", brokers: "a:9092, b:9092,", want: []string{"a:9092", "b:9092"}},
		{name: "plain by default", brokers: "a:9092", user: "u", want: []string{"a:9092"}, sasl: "PLAIN"},
		{name: "scram", brokers: "a:9092", user: "u", mechanism: "SCRAM-SHA-512", want: []string{"a:9092"}, sasl: "SCRAM-SHA-512"},
		{name: "unknown mechanism", user: "u", mechanism: "gssapi", fails: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("KAFKA_BROKERS", c.brokers)
			t.Setenv("KAFKA_USERNAME", c.user)
			t.Setenv("KAFKA_PASSWORD", "p")
			t.Setenv("KAFKA_SASL_MECHANISM", c.mechanism)
			opts, err := kafkaOptions()
			if c.fails {
				if err == nil {
					t.Fatal("no error")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			client, err := kgo.NewClient(opts...)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			if got := client.OptValue(kgo.SeedBrokers).([]string); strings.Join(got, " ") != strings.Join(c.want, " ") {
				t.Errorf("brokers %q, want %q", got, c.want)
			}
			mechanism := ""
			for _, m := range client.OptValue(kgo.SASL).([]sasl.Mechanism) {
				mechanism += m.Name()
			}
			if mechanism != c.sasl {
				t.Errorf("sasl %q, want %q", mechanism, c.sasl)
			}
		})
	}
}

func TestPulsarTopic(t *testing.T) {
	if got := pulsarTopic("faas"); got != "persistent://public/default/faas" {
		t.Error(got)
	}
	t.Setenv("PULSAR_NAMESPACE", "acme/prod/")
	if got := pulsarTopic("faas"); got != "persistent://acme/prod/faas" {
		t.Error(got)
	}
}

func TestTLSConfig(t *testing.T) {
	if c, err := tlsConfig("TEST_CA"); err != nil || c.RootCAs != nil {
		t.Errorf("the authorities of the system aren't used: %v", err)
	}
	for _, v := range []string{"%%%", base64.StdEncoding.EncodeToString([]byte("not a certificate"))} {
		t.Setenv("TEST_CA", v)
		if _, err := tlsConfig("TEST_CA"); err == nil {
			t.Errorf("%q is accepted", v)
		}
	}
}

// The URL may have a password, which mustn't be in the logs.
func TestRabbitURLNotLeaked(t *testing.T) {
	t.Setenv("RABBITMQ_URL", "amqp://user:s3cret@host:notaport/")
	if _, err := (&rabbitAdapter{}).connect(); err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("got %v", err)
	}
}
