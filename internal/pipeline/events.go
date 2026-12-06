package pipeline

import (
	"context"
	"encoding/json"
	"log"

	"github.com/johnewart/pyxis/internal/serverutil"
	"github.com/johnewart/pyxis/internal/store"
)

// Event kinds.
const (
	// EventRun is a run create or status/step change.
	EventRun = "run"
	// EventAttempt is an attempt create or change (fan-out children included).
	EventAttempt = "attempt"
)

const (
	// DefaultEventRing is how many recent events per run are kept for resume.
	DefaultEventRing = 512
	// DefaultEventBuffer is each subscriber's channel capacity.
	DefaultEventBuffer = 256
)

// Event is one change to a run or an attempt. Seq increases by one per run.
type Event struct {
	Seq   int64
	RunID string
	Kind  string
	// Run is a copy of the run row (EventRun).
	Run *store.PipelineRunRow
	// Attempt is a copy of the attempt row (EventAttempt).
	Attempt *store.PipelineStepAttemptRow
	// OutputJSON and Reasons are set for an attempt event: the attempt's
	// output and failure reasons.
	OutputJSON string
	Reasons    []string
}

type eventSub struct {
	ch     chan Event
	lagged chan struct{}
	isLag  bool
	closed bool
}

type runBus struct {
	seq  int64
	ring []Event
	subs []*eventSub
}

// EventSubscription is the result of SubscribeEvents.
type EventSubscription struct {
	// Replay holds the events after afterSeq, valid only when OK.
	Replay []Event
	// OK is false when afterSeq is too old (or unknown) for the buffer; the
	// caller must send a snapshot instead.
	OK bool
	// Events delivers live events. It is closed when the run ends, the
	// subscription is canceled, or the subscriber lagged.
	Events <-chan Event
	// Lagged is closed when the subscriber's buffer overflowed. Attempt
	// events are never dropped silently: the subscriber is flagged, stops
	// receiving and must re-snapshot.
	Lagged <-chan struct{}
	Cancel func()
}

func (e *Engine) busLocked(runID string) *runBus {
	b := e.bus[runID]
	if b == nil {
		b = &runBus{}
		e.bus[runID] = b
	}
	return b
}

// SubscribeEvents subscribes to run events with seq greater than afterSeq.
func (e *Engine) SubscribeEvents(runID string, afterSeq int64) EventSubscription {
	e.mu.Lock()
	defer e.mu.Unlock()
	b := e.busLocked(runID)
	sub := &eventSub{ch: make(chan Event, e.eventBuf), lagged: make(chan struct{})}
	res := EventSubscription{Events: sub.ch, Lagged: sub.lagged}
	first := b.seq + 1
	if len(b.ring) > 0 {
		first = b.ring[0].Seq
	}
	if afterSeq >= 0 && afterSeq <= b.seq && afterSeq >= first-1 {
		res.OK = true
		for _, ev := range b.ring {
			if ev.Seq > afterSeq {
				res.Replay = append(res.Replay, ev)
			}
		}
	}
	b.subs = append(b.subs, sub)
	e.metrics.EventSubscriberOpened()
	res.Cancel = func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		cb := e.bus[runID]
		if cb == nil {
			e.closeSubLocked(sub)
			return
		}
		for i, s := range cb.subs {
			if s == sub {
				cb.subs = append(cb.subs[:i:i], cb.subs[i+1:]...)
				break
			}
		}
		e.closeSubLocked(sub)
		if _, active := e.active[runID]; !active && len(cb.subs) == 0 {
			delete(e.bus, runID)
		}
	}
	return res
}

// closeSubLocked closes a subscriber's channel once and updates metrics.
func (e *Engine) closeSubLocked(s *eventSub) {
	if s.closed {
		return
	}
	s.closed = true
	close(s.ch)
	e.metrics.EventSubscriberClosed()
}

// publishLocked appends ev to the run's ring and fans it out.
func (e *Engine) publishLocked(ev Event) {
	b := e.busLocked(ev.RunID)
	b.seq++
	ev.Seq = b.seq
	b.ring = append(b.ring, ev)
	if len(b.ring) > e.eventRing {
		b.ring = append([]Event(nil), b.ring[len(b.ring)-e.eventRing:]...)
	}
	keep := b.subs[:0]
	for _, s := range b.subs {
		select {
		case s.ch <- ev:
			keep = append(keep, s)
		default:
			s.isLag = true
			close(s.lagged)
			e.closeSubLocked(s)
			e.metrics.EventSubscriberLagged()
		}
	}
	b.subs = keep
}

// closeBusLocked ends every event subscription of a finished run.
func (e *Engine) closeBusLocked(runID string) {
	b := e.bus[runID]
	if b == nil {
		return
	}
	for _, s := range b.subs {
		e.closeSubLocked(s)
	}
	delete(e.bus, runID)
}

func (e *Engine) emitRun(row *store.PipelineRunRow) {
	cp := *row
	e.mu.Lock()
	defer e.mu.Unlock()
	e.publishLocked(Event{RunID: cp.ID, Kind: EventRun, Run: &cp})
	if _, active := e.active[cp.ID]; !active && cp.FinishedAt != nil {
		e.closeBusLocked(cp.ID)
	}
}

func (e *Engine) emitAttempt(a *store.PipelineStepAttemptRow) {
	cp := *a
	ev := Event{RunID: cp.RunID, Kind: EventAttempt, Attempt: &cp, OutputJSON: cp.OutputJSON}
	if cp.Reasons != "" {
		if err := json.Unmarshal([]byte(cp.Reasons), &ev.Reasons); err != nil {
			log.Printf("pipeline: run %s attempt %s: decode reasons for event: %v", cp.RunID, cp.ID, err)
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.publishLocked(ev)
}

func (e *Engine) createRun(ctx context.Context, sc serverutil.Scope, row *store.PipelineRunRow) error {
	if err := e.repo.CreateRun(ctx, sc, row); err != nil {
		return err
	}
	e.emitRun(row)
	return nil
}

func (e *Engine) updateRun(ctx context.Context, sc serverutil.Scope, row *store.PipelineRunRow) error {
	if err := e.repo.UpdateRun(ctx, sc, row); err != nil {
		return err
	}
	e.emitRun(row)
	return nil
}

func (e *Engine) createAttempt(ctx context.Context, sc serverutil.Scope, a *store.PipelineStepAttemptRow) error {
	if err := e.repo.CreateAttempt(ctx, sc, a); err != nil {
		return err
	}
	e.emitAttempt(a)
	return nil
}

func (e *Engine) updateAttempt(ctx context.Context, sc serverutil.Scope, a *store.PipelineStepAttemptRow) error {
	if err := e.repo.UpdateAttempt(ctx, sc, a); err != nil {
		return err
	}
	e.emitAttempt(a)
	return nil
}
