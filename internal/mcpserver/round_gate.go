package mcpserver

import (
	"strings"
	"sync"
	"time"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/llm/common/roundhook"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// NotExecutedText is the isError result text for a call the round gate refused.
const NotExecutedText = "Not executed"

// roundGateHoldTimeout is how long a held tools/call waits for the assistant
// message before falling back to arrival order.
const roundGateHoldTimeout = 2 * time.Second

var (
	toolCallsNotExecuted = promauto.NewCounter(prometheus.CounterOpts{
		Namespace: "pyxis", Subsystem: "mcp", Name: "tool_calls_not_executed_total",
		Help: "MCP tool calls refused as Not executed by the CLI round gate.",
	})
	turnsEndedByTerminal = promauto.NewCounter(prometheus.CounterOpts{
		Namespace: "pyxis", Subsystem: "mcp", Name: "turns_ended_by_terminal_tool_total",
		Help: "CLI turns ended by a terminal tool call.",
	})
)

// SetKindResolver sets the lookup of a tool's declared terminal kind, taken
// from the tool surface the call is dispatched through.
func (g *roundGate) SetKindResolver(f func(name string) llmv1.TerminalKind) {
	g.mu.Lock()
	g.kindOf = f
	g.mu.Unlock()
}

// isTerminalTool reports whether a tool can end the turn: its declared kind
// is ALWAYS or POSSIBLY. The caller holds g.mu. Without a resolver (no tool
// surface known) no tool is terminal.
func (g *roundGate) isTerminalTool(name string) bool {
	if g.kindOf == nil {
		return false
	}
	return g.kindOf(strings.TrimSpace(name)) != llmv1.TerminalKind_TERMINAL_KIND_NEVER
}

// roundGate decides which MCP tools/call of one CLI turn may run.
//
// Hold mode: the assistant message (with every tool_use name of the round)
// is reported through Announce; calls wait for it (up to the timeout) and
// then only the first terminal call of the message runs, the rest of the
// round is refused. This matches the ChatStream loop, which sees the whole
// round.
//
// Arrival mode (no announcement, or the timeout passed): the first terminal
// call to arrive wins and everything arriving later is refused. Unlike other
// providers, a non-terminal call that arrives before the terminal one has
// already run and cannot be undone.
//
// Once a terminal call is admitted the turn has ended: the outcome is fixed,
// stop runs once and every later call is refused.
type roundGate struct {
	mu        sync.Mutex
	hold      bool
	timeout   time.Duration
	announced chan struct{}
	isAnn     bool
	updated   chan struct{}
	round     []string // tool names in message order
	ended     bool
	winner    string
	stop      func()
	stopOnce  sync.Once
	kindOf    func(name string) llmv1.TerminalKind
	ext       *roundhook.Turn // provider-side turn feeding the announcement; may be nil
}

// extAnnounced returns the provider turn's announcement channel (nil when
// the gate has no provider turn, which blocks forever in a select).
func (g *roundGate) extAnnounced() <-chan struct{} {
	if g.ext == nil {
		return nil
	}
	return g.ext.Announced()
}

// pullExt copies the provider turn's announcement into the gate once it exists.
func (g *roundGate) pullExt() {
	if g.ext == nil {
		return
	}
	select {
	case <-g.ext.Announced():
		names := g.ext.Names()
		g.mu.Lock()
		same := g.isAnn && strings.Join(g.round, "\x00") == strings.Join(names, "\x00")
		g.mu.Unlock()
		if !same {
			g.Announce(names)
		}
	default:
	}
}

func newRoundGate(hold bool, stop func()) *roundGate {
	return &roundGate{hold: hold, timeout: roundGateHoldTimeout, announced: make(chan struct{}), updated: make(chan struct{}), stop: stop}
}

// Announce reports the tool names of the assistant message in order.
func (g *roundGate) Announce(names []string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.round = append([]string(nil), names...)
	if !g.isAnn {
		g.isAnn = true
		close(g.announced)
	}
	close(g.updated)
	g.updated = make(chan struct{})
}

func (g *roundGate) updateChan() <-chan struct{} {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.updated
}

// roundHas reports whether the latest announced round contains name.
func (g *roundGate) roundHas(name string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.isAnn {
		return false
	}
	for _, n := range g.round {
		if strings.TrimSpace(n) == name {
			return true
		}
	}
	return false
}

// Outcome returns the winning terminal tool name once the turn ended.
func (g *roundGate) Outcome() (string, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.winner, g.ended
}

// Admit reports whether the call may run. When it returns true for a terminal
// call, the caller must call Finish after the call completes.
func (g *roundGate) Admit(name string) bool {
	name = strings.TrimSpace(name)
	g.pullExt()
	if g.hold {
		// Wait until a round that contains this call was announced (every
		// assistant message of the turn announces its own round).
		t := time.NewTimer(g.timeout)
		for !g.roundHas(name) {
			g.mu.Lock()
			ended := g.ended
			g.mu.Unlock()
			if ended {
				break
			}
			var extUpd <-chan struct{}
			if g.ext != nil {
				extUpd = g.ext.Updated()
			}
			fired := false
			select {
			case <-g.updateChan():
			case <-extUpd:
			case <-t.C:
				fired = true
			}
			g.pullExt()
			if fired {
				break
			}
		}
		t.Stop()
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.ended {
		toolCallsNotExecuted.Inc()
		return false
	}
	inRound := false
	for _, n := range g.round {
		if strings.TrimSpace(n) == name {
			inRound = true
		}
	}
	if g.isAnn && inRound {
		// The round is known: only its first terminal call runs.
		for _, n := range g.round {
			if g.isTerminalTool(n) {
				if strings.TrimSpace(n) != name {
					toolCallsNotExecuted.Inc()
					return false
				}
				g.winner, g.ended = name, true
				return true
			}
		}
		return true
	}
	if g.isTerminalTool(name) {
		g.winner, g.ended = name, true
	}
	return true
}

// Finish stops the CLI process once after the terminal call completed.
func (g *roundGate) Finish(name string) {
	g.mu.Lock()
	ended := g.ended && strings.TrimSpace(name) == g.winner
	g.mu.Unlock()
	if !ended {
		return
	}
	g.stopOnce.Do(func() {
		turnsEndedByTerminal.Inc()
		if g.stop != nil {
			g.stop()
		}
	})
}

// RegisterRoundGate installs a gate for a CLI turn keyed by session id (or
// agent id). stop cancels the CLI stream context (killClaudeCLIProcessTree).
// The returned function removes the gate when the turn is over.
func (s *Server) RegisterRoundGate(key string, hold bool, stop func()) (*roundGate, func()) {
	g := newRoundGate(hold, stop)
	s.gateMu.Lock()
	if s.gates == nil {
		s.gates = map[string]*roundGate{}
	}
	s.gates[key] = g
	s.gateMu.Unlock()
	return g, func() {
		s.gateMu.Lock()
		if s.gates[key] == g {
			delete(s.gates, key)
		}
		s.gateMu.Unlock()
	}
}

func (s *Server) roundGateFor(keys ...string) *roundGate {
	s.gateMu.Lock()
	defer s.gateMu.Unlock()
	for _, k := range keys {
		if g, ok := s.gates[k]; ok && k != "" {
			return g
		}
	}
	// Production path: the CLI provider registered the running turn.
	if t := roundhook.Lookup(keys...); t != nil {
		return t.Gate(func() any {
			g := newRoundGate(true, t.Stop)
			g.ext = t
			return g
		}).(*roundGate)
	}
	return nil
}
