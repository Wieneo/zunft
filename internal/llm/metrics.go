package llm

import (
	"github.com/prometheus/client_golang/prometheus"
)

// Metrics are the model-call metrics for Prometheus (and so Mimir), per caller.
type Metrics struct {
	calls    *prometheus.CounterVec
	tokens   *prometheus.CounterVec
	wait     *prometheus.HistogramVec
	ttft     *prometheus.HistogramVec
	duration *prometheus.HistogramVec
	limit    prometheus.Gauge
	hardCap  prometheus.Gauge
	inFlight prometheus.Gauge
	queued   prometheus.Gauge
}

func NewMetrics(reg prometheus.Registerer) *Metrics {
	seconds := []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 20, 40, 80, 160, 320}
	m := &Metrics{
		calls: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "zunft_llm_calls_total", Help: "Model calls through the proxy, by outcome (ok, slow, error).",
		}, []string{"caller", "endpoint", "outcome"}),
		tokens: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "zunft_llm_tokens_total", Help: "Tokens used by model calls, by kind (prompt, output).",
		}, []string{"caller", "kind"}),
		wait: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "zunft_llm_queue_wait_seconds", Help: "Time a chat call waited for a slot.", Buckets: seconds,
		}, []string{"caller"}),
		ttft: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "zunft_llm_time_to_first_token_seconds", Help: "Time to the first streamed token.", Buckets: seconds,
		}, []string{"caller"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "zunft_llm_call_duration_seconds", Help: "Duration of model calls, without the wait.", Buckets: seconds,
		}, []string{"caller", "endpoint"}),
		limit:    prometheus.NewGauge(prometheus.GaugeOpts{Name: "zunft_llm_concurrency_limit", Help: "Chat calls allowed at once now, across all replicas."}),
		hardCap:  prometheus.NewGauge(prometheus.GaugeOpts{Name: "zunft_llm_concurrency_hard_cap", Help: "The hard cap on chat calls at once now."}),
		inFlight: prometheus.NewGauge(prometheus.GaugeOpts{Name: "zunft_llm_in_flight", Help: "Chat calls running now, across all replicas."}),
		queued:   prometheus.NewGauge(prometheus.GaugeOpts{Name: "zunft_llm_queued", Help: "Chat calls waiting for a slot, across all replicas."}),
	}
	reg.MustRegister(m.calls, m.tokens, m.wait, m.ttft, m.duration, m.limit, m.hardCap, m.inFlight, m.queued)
	return m
}

func (m *Metrics) observe(c Call) {
	caller := c.Caller.Label()
	outcome := "ok"
	switch {
	case c.Status != 200:
		outcome = "error"
	case c.Slow:
		outcome = "slow"
	}
	m.calls.WithLabelValues(caller, c.Endpoint, outcome).Inc()
	if c.PromptTokens != nil {
		m.tokens.WithLabelValues(caller, "prompt").Add(float64(*c.PromptTokens))
	}
	if c.OutputTokens != nil {
		m.tokens.WithLabelValues(caller, "output").Add(float64(*c.OutputTokens))
	}
	if c.Endpoint == "chat" {
		m.wait.WithLabelValues(caller).Observe(c.QueueWait.Seconds())
	}
	if c.TTFT != nil {
		m.ttft.WithLabelValues(caller).Observe(c.TTFT.Seconds())
	}
	m.duration.WithLabelValues(caller, c.Endpoint).Observe(c.Duration.Seconds())
}

// gate records the shared gate's state. Every replica reports the same values.
func (m *Metrics) gate(limit, hardCap, running, waiting int) {
	m.limit.Set(float64(limit))
	m.hardCap.Set(float64(hardCap))
	m.inFlight.Set(float64(running))
	m.queued.Set(float64(waiting))
}
