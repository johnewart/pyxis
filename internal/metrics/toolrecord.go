package metrics

import "github.com/prometheus/client_golang/prometheus"

// ToolRecords counts per-call tool-set records written and failed. Methods are
// safe on a nil receiver.
type ToolRecords struct {
	written prometheus.Counter
	failed  prometheus.Counter
}

// NewToolRecords registers the tool-set record metrics on m.
func NewToolRecords(m *Metrics) *ToolRecords {
	t := &ToolRecords{
		written: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: Namespace, Subsystem: "tool_record", Name: "written_total",
			Help: "Per-call tool-set records (registered and offered sets) written.",
		}),
		failed: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: Namespace, Subsystem: "tool_record", Name: "failed_total",
			Help: "Per-call tool-set record writes that failed.",
		}),
	}
	m.reg.MustRegister(t.written, t.failed)
	return t
}

// Written counts one record written.
func (t *ToolRecords) Written() {
	if t == nil {
		return
	}
	t.written.Inc()
}

// Failed counts one failed record write.
func (t *ToolRecords) Failed() {
	if t == nil {
		return
	}
	t.failed.Inc()
}
