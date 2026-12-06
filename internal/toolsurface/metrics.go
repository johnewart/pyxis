package toolsurface

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	// turnEnds counts turns whose outcome was fixed, by reason: terminal_tool,
	// result_accepted, retry_limit, terminal_conflict, tool_broken.
	turnEnds = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "pyxis_turn_end_reason_total",
		Help: "Turns ended by the tool surface, by reason.",
	}, []string{"reason"})
	// repairRounds counts repair rounds started after invalid input or a
	// terminal conflict, by the kind of failure.
	repairRounds = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "pyxis_turn_repair_rounds_total",
		Help: "Repair rounds offered after invalid terminal-tool input or a terminal conflict.",
	}, []string{"cause"})
)
