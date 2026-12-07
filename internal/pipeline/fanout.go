package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/johnewart/pyxis/internal/serverutil"
	"github.com/johnewart/pyxis/internal/store"
)

// StepKindFanOut is the Step.Kind of a fan_out step.
const StepKindFanOut = "fan_out"

const (
	// DefaultFanOutParallel is the cap on parallel children when MaxParallel is 0.
	DefaultFanOutParallel = 4
	// DefaultMaxParallelSessions is the per-run cap on parallel child steps.
	DefaultMaxParallelSessions = 8
	// childIndexBase separates child step runs from the run's own step
	// indexes: child i of the fan_out step at index p is stored as a step run
	// with step_index (p+1)*childIndexBase+i, so no schema change is needed.
	childIndexBase = 1_000_000
)

// FanOut configures a fan_out step: Child runs once per element of the list
// at ListField in the output of SourceStep (the previous step's output when
// SourceStep is empty).
type FanOut struct {
	SourceStep  string `json:"source_step,omitempty"`
	ListField   string `json:"list_field,omitempty"`
	MaxParallel int    `json:"max_parallel,omitempty"`
	Child       *Step  `json:"child"`
	// ProfileField names a string field in each list item that overrides
	// the child's agent profile.
	ProfileField string `json:"profile_field,omitempty"`
	// ProviderField and ModelField name string fields in each list item that
	// set the child session's LLM provider and model.
	ProviderField string `json:"provider_field,omitempty"`
	ModelField    string `json:"model_field,omitempty"`
}

// ProgressFrame is fan-out progress: Completed of Total children finished.
type ProgressFrame struct {
	RunID     string
	StepIndex int
	StepName  string
	Completed int
	Total     int
}

// FanOutItem is one collected child result. Status is "succeeded" or
// "failed"; a failed item carries its Reasons and is never dropped.
type FanOutItem struct {
	Index   int             `json:"index"`
	Status  string          `json:"status"`
	Output  json.RawMessage `json:"output,omitempty"`
	Reasons []string        `json:"reasons,omitempty"`
}

// FanOutResult is the typed list a fan_out step outputs, in item order.
type FanOutResult struct {
	Items  []FanOutItem `json:"items"`
	Total  int          `json:"total"`
	Failed int          `json:"failed"`
}

// ChildStepIndex is the stored step index of child item of the fan_out step at parent.
func ChildStepIndex(parent, item int) int { return (parent+1)*childIndexBase + item }

// ExtractList returns the elements of the list at the dotted path field in
// src (src itself when field is empty).
func ExtractList(src, field string) ([]json.RawMessage, error) {
	cur := json.RawMessage(src)
	if strings.TrimSpace(field) != "" {
		for _, p := range strings.Split(field, ".") {
			var m map[string]json.RawMessage
			if err := json.Unmarshal(cur, &m); err != nil {
				return nil, fmt.Errorf("list field %q: output is not an object at %q", field, p)
			}
			v, ok := m[p]
			if !ok {
				return nil, fmt.Errorf("list field %q: %q not found in output", field, p)
			}
			cur = v
		}
	}
	var items []json.RawMessage
	if err := json.Unmarshal(cur, &items); err != nil {
		return nil, fmt.Errorf("list field %q is not a list: %w", field, err)
	}
	return items, nil
}

// WatchProgress subscribes to fan-out progress frames of an active run. The
// latest frame is replayed first. The channel is closed when the run ends or
// cancel is called; it is already closed if the run is not active.
func (e *Engine) WatchProgress(runID string) (<-chan ProgressFrame, func()) {
	ch := make(chan ProgressFrame, 64)
	e.mu.Lock()
	if _, ok := e.active[runID]; !ok {
		e.mu.Unlock()
		close(ch)
		return ch, func() {}
	}
	if f, ok := e.lastProg[runID]; ok {
		ch <- f
	}
	e.subs[runID] = append(e.subs[runID], ch)
	e.mu.Unlock()
	cancel := func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		subs := e.subs[runID]
		for i, c := range subs {
			if c == ch {
				e.subs[runID] = append(subs[:i:i], subs[i+1:]...)
				close(ch)
				return
			}
		}
	}
	return ch, cancel
}

// closeProgress ends every subscription of a finished run.
func (e *Engine) closeProgress(runID string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, ch := range e.subs[runID] {
		close(ch)
	}
	delete(e.subs, runID)
	delete(e.lastProg, runID)
	e.closeBusLocked(runID)
}

