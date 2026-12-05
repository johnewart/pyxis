package metrics

import "github.com/prometheus/client_golang/prometheus"

// TurnResults counts ChatStream turns that carried a ResultSpec, by outcome,
// and the corrections the model needed. Methods are safe on a nil receiver.
type TurnResults struct {
	results     *prometheus.CounterVec
	corrections prometheus.Counter
}

// NewTurnResults registers the result-contract metrics on m.
func NewTurnResults(m *Metrics) *TurnResults {
	t := &TurnResults{
		results: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: Namespace, Subsystem: "turn", Name: "results_total",
			Help: "Turns with a result_spec that finished, by outcome (valid, not_submitted, invalid, canceled).",
		}, []string{"outcome"}),
		corrections: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: Namespace, Subsystem: "turn", Name: "result_corrections_total",
			Help: "submit_result calls rejected by schema validation (each is a correction chance for the model).",
		}),
	}
	m.reg.MustRegister(t.results, t.corrections)
	return t
}

// Outcome counts one finished turn.
func (t *TurnResults) Outcome(outcome string) {
	if t == nil {
		return
	}
	t.results.WithLabelValues(outcome).Inc()
}

// Correction counts one rejected submission.
func (t *TurnResults) Correction() {
	if t == nil {
		return
	}
	t.corrections.Inc()
}
