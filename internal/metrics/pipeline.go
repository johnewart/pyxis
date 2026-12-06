package metrics

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// Pipeline records pipeline engine activity. All methods are safe on a nil
// receiver so callers without metrics need no checks.
type Pipeline struct {
	runsStarted  prometheus.Counter
	runsFinished *prometheus.CounterVec
	activeRuns   prometheus.Gauge
	attempts     *prometheus.CounterVec
	stepDuration *prometheus.HistogramVec
	judgeCalls   *prometheus.CounterVec
	judgeSeconds *prometheus.HistogramVec
	fanOutActive prometheus.Gauge
	fanOutDone   *prometheus.CounterVec
	eventSubs    prometheus.Gauge
	eventLagged  prometheus.Counter
}

// NewPipeline registers the pipeline metrics on m.
func NewPipeline(m *Metrics) *Pipeline {
	p := &Pipeline{
		runsStarted: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: Namespace, Subsystem: "pipeline", Name: "runs_started_total",
			Help: "Pipeline runs started or resumed by the engine.",
		}),
		runsFinished: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: Namespace, Subsystem: "pipeline", Name: "runs_finished_total",
			Help: "Pipeline runs that reached a final status, by status (succeeded, failed, canceled).",
		}, []string{"status"}),
		activeRuns: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: Namespace, Subsystem: "pipeline", Name: "active_runs",
			Help: "Pipeline runs currently being executed by the engine.",
		}),
		attempts: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: Namespace, Subsystem: "pipeline", Name: "step_attempts_total",
			Help: "Step attempts that finished, by outcome (succeeded, failed, canceled).",
		}, []string{"outcome"}),
		stepDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: Namespace, Subsystem: "pipeline", Name: "step_duration_seconds",
			Help:    "Time spent on one step attempt, by outcome.",
			Buckets: durationBuckets,
		}, []string{"outcome"}),
		judgeCalls: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: Namespace, Subsystem: "pipeline", Name: "judge_calls_total",
			Help: "Judge calls, by outcome (accept, filter, reject, timeout, missing, error, canceled).",
		}, []string{"outcome"}),
		judgeSeconds: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: Namespace, Subsystem: "pipeline", Name: "judge_duration_seconds",
			Help:    "Time spent in one judge call, by outcome.",
			Buckets: durationBuckets,
		}, []string{"outcome"}),
		fanOutActive: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: Namespace, Subsystem: "pipeline", Name: "fan_out_children_in_flight",
			Help: "Fan-out child steps currently running.",
		}),
		fanOutDone: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: Namespace, Subsystem: "pipeline", Name: "fan_out_children_total",
			Help: "Fan-out child steps that finished, by outcome (succeeded, failed, canceled, error).",
		}, []string{"outcome"}),
		eventSubs: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: Namespace, Subsystem: "pipeline", Name: "event_subscribers_open",
			Help: "Open pipeline run event subscriptions.",
		}),
		eventLagged: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: Namespace, Subsystem: "pipeline", Name: "event_subscribers_lagged_total",
			Help: "Event subscribers flagged as lagged because their buffer was full.",
		}),
	}
	m.reg.MustRegister(p.runsStarted, p.runsFinished, p.activeRuns, p.attempts, p.stepDuration, p.judgeCalls, p.judgeSeconds, p.fanOutActive, p.fanOutDone, p.eventSubs, p.eventLagged)
	return p
}

// EventSubscriberOpened raises the open-subscriber gauge.
func (p *Pipeline) EventSubscriberOpened() {
	if p == nil {
		return
	}
	p.eventSubs.Inc()
}

// EventSubscriberClosed lowers the open-subscriber gauge.
func (p *Pipeline) EventSubscriberClosed() {
	if p == nil {
		return
	}
	p.eventSubs.Dec()
}

// EventSubscriberLagged counts a subscriber flagged as lagged.
func (p *Pipeline) EventSubscriberLagged() {
	if p == nil {
		return
	}
	p.eventLagged.Inc()
}

// RunStarted counts a run start and raises the active gauge.
func (p *Pipeline) RunStarted() {
	if p == nil {
		return
	}
	p.runsStarted.Inc()
	p.activeRuns.Inc()
}

// RunFinished counts a run's final status and lowers the active gauge.
func (p *Pipeline) RunFinished(status string) {
	if p == nil {
		return
	}
	p.runsFinished.WithLabelValues(status).Inc()
	p.activeRuns.Dec()
}

// FanOutChildStarted raises the in-flight child gauge.
func (p *Pipeline) FanOutChildStarted() {
	if p == nil {
		return
	}
	p.fanOutActive.Inc()
}

// FanOutChildFinished lowers the in-flight gauge and counts the outcome.
func (p *Pipeline) FanOutChildFinished(outcome string) {
	if p == nil {
		return
	}
	p.fanOutActive.Dec()
	p.fanOutDone.WithLabelValues(outcome).Inc()
}

// JudgeCall records one finished judge call.
func (p *Pipeline) JudgeCall(outcome string, d time.Duration) {
	if p == nil {
		return
	}
	p.judgeCalls.WithLabelValues(outcome).Inc()
	p.judgeSeconds.WithLabelValues(outcome).Observe(d.Seconds())
}

// StepAttempt records one finished step attempt.
func (p *Pipeline) StepAttempt(outcome string, d time.Duration) {
	if p == nil {
		return
	}
	p.attempts.WithLabelValues(outcome).Inc()
	p.stepDuration.WithLabelValues(outcome).Observe(d.Seconds())
}