func (e *Engine) publishProgress(f ProgressFrame) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.lastProg[f.RunID] = f
	for _, ch := range e.subs[f.RunID] {
		select {
		case ch <- f:
		default:
			// Subscriber is behind: drop its oldest frame, keep the newest.
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- f:
			default:
			}
		}
	}
}

// runFanOut runs the child once per list item. Same return shape as runStep.
func (e *Engine) runFanOut(ctx context.Context, ar *activeRun, sc serverutil.Scope, row *store.PipelineRunRow, step Step, input string) (string, []string, bool, error) {
	fo := step.FanOut
	if fo == nil || fo.Child == nil {
		return "", []string{"fan_out step has no child"}, false, nil
	}
	stored, err := e.repo.ListAttempts(ctx, sc, row.ID)
	if err != nil {
		return "", nil, false, fmt.Errorf("list attempts: %w", err)
	}
	src := input
	if fo.SourceStep != "" {
		found := false
		for i := range stored {
			a := &stored[i]
			if a.StepIndex < row.CurrentStep && a.StepName == fo.SourceStep && a.Status == "succeeded" {
				src, found = a.OutputJSON, true
			}
		}
		if !found {
			return "", []string{fmt.Sprintf("fan_out source step %q has no output", fo.SourceStep)}, false, nil
		}
	}
	items, err := ExtractList(src, fo.ListField)
	if err != nil {
		return "", []string{err.Error()}, false, nil
	}
	if len(items) >= childIndexBase {
		return "", []string{fmt.Sprintf("fan_out list has %d items; the limit is %d", len(items), childIndexBase-1)}, false, nil
	}
	itemsJSON, err := json.Marshal(items)
	if err != nil {
		return "", nil, false, fmt.Errorf("encode fan_out items: %w", err)
	}
	// The fan_out step's own step run holds the resolved list as its input.
	var parent *store.PipelineStepAttemptRow
	done := map[int]string{}
	lo, hi := (row.CurrentStep+1)*childIndexBase, (row.CurrentStep+2)*childIndexBase
	for i := range stored {
		a := &stored[i]
		if a.StepIndex == row.CurrentStep && a.Attempt == 1 {
			parent = a
		}
		if a.StepIndex >= lo && a.StepIndex < hi && a.Status == "succeeded" {
			done[a.StepIndex-lo] = a.OutputJSON
		}
	}
	if parent == nil {
		parent = &store.PipelineStepAttemptRow{
			ID: fmt.Sprintf("%s-s%d-a1", row.ID, row.CurrentStep), RunID: row.ID, StepIndex: row.CurrentStep, Attempt: 1,
			StepName: step.Name, Status: "running", InputJSON: string(itemsJSON), SessionID: row.SessionID,
		}
		if err := e.createAttempt(ctx, sc, parent); err != nil {
			return "", nil, false, fmt.Errorf("create fan_out attempt: %w", err)
		}
	} else {
		parent.Status, parent.FinishedAt, parent.InputJSON = "running", nil, string(itemsJSON)
		if err := e.updateAttempt(ctx, sc, parent); err != nil {
			return "", nil, false, fmt.Errorf("reopen fan_out attempt: %w", err)
		}
	}
	total := len(items)
	maxPar := fo.MaxParallel
	if maxPar <= 0 {
		maxPar = DefaultFanOutParallel
	}
	results := make([]FanOutItem, total)
	var (
		mu        sync.Mutex
		completed int
		firstErr  error
		wg        sync.WaitGroup
	)
	// progress must be called with mu held.
	progress := func() {
		e.publishProgress(ProgressFrame{RunID: row.ID, StepIndex: row.CurrentStep, StepName: step.Name, Completed: completed, Total: total})
	}
	mu.Lock()
	progress()
	mu.Unlock()
	local := make(chan struct{}, maxPar)
	child := *fo.Child
loop:
	for i := 0; i < total; i++ {
		i := i
		if out, ok := done[i]; ok {
			results[i] = FanOutItem{Index: i, Status: "succeeded", Output: rawOrString(out)}
			mu.Lock()
			completed++
			progress()
			mu.Unlock()
			continue
		}
		select {
		case local <- struct{}{}:
		case <-ctx.Done():
			break loop
		}
		select {
		case ar.sem <- struct{}{}:
		case <-ctx.Done():
			<-local
			break loop
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-ar.sem; <-local }()
			e.metrics.FanOutChildStarted()
			crow := *row
			crow.CurrentStep = ChildStepIndex(row.CurrentStep, i)
			cs := child
			cs.Name = fmt.Sprintf("%s[%d]", step.Name, i)
			var profileFromItem string
			var itemObj map[string]json.RawMessage
			parsed := false
			for _, f := range []struct {
				field string
				dst   *string
			}{{fo.ProfileField, &profileFromItem}, {fo.ProviderField, &cs.ProviderID}, {fo.ModelField, &cs.Model}} {
				if f.field == "" {
					continue
				}
				bad := ""
				if !parsed {
					parsed = true
					if err := json.Unmarshal(items[i], &itemObj); err != nil {
						itemObj = nil
						bad = fmt.Sprintf("fan_out item %d is not a JSON object, cannot read %q", i, f.field)
					}
				} else if itemObj == nil {
					bad = fmt.Sprintf("fan_out item %d is not a JSON object, cannot read %q", i, f.field)
				}
				if bad == "" {
					if raw, ok := itemObj[f.field]; ok {
						if err := json.Unmarshal(raw, f.dst); err != nil {
							bad = fmt.Sprintf("field %q of item %d is not a string", f.field, i)
						}
					}
				}
				if bad != "" {
					e.metrics.FanOutChildFinished("failed")
					mu.Lock()
					results[i] = FanOutItem{Index: i, Status: "failed", Reasons: []string{bad}}
					completed++
					progress()
					mu.Unlock()
					return
				}
			}
			if profileFromItem != "" {
				cs.AgentProfile = profileFromItem
			}
			// One span per item groups that item's attempts, so its retries
			// show together under it (named for the item, e.g.
			// "review_chapters[3] owlbert-reviewer-style").
			spanName := cs.Name
			if cs.AgentProfile != "" {
				spanName += " " + cs.AgentProfile
			}
			ictx, ispan := e.tracer.Start(ctx, spanName, trace.WithAttributes(
				attribute.String("pipeline.run_id", row.ID),
				attribute.String("pipeline.step", step.Name),
				attribute.Int("pipeline.item_index", i),
				attribute.String("pipeline.agent_profile", cs.AgentProfile),
				attribute.String("pipeline.input", clip(string(items[i]), maxSpanInput)),
			))
			out, reasons, canceled, cerr := e.runStep(ictx, ar, sc, &crow, cs, string(items[i]))
			if atts, lerr := e.repo.ListAttemptsForStep(context.WithoutCancel(ctx), sc, row.ID, crow.CurrentStep); lerr == nil {
				ispan.SetAttributes(attribute.Int("pipeline.attempts", len(atts)))
			}
			endSpan(ispan, cerr, canceled, reasons)
			item := FanOutItem{Index: i, Status: "succeeded", Output: rawOrString(out)}
			outcome := "succeeded"
			switch {
			case cerr != nil:
				outcome = "error"
				mu.Lock()
				if firstErr == nil {
					firstErr = fmt.Errorf("fan_out item %d: %w", i, cerr)
				}
				mu.Unlock()
			case canceled:
				outcome = "canceled"
			case reasons != nil:
				outcome = "failed"
				item = FanOutItem{Index: i, Status: "failed", Reasons: reasons}
			}
			e.metrics.FanOutChildFinished(outcome)
			mu.Lock()
			results[i] = item
			if outcome == "succeeded" || outcome == "failed" {
				completed++
				progress()
			}
			mu.Unlock()
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return "", nil, false, firstErr
	}
	if ctx.Err() != nil {
		return "", nil, true, nil
	}
	res := FanOutResult{Items: results, Total: total}
	for _, it := range results {
		if it.Status == "failed" {
			res.Failed++
		}
	}
	b, err := json.Marshal(res)
	if err != nil {
		return "", nil, false, fmt.Errorf("encode fan_out result: %w", err)
	}
	now := time.Now()
	parent.Status, parent.OutputJSON, parent.FinishedAt = "succeeded", string(b), &now
	if err := e.updateAttempt(context.WithoutCancel(ctx), sc, parent); err != nil {
		return "", nil, false, fmt.Errorf("update fan_out attempt: %w", err)
	}
	return string(b), nil, false, nil
}

// rawOrString returns s as a JSON value: itself if valid JSON, null if empty,
// else a JSON string.
func rawOrString(s string) json.RawMessage {
	if strings.TrimSpace(s) == "" {
		return json.RawMessage("null")
	}
	if json.Valid([]byte(s)) {
		return json.RawMessage(s)
	}
	b, err := json.Marshal(s)
	if err != nil {
		return json.RawMessage("null")
	}
	return b
}
