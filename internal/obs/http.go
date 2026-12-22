package obs

import (
	"net/http"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

const ns = "cwcloudapi"

// The metrics of the HTTP requests.
var (
	httpRequests = register(prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: ns, Subsystem: ns, Name: "http_requests_total",
		Help: "Total number of requests by method, status and handler.",
	}, []string{"handler", "method", "status"}))
	httpRequestSize = register(prometheus.NewSummaryVec(prometheus.SummaryOpts{
		Namespace: ns, Subsystem: ns, Name: "http_request_size_bytes",
		Help: "Content length of incoming requests by handler. Only value of header is respected. Otherwise ignored. No percentile calculated. ",
	}, []string{"handler"}))
	httpResponseSize = register(prometheus.NewSummaryVec(prometheus.SummaryOpts{
		Namespace: ns, Subsystem: ns, Name: "http_response_size_bytes",
		Help: "Content length of outgoing responses by handler. Only value of header is respected. Otherwise ignored. No percentile calculated. ",
	}, []string{"handler"}))
	httpDurationHighr = register(prometheus.NewHistogram(prometheus.HistogramOpts{
		Namespace: ns, Subsystem: ns, Name: "http_request_duration_highr_seconds",
		Help:    "Latency with many buckets but no API specific labels. Made for more accurate percentile calculations. ",
		Buckets: []float64{0.01, 0.025, 0.05, 0.075, 0.1, 0.25, 0.5, 0.75, 1, 1.5, 2, 2.5, 3, 3.5, 4, 4.5, 5, 7.5, 10, 30, 60},
	}))
	httpDuration = register(prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Namespace: ns, Subsystem: ns, Name: "http_request_duration_seconds",
		Help:    "Latency with only few buckets by handler. Made to be only used if aggregation by handler is important. ",
		Buckets: []float64{0.1, 0.5, 1},
	}, []string{"handler", "method"}))
)

// methods are the known ones: a client can send any name, and each would be a series.
var methods = map[string]bool{
	http.MethodGet: true, http.MethodHead: true, http.MethodPost: true, http.MethodPut: true, http.MethodPatch: true,
	http.MethodDelete: true, http.MethodOptions: true, http.MethodConnect: true, http.MethodTrace: true,
}

// ObserveHTTP records a request. The handler is the template of its route.
func ObserveHTTP(handler, method string, status int, requestSize, responseSize int64, d time.Duration) {
	if !methods[method] {
		method = "other"
	}
	httpRequests.WithLabelValues(handler, method, strconv.Itoa(status/100)+"xx").Inc()
	httpRequestSize.WithLabelValues(handler).Observe(float64(max(requestSize, 0)))
	httpResponseSize.WithLabelValues(handler).Observe(float64(max(responseSize, 0)))
	httpDurationHighr.Observe(d.Seconds())
	httpDuration.WithLabelValues(handler, method).Observe(d.Seconds())
}
