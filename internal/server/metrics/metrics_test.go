package metrics

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestMetricsRecordRequest verifies OBS-002: request counters + durations.
func TestMetricsRecordRequest(t *testing.T) {
	m := New()
	m.RecordRequest(http.StatusOK, 10*time.Millisecond)
	m.RecordRequest(http.StatusOK, 20*time.Millisecond)
	m.RecordRequest(http.StatusNotFound, 5*time.Millisecond)

	if m.RequestsTotal["2xx"] != 2 {
		t.Fatalf("expected 2 requests in 2xx, got %d", m.RequestsTotal["2xx"])
	}
	if m.RequestsTotal["4xx"] != 1 {
		t.Fatalf("expected 1 request in 4xx, got %d", m.RequestsTotal["4xx"])
	}
}

// TestMetricsHandler verifies OBS-002: Prometheus text exposition format.
func TestMetricsHandler(t *testing.T) {
	m := New()
	m.RecordRequest(http.StatusOK, 10*time.Millisecond)
	m.IncActiveTunnels()
	m.IncActiveTunnels()
	m.IncActiveTunnels()
	m.IncActiveChannels()
	m.IncActiveChannels()
	m.RecordChannelEvent("connect")
	m.RecordChannelEvent("connect")
	m.RecordChannelEvent("disconnect")

	h := m.Handler()
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rr.Code)
	}
	body := rr.Body.String()
	if !strings.Contains(body, "# TYPE qalum_requests_total counter") {
		t.Fatal("expected qalum_requests_total counter metric")
	}
	if !strings.Contains(body, "# TYPE qalum_active_tunnels gauge") {
		t.Fatal("expected qalum_active_tunnels gauge metric")
	}
	if !strings.Contains(body, "qalum_active_tunnels 3") {
		t.Fatal("expected active_tunnels value 3")
	}
	if !strings.Contains(body, `qalum_channel_events_total{event="connect"}`) {
		t.Fatal("expected channel_events_total for connect")
	}
}

// TestStatusCategory ensures coarse status buckets.
func TestStatusCategory(t *testing.T) {
	tests := []struct {
		status int
		want   string
	}{
		{200, "2xx"},
		{301, "3xx"},
		{404, "4xx"},
		{500, "5xx"},
		{503, "5xx"},
	}
	for _, tt := range tests {
		if got := statusCategory(tt.status); got != tt.want {
			t.Fatalf("statusCategory(%d) = %s, want %s", tt.status, got, tt.want)
		}
	}
}

func TestActiveGaugesFollowTheLifecycle(t *testing.T) {
	// Both gauges used to be settable only in absolute terms and nothing set
	// them, so they read zero while tunnels were open. A gauge that is always
	// zero is worse than an absent one: it looks like an answer.
	m := New()
	m.IncActiveChannels()
	m.IncActiveTunnels()
	m.IncActiveTunnels()
	m.DecActiveTunnels()

	if m.ActiveChannels != 1 {
		t.Errorf("ActiveChannels = %d, want 1", m.ActiveChannels)
	}
	if m.ActiveTunnels != 1 {
		t.Errorf("ActiveTunnels = %d, want 1", m.ActiveTunnels)
	}

	// A stray decrement must not drive the gauge negative; Prometheus gauges
	// are read as a count of live things.
	m.DecActiveTunnels()
	m.DecActiveTunnels()
	if m.ActiveTunnels != 0 {
		t.Errorf("ActiveTunnels = %d after over-decrementing, want 0", m.ActiveTunnels)
	}
}

func TestMetricsAreSafeUnderConcurrentRequests(t *testing.T) {
	// RecordRequest runs on every public request, so it runs concurrently on
	// many goroutines -- against plain maps, until now. Run with -race.
	m := New()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				m.RecordRequest(http.StatusOK, time.Millisecond)
				m.IncActiveChannels()
				m.DecActiveChannels()
				m.RecordChannelEvent("connect")
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		h := m.Handler()
		for j := 0; j < 50; j++ {
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/metrics", nil))
		}
	}()
	wg.Wait()

	if got := m.RequestsTotal["2xx"]; got != 800 {
		t.Errorf("RequestsTotal[2xx] = %d, want 800", got)
	}
}
