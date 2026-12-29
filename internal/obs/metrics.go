package obs

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"cwcloud-api/internal/py"
)

// Registry holds every Prometheus metric.
var Registry = prometheus.NewRegistry()

func init() {
	Registry.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
}

// Handler serves the metrics.
func Handler() http.Handler {
	// A series that can't be served is logged and left out, the others are served.
	return promhttp.HandlerFor(Registry, promhttp.HandlerOpts{Registry: Registry, ErrorHandling: promhttp.ContinueOnError,
		ErrorLog: slog.NewLogLogger(slog.Default().Handler(), slog.LevelError)})
}

// Labels are the labels of a sample.
type Labels = map[string]string

func attrs(l Labels) metric.MeasurementOption {
	kv := make([]attribute.KeyValue, 0, len(l))
	for k, v := range l {
		kv = append(kv, attribute.String(k, v))
	}
	return metric.WithAttributes(kv...)
}

func register[C prometheus.Collector](c C) C {
	if err := Registry.Register(c); err != nil {
		var are prometheus.AlreadyRegisteredError
		if errors.As(err, &are) {
			if e, ok := are.ExistingCollector.(C); ok {
				return e
			}
		}
		panic(err)
	}
	return c
}

// Counter is a counter exposed on Prometheus as <name>_total and sent through OTLP.
type Counter struct {
	prom *prometheus.CounterVec
	otel metric.Int64Counter
}

var (
	countersMu sync.Mutex
	counters   = map[string]*Counter{}
)

// NewCounter creates (once) the counter. Without labels it's an API counter, with
// the method and action ones. The cid isn't a label: each request would create a series,
// kept in memory until the end of the process.
func NewCounter(name, description string, labels ...string) *Counter {
	countersMu.Lock()
	defer countersMu.Unlock()
	name = py.SanitizeMetricName(name)
	if c, ok := counters[name]; ok {
		return c
	}
	if len(labels) == 0 {
		labels = []string{"method", "action"}
	}
	c := &Counter{prom: register(prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: strings.TrimSuffix(name, "_total") + "_total", Help: description,
	}, labels))}
	c.otel, _ = meter().Int64Counter(name, metric.WithDescription(description), metric.WithUnit("1"))
	counters[name] = c
	return c
}

// Inc counts a call of an API. The action is the method when it's empty.
func (c *Counter) Inc(ctx context.Context, method, action string) {
	if action == "" || strings.EqualFold(action, "unknown") {
		action = method
	}
	c.Add(ctx, 1, Labels{"method": strings.ToLower(method), "action": strings.ToLower(action)})
}

// Add is for the counters which have their own labels.
func (c *Counter) Add(ctx context.Context, n int64, l Labels) {
	c.otel.Add(ctx, n, attrs(l))
	c.prom.With(l).Add(float64(n))
}

// Gauge is a gauge exposed on Prometheus and sent through OTLP.
type Gauge struct {
	prom   *prometheus.GaugeVec
	otel   metric.Float64Gauge
	labels []string
}

var (
	gaugesMu sync.Mutex
	gauges   = map[string]*Gauge{}
	number   = regexp.MustCompile(`-?\d+\.?\d*`)
)

// NewGauge creates (once) the gauge.
func NewGauge(name, description string, labels ...string) *Gauge {
	gaugesMu.Lock()
	defer gaugesMu.Unlock()
	name = py.SanitizeMetricName(name)
	if g, ok := gauges[name]; ok {
		return g
	}
	g := &Gauge{labels: labels, prom: register(prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: name, Help: description}, labels))}
	if len(labels) == 0 {
		// exposed at once, with a zero
		g.prom.With(nil)
	}
	g.otel, _ = meter().Float64Gauge(name, metric.WithDescription(description))
	gauges[name] = g
	return g
}

// Set records the first number found in the value ("1.9G" is 1.9): nothing when
// there's none.
func (g *Gauge) Set(ctx context.Context, value any, l Labels) {
	m := number.FindString(py.Str(value))
	if m == "" {
		return
	}
	f, err := strconv.ParseFloat(m, 64)
	if err != nil {
		return
	}
	if l == nil {
		l = Labels{}
	}
	g.prom.With(l).Set(f)
	g.otel.Record(ctx, f, attrs(l))
}

// SortedKeys are the names of the labels.
func SortedKeys(l Labels) []string {
	keys := make([]string, 0, len(l))
	for k := range l {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
