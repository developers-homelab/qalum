// Package metrics implements OBS-002: Prometheus-compatible metrics on the
// admin listener at /metrics. Metrics cover request count, duration, tunnel
// count, and channel lifecycle events (OBS-007 groundwork).
package metrics

import (
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/developers-homelab/qalum/internal/logging"
)

// Metrics is the in-memory counters for S4 OBS-002. A production implementation
// would use the prometheus client_golang library; for v0.1 we expose a simple
// text exposition format that is Prometheus-compatible.
type Metrics struct {
	// mu guards every field below. RecordRequest runs on every public
	// request, i.e. concurrently on many goroutines, against plain maps.
	mu sync.Mutex

	// Counters
	RequestsTotal    map[string]int64 // status_category → count
	RequestsDuration map[string]int64 // status_category → microseconds sum
	TunnelCount      int64
	ControlChannels  int64
	ChannelEvents    map[string]int64 // event_type → count

	// Gauges
	ActiveTunnels  int64
	ActiveChannels int64
}

// New creates a zero-valued metrics registry.
func New() *Metrics {
	return &Metrics{
		RequestsTotal:    map[string]int64{},
		RequestsDuration: map[string]int64{},
		ChannelEvents:    map[string]int64{},
	}
}

// RecordRequest records one public request's status + duration (OBS-005).
func (m *Metrics) RecordRequest(status int, duration time.Duration) {
	cat := statusCategory(status)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.RequestsTotal[cat]++
	m.RequestsDuration[cat] += duration.Microseconds()
}

// The active gauges are moved by the lifecycle they measure.
//
// They were only ever settable in absolute terms, and nothing called the
// setters, so both read zero while tunnels were open -- a gauge that is always
// zero is worse than an absent one, because it looks like an answer.

// IncActiveChannels records a Control Channel coming up (OBS-007).
func (m *Metrics) IncActiveChannels() { m.addChannels(1) }

// DecActiveChannels records a Control Channel going away (OBS-007).
func (m *Metrics) DecActiveChannels() { m.addChannels(-1) }

// IncActiveTunnels records a tunnel being allocated (OBS-007).
func (m *Metrics) IncActiveTunnels() { m.addTunnels(1) }

// DecActiveTunnels records a tunnel being released (OBS-007).
func (m *Metrics) DecActiveTunnels() { m.addTunnels(-1) }

func (m *Metrics) addChannels(delta int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ActiveChannels += delta
	if m.ActiveChannels < 0 {
		m.ActiveChannels = 0
	}
}

func (m *Metrics) addTunnels(delta int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ActiveTunnels += delta
	if m.ActiveTunnels < 0 {
		m.ActiveTunnels = 0
	}
}

// RecordChannelEvent records a Control Channel lifecycle event (OBS-007:
// channel lifecycle logging with reasons).
func (m *Metrics) RecordChannelEvent(event string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ChannelEvents[event]++
}

// Handler returns an http.Handler that serves the metrics in Prometheus
// text exposition format (OBS-002).
func (m *Metrics) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		ctx := logging.WithCorrelation(r.Context(), logging.NewCorrelationID())
		r = r.WithContext(ctx)

		m.mu.Lock()
		defer m.mu.Unlock()

		var buf []byte
		// qalum_requests_total
		buf = append(buf, []byte("# HELP qalum_requests_total Total public requests by status category\n")...)
		buf = append(buf, []byte("# TYPE qalum_requests_total counter\n")...)
		for cat, count := range m.RequestsTotal {
			buf = append(buf, []byte("qalum_requests_total{category=\""+cat+"\"} "+strconv.FormatInt(count, 10)+"\n")...)
		}

		// qalum_request_duration_microseconds_sum
		buf = append(buf, []byte("# HELP qalum_request_duration_microseconds_sum Sum of request durations in microseconds by category\n")...)
		buf = append(buf, []byte("# TYPE qalum_request_duration_microseconds_sum counter\n")...)
		for cat, dur := range m.RequestsDuration {
			buf = append(buf, []byte("qalum_request_duration_microseconds_sum{category=\""+cat+"\"} "+strconv.FormatInt(dur, 10)+"\n")...)
		}

		// qalum_active_tunnels
		buf = append(buf, []byte("# HELP qalum_active_tunnels Current active tunnels\n")...)
		buf = append(buf, []byte("# TYPE qalum_active_tunnels gauge\n")...)
		buf = append(buf, []byte("qalum_active_tunnels "+strconv.FormatInt(m.ActiveTunnels, 10)+"\n")...)

		// qalum_active_channels
		buf = append(buf, []byte("# HELP qalum_active_channels Current active Control Channels\n")...)
		buf = append(buf, []byte("# TYPE qalum_active_channels gauge\n")...)
		buf = append(buf, []byte("qalum_active_channels "+strconv.FormatInt(m.ActiveChannels, 10)+"\n")...)

		// qalum_channel_events_total
		buf = append(buf, []byte("# HELP qalum_channel_events_total Control Channel lifecycle events\n")...)
		buf = append(buf, []byte("# TYPE qalum_channel_events_total counter\n")...)
		for event, count := range m.ChannelEvents {
			buf = append(buf, []byte("qalum_channel_events_total{event=\""+event+"\"} "+strconv.FormatInt(count, 10)+"\n")...)
		}

		_, _ = w.Write(buf)
	})
}

// statusCategory maps an HTTP status code to a coarse category for metrics.
func statusCategory(status int) string {
	switch {
	case status >= 200 && status < 300:
		return "2xx"
	case status >= 300 && status < 400:
		return "3xx"
	case status >= 400 && status < 500:
		return "4xx"
	case status >= 500:
		return "5xx"
	default:
		return "other"
	}
}
