// Package pipeline runs sequential, stored, resumable pipelines of agent
// steps. Every state change is written through store.PipelineRunRepo, so a new
// Engine over the same database resumes unfinished runs from stored records.
package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/johnewart/pyxis/internal/llm/common"
	"github.com/johnewart/pyxis/internal/metrics"
	"github.com/johnewart/pyxis/internal/serverutil"
	"github.com/johnewart/pyxis/internal/store"
)

// DefaultMaxNoProgress is the default limit of consecutive no-progress attempts.
const DefaultMaxNoProgress = 3

// DefaultMaxTotalAttempts is the default limit of failed attempts of one
// step, however the failure reasons change.
const DefaultMaxTotalAttempts = 10

// Step is one pipeline step: a named prompt for one agent turn.
type Step struct {
	Name   string `json:"name"`
	Prompt string `json:"prompt"`
	// AgentProfile names the agent/profile for the step.
	AgentProfile string `json:"agent_profile,omitempty"`
	// Story is carried to the step session tool context under "story".
	Story string `json:"story,omitempty"`
	// ProviderID and Model override the profile's LLM provider and model;
	// a fan_out step sets them per item from FanOut.ProviderField/ModelField.
	ProviderID string `json:"provider_id,omitempty"`
	Model      string `json:"model,omitempty"`
	// InputSchemaJSON is a JSON Schema the step input must match.
	InputSchemaJSON string `json:"input_schema_json,omitempty"`
	// Output is the typed result the step must produce; nil means untyped.
	Output *OutputSchema `json:"output_schema,omitempty"`
	// RetryLimit is the most attempts without progress; 0 uses the engine limit.
	RetryLimit int `json:"retry_limit,omitempty"`
	// MaxTotalAttempts is the most failed attempts however the reasons change;
	// 0 uses the engine limit. Go-side only: it is not carried in the
	// pipeline.v1 proto (that needs a regenerated wire type).
	MaxTotalAttempts int `json:"max_total_attempts,omitempty"`
	// Kind is "" (agent step) or StepKindJudge. A judge step judges its
	// output: with a Prompt the agent produces it first and rejection reasons
	// feed the next attempt; without one it judges its input.
	Kind string `json:"kind,omitempty"`
	// Judge is the registered judge name for a judge step.
	Judge string `json:"judge,omitempty"`
	// JudgeTimeoutMS bounds one judge call; 0 uses DefaultJudgeTimeout.
	JudgeTimeoutMS int `json:"judge_timeout_ms,omitempty"`
	// FanOut configures a StepKindFanOut step.
	FanOut *FanOut `json:"fan_out,omitempty"`
}

// OutputSchema is the stored form of llm.v1.ResultSpec.
type OutputSchema struct {
	JSONSchema     string `json:"json_schema"`
	Name           string `json:"name,omitempty"`
	MaxCorrections int    `json:"max_corrections,omitempty"`
}

// Definition is the stored shape of a pipeline.
type Definition struct {
	Steps []Step `json:"steps"`
}

// StepRequest is what the engine hands the runner for one attempt.
type StepRequest struct {
	RunID string
	// Scope is the tenant and scope the run belongs to.
	Scope     serverutil.Scope
	SessionID string
	StepIndex int
	StepName  string
	Attempt   int
	// Prompt is the full prompt: the step prompt, its input and, on a retry,
	// the previous attempt's failure reasons.
	Prompt string
	// InputJSON is the previous step's typed output (the run input for step 0).
	InputJSON string
	// Output is the step's typed result schema (nil when untyped).
	Output *OutputSchema
	// AgentProfile is the step's agent profile reference.
	AgentProfile string
	// Story is the step story key.
	Story string
	// ProviderID and Model, when set, override the agent profile's LLM
	// provider and model for the step's session.
	ProviderID string
	Model      string
	// Reasons are the previous attempt's failure reasons (nil on a first attempt).
	Reasons []string
	// Metadata is the caller-supplied run metadata. The engine never reads
	// its values; each request has its own copy.
	Metadata map[string]string
}

// DecodeMetadata decodes stored run metadata. Empty or invalid JSON gives a
// nil map; invalid JSON is logged.
func DecodeMetadata(runID, s string) map[string]string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	var m map[string]string
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		log.Printf("pipeline: run %s: decode metadata: %v", runID, err)
		return nil
	}
	if len(m) == 0 {
		return nil
	}
	return m
}

// StepResult is the outcome of one agent turn. A non-empty Reasons means the
// turn's typed result failed validation; OutputJSON is then ignored.
type StepResult struct {
	OutputJSON string
	Reasons    []string
	// SessionID is the agent session the turn ran in, when the runner made
	// one; it is stored on the attempt so the attempt leads to its transcript.
	SessionID string
}

// StepRunner runs one agent turn ending in a validated typed result. A
// returned error is a step failure; if ctx is canceled it must return promptly.
// The story 2 agent runner is adapted to this interface by the caller.
type StepRunner interface {
	RunStep(ctx context.Context, req StepRequest) (StepResult, error)
}

// Options configures an Engine.
type Options struct {
	// MaxNoProgress is the limit of consecutive no-progress attempts; <=0 uses DefaultMaxNoProgress.
	MaxNoProgress int
	// MaxTotalAttempts is the limit of failed attempts per step; <=0 uses DefaultMaxTotalAttempts.
	MaxTotalAttempts int
	Metrics       *metrics.Pipeline
	// Hooks resolves judges by name; nil means none are registered.
	Hooks *Registry
	// MaxParallelSessions bounds the child steps one run executes at once,
	// across its fan_out steps; <=0 uses DefaultMaxParallelSessions.
	MaxParallelSessions int
	// EventRing and EventBuffer size the per-run event ring and each
	// subscriber's channel; <=0 uses the defaults.
	EventRing   int
	EventBuffer int
	// Tracer records spans for runs, steps, attempts and judge calls; nil
	// records none.
	Tracer trace.Tracer
}

// Engine executes pipeline runs.
type Engine struct {
	repo    *store.PipelineRunRepo
	runner  StepRunner
	limit   int
	// totalLimit is the per-step limit of failed attempts of any reasons.
	totalLimit int
	metrics *metrics.Pipeline
	hooks   *Registry
	tracer  trace.Tracer
	// sessionLimit is the per-run cap on parallel child steps.
	sessionLimit int

	mu       sync.Mutex
	active   map[string]*activeRun
	stopping bool
	subs     map[string][]chan ProgressFrame
	lastProg map[string]ProgressFrame

	// bus holds the per-run event buses; eventRing and eventBuf size them.
	bus       map[string]*runBus
	eventRing int
	eventBuf  int
}

type activeRun struct {
	// sem is the run-level semaphore bounding parallel child sessions.
	sem chan struct{}
	cancel context.CancelFunc
	done   chan struct{}
	// canceled is set by CancelRun so the run loop records canceled, not failed.
	canceled bool
}

// New returns an engine. Call Resume to continue unfinished runs.
func New(repo *store.PipelineRunRepo, runner StepRunner, opts Options) *Engine {
	limit := opts.MaxNoProgress
	if limit <= 0 {
		limit = DefaultMaxNoProgress
	}
	tl := opts.MaxTotalAttempts
	if tl <= 0 {
		tl = DefaultMaxTotalAttempts
	}
	sl := opts.MaxParallelSessions
	if sl <= 0 {
		sl = DefaultMaxParallelSessions
	}
	ring, buf := opts.EventRing, opts.EventBuffer
	if ring <= 0 {
		ring = DefaultEventRing
	}
	if buf <= 0 {
		buf = DefaultEventBuffer
	}
	tracer := opts.Tracer
	if tracer == nil {
		tracer = noop.NewTracerProvider().Tracer("")
	}
	return &Engine{repo: repo, runner: runner, limit: limit, totalLimit: tl, metrics: opts.Metrics, hooks: opts.Hooks, tracer: tracer, sessionLimit: sl,
		active: map[string]*activeRun{}, subs: map[string][]chan ProgressFrame{}, lastProg: map[string]ProgressFrame{},
		bus: map[string]*runBus{}, eventRing: ring, eventBuf: buf}
}

// Progress is the concrete definition of progress between two consecutive
// failed attempts of the same step: the set of failure reasons (order and
// duplicates ignored) differs from the previous attempt's. A first failed
// attempt has no previous one and counts as the baseline. The retry counter
// is the number of consecutive failed attempts with an unchanged reason set;
// it resets to 1 when the set changes, and the run fails when it reaches the
// engine's limit.
func Progress(prev, cur []string) bool {
	return !slices.Equal(normalize(prev), normalize(cur))
}

func normalize(r []string) []string {
	out := make([]string, 0, len(r))
	for _, s := range r {
		out = append(out, strings.TrimSpace(s))
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// StartRun stores a new run and starts executing it in the background.
func (e *Engine) StartRun(ctx context.Context, sc serverutil.Scope, id, name string, def Definition, inputJSON string, metadata map[string]string) error {
	if len(def.Steps) == 0 {
		return errors.New("start pipeline run: definition has no steps")
	}
	defJSON, err := json.Marshal(def)
	if err != nil {
		return fmt.Errorf("start pipeline run: encode definition: %w", err)
	}
	var metaJSON string
	if len(metadata) > 0 {
		mb, err := json.Marshal(metadata)
		if err != nil {
			return fmt.Errorf("start pipeline run: encode metadata: %w", err)
		}
		metaJSON = string(mb)
	}
	row := &store.PipelineRunRow{
		MetadataJSON: metaJSON, ID: id, PipelineName: name, DefinitionJSON: string(defJSON), InputJSON: inputJSON,
		Status: store.PipelineRunRunning,
	}
	if err := e.createRun(ctx, sc, row); err != nil {
		return fmt.Errorf("start pipeline run: %w", err)
	}
	// The run outlives the request that started it, but stays in its trace.
	e.launch(trace.SpanContextFromContext(ctx), sc, row)
	return nil
}

// Resume starts every unfinished stored run that is not already active.
func (e *Engine) Resume(ctx context.Context) error {
	rows, err := e.repo.ListUnfinishedRuns(ctx)
	if err != nil {
		return fmt.Errorf("resume pipeline runs: %w", err)
	}
	for i := range rows {
		row := rows[i]
		e.launch(trace.SpanContext{}, serverutil.Scope{TenantID: row.TenantID, ScopeID: row.ScopeID}, &row)
	}
	return nil
}

// CancelRun cancels the in-flight agent turn and stores the run as canceled.
func (e *Engine) CancelRun(ctx context.Context, sc serverutil.Scope, id string) error {
	e.mu.Lock()
	ar := e.active[id]
	if ar != nil {
		ar.canceled = true
	}
	e.mu.Unlock()
	if ar != nil {
		ar.cancel()
		select {
		case <-ar.done:
		case <-ctx.Done():
			return ctx.Err()
		}
		return nil
	}
	row, err := e.repo.GetRun(ctx, sc, id)
	if err != nil {
		return fmt.Errorf("cancel pipeline run: %w", err)
	}
	if row.Status != store.PipelineRunPending && row.Status != store.PipelineRunRunning {
		return nil
	}
	return e.finish(ctx, sc, row, store.PipelineRunCanceled, "canceled")
}

// Stop ends every active run's in-flight turn WITHOUT recording the runs as
// canceled, so a new engine on the same database resumes them, and waits for
// them to stop or ctx to end. Runs cannot be started after Stop.
func (e *Engine) Stop(ctx context.Context) error {
	e.mu.Lock()
	e.stopping = true
	var runs []*activeRun
	for _, ar := range e.active {
		runs = append(runs, ar)
	}
	e.mu.Unlock()
	for _, ar := range runs {
		ar.cancel()
	}
	for _, ar := range runs {
		select {
		case <-ar.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (e *Engine) isStopping() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.stopping
}

// Wait blocks until the run is no longer active in this engine.
func (e *Engine) Wait(ctx context.Context, id string) error {
	e.mu.Lock()
	ar := e.active[id]
	e.mu.Unlock()
	if ar == nil {
		return nil
	}
	select {
	case <-ar.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (e *Engine) launch(parent trace.SpanContext, sc serverutil.Scope, row *store.PipelineRunRow) {
	e.mu.Lock()
	if _, ok := e.active[row.ID]; ok || e.stopping {
		e.mu.Unlock()
		return
	}
	base := context.Background()
	if parent.IsValid() {
		base = trace.ContextWithSpanContext(base, parent)
	}
	ctx, cancel := context.WithCancel(base)
	ar := &activeRun{cancel: cancel, done: make(chan struct{}), sem: make(chan struct{}, e.sessionLimit)}
	e.active[row.ID] = ar
	e.mu.Unlock()
	e.metrics.RunStarted()
	go func() {
		defer func() {
			cancel()
			e.mu.Lock()
			delete(e.active, row.ID)
			e.mu.Unlock()
			e.closeProgress(row.ID)
			close(ar.done)
		}()
		e.execute(ctx, ar, sc, row)
	}()
}

func (e *Engine) isCanceled(ar *activeRun) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return ar.canceled
}

// finish stores a final status. It uses a context detached from cancellation
// so a canceled run is still recorded.
func (e *Engine) finish(ctx context.Context, sc serverutil.Scope, row *store.PipelineRunRow, status, reason string) error {
	now := time.Now()
	row.Status = status
	row.FailureReason = reason
	row.FinishedAt = &now
	if status == store.PipelineRunCanceled {
		row.FailureReason = ""
	}
	if err := e.updateRun(context.WithoutCancel(ctx), sc, row); err != nil {
		return fmt.Errorf("finish pipeline run %s: %w", row.ID, err)
	}
	return nil
}

func (e *Engine) execute(ctx context.Context, ar *activeRun, sc serverutil.Scope, row *store.PipelineRunRow) {
	ctx, span := e.tracer.Start(ctx, "pipeline.run", trace.WithAttributes(
		attribute.String("pipeline.run_id", row.ID),
		attribute.String("pipeline.name", row.PipelineName),
		attribute.String("llmd.tenant_id", sc.TenantID),
		attribute.String("llmd.scope_id", sc.ScopeID),
	))
	defer span.End()
	status, err := e.loop(ctx, ar, sc, row)
	span.SetAttributes(attribute.String("pipeline.status", status))
	if row.FailureReason != "" {
		span.SetAttributes(attribute.String("pipeline.failure_reason", row.FailureReason))
	}
	if err != nil {
		log.Printf("pipeline: run %s: %v", row.ID, err)
		span.RecordError(err)
	}
	if err != nil || status == store.PipelineRunFailed {
		span.SetStatus(codes.Error, row.FailureReason)
	}
	e.metrics.RunFinished(status)
}

// loop executes the run and returns its final status.
func (e *Engine) loop(ctx context.Context, ar *activeRun, sc serverutil.Scope, row *store.PipelineRunRow) (string, error) {
	fail := func(status, reason string) (string, error) {
		if err := e.finish(ctx, sc, row, status, reason); err != nil {
			return status, err
		}
		return status, nil
	}
	var def Definition
	if err := json.Unmarshal([]byte(row.DefinitionJSON), &def); err != nil {
		return fail(store.PipelineRunFailed, "invalid stored definition: "+err.Error())
	}
	if row.Status != store.PipelineRunRunning {
		row.Status = store.PipelineRunRunning
		if err := e.updateRun(ctx, sc, row); err != nil {
			return store.PipelineRunFailed, fmt.Errorf("mark run running: %w", err)
		}
	}
	for row.CurrentStep < len(def.Steps) {
		if ctx.Err() != nil {
			if !e.isCanceled(ar) && e.isStopping() {
				return "interrupted", nil
			}
			return fail(store.PipelineRunCanceled, "")
		}
		step := def.Steps[row.CurrentStep]
		input := row.InputJSON
		if row.CurrentStep > 0 {
			input = row.OutputJSON
		}
		if step.InputSchemaJSON != "" && strings.TrimSpace(input) != "" {
			if errs := common.ValidateAgainstSchema(json.RawMessage(step.InputSchemaJSON), input); len(errs) > 0 {
				return fail(store.PipelineRunFailed, fmt.Sprintf("step %q input does not match input_schema_json: %s", step.Name, strings.Join(errs, "; ")))
			}
		}
		var (
			out      string
			reasons  []string
			canceled bool
			err      error
		)
		sctx, sspan := e.tracer.Start(ctx, "pipeline.step", trace.WithAttributes(
			attribute.String("pipeline.run_id", row.ID),
			attribute.String("pipeline.step", step.Name),
			attribute.Int("pipeline.step_index", row.CurrentStep),
			attribute.String("pipeline.step_kind", step.Kind),
		))
		if step.Kind == StepKindFanOut {
			out, reasons, canceled, err = e.runFanOut(sctx, ar, sc, row, step, input)
		} else {
			out, reasons, canceled, err = e.runStep(sctx, ar, sc, row, step, input)
		}
		endSpan(sspan, err, canceled, reasons)
		if err != nil {
			return store.PipelineRunFailed, err
		}
		if canceled {
			if !e.isCanceled(ar) && e.isStopping() {
				return "interrupted", nil
			}
			return fail(store.PipelineRunCanceled, "")
		}
		if reasons != nil {
			return fail(store.PipelineRunFailed, fmt.Sprintf("step %q failed: %s", step.Name, strings.Join(reasons, "; ")))
		}
		row.OutputJSON = out
		row.CurrentStep++
		if err := e.updateRun(ctx, sc, row); err != nil {
			return store.PipelineRunFailed, fmt.Errorf("store step output: %w", err)
		}
	}
	return fail(store.PipelineRunSucceeded, "")
}

// runStep runs attempts of one step. It returns the output on success, the
// final reasons when retries are exhausted, or canceled=true.
func (e *Engine) runStep(ctx context.Context, ar *activeRun, sc serverutil.Scope, row *store.PipelineRunRow, step Step, input string) (string, []string, bool, error) {
	stored, err := e.repo.ListAttemptsForStep(ctx, sc, row.ID, row.CurrentStep)
	if err != nil {
		return "", nil, false, fmt.Errorf("list attempts: %w", err)
	}
	var (
		prev    []string
		count   int
		attempt int
		failed  int
	)
	for i := range stored {
		a := &stored[i]
		if a.StepIndex != row.CurrentStep {
			continue
		}
		if a.Attempt > attempt {
			attempt = a.Attempt
		}
		switch a.Status {
		case "failed":
			failed++
			var rs []string
			if a.Reasons != "" {
				if err := json.Unmarshal([]byte(a.Reasons), &rs); err != nil {
					return "", nil, false, fmt.Errorf("decode stored reasons: %w", err)
				}
			}
			if count > 0 && !Progress(prev, rs) {
				count++
			} else {
				count = 1
			}
			prev = rs
		case "running":
			// Left over from an interrupted engine: record it and move on.
			now := time.Now()
			a.Status, a.FinishedAt = "interrupted", &now
			if err := e.updateAttempt(ctx, sc, a); err != nil {
				return "", nil, false, fmt.Errorf("close interrupted attempt: %w", err)
			}
		}
	}
	limit := e.limit
	if step.RetryLimit > 0 {
		limit = step.RetryLimit
	}
	totalLimit := e.totalLimit
	if step.MaxTotalAttempts > 0 {
		totalLimit = step.MaxTotalAttempts
	}
	if count >= limit || failed >= totalLimit {
		return "", prev, false, nil
	}
	for {
		attempt++
		att := &store.PipelineStepAttemptRow{
			ID: fmt.Sprintf("%s-s%d-a%d", row.ID, row.CurrentStep, attempt), RunID: row.ID,
			StepIndex: row.CurrentStep, Attempt: attempt, StepName: step.Name,
			Status: "running", InputJSON: input, SessionID: row.SessionID,
		}
		if err := e.createAttempt(ctx, sc, att); err != nil {
			return "", nil, false, fmt.Errorf("create attempt: %w", err)
		}
		start := time.Now()
		actx, aspan := e.tracer.Start(ctx, "pipeline.attempt", trace.WithAttributes(
			attribute.String("pipeline.run_id", row.ID),
			attribute.String("pipeline.step", step.Name),
			attribute.Int("pipeline.step_index", row.CurrentStep),
			attribute.Int("pipeline.attempt", attempt),
			attribute.String("pipeline.agent_profile", step.AgentProfile),
			// The input names what this attempt works on (a fan-out item's
			// chapter and reviewer, for example); clipped to keep spans small.
			attribute.String("pipeline.input", clip(input, maxSpanInput)),
		))
		var (
			res    StepResult
			runErr error
		)
		if step.Kind == StepKindJudge && strings.TrimSpace(step.Prompt) == "" {
			res.OutputJSON = input
		} else {
			res, runErr = e.runner.RunStep(actx, StepRequest{
				RunID: row.ID, Scope: sc, SessionID: row.SessionID, StepIndex: row.CurrentStep, StepName: step.Name,
				Attempt: attempt, Prompt: buildPrompt(step, input, prev), InputJSON: input, Reasons: prev,
				Output: step.Output, AgentProfile: step.AgentProfile, Story: step.Story,
				ProviderID: step.ProviderID, Model: step.Model,
				Metadata: DecodeMetadata(row.ID, row.MetadataJSON),
			})
		}
		if step.Kind == StepKindJudge && runErr == nil && ctx.Err() == nil && len(res.Reasons) == 0 {
			var jr []string
			res.OutputJSON, jr = e.judge(actx, sc, row.ID, row.CurrentStep, attempt, step, res.OutputJSON)
			res.Reasons = jr
		}
		now := time.Now()
		att.FinishedAt = &now
		outcome := "succeeded"
		var reasons []string
		switch {
		case ctx.Err() != nil:
			outcome = "canceled"
		case runErr != nil:
			outcome, reasons = "failed", []string{runErr.Error()}
		case len(res.Reasons) > 0:
			outcome, reasons = "failed", res.Reasons
		}
		if outcome == "succeeded" && step.Output != nil && strings.TrimSpace(step.Output.JSONSchema) != "" {
			if errs := common.ValidateAgainstSchema(json.RawMessage(step.Output.JSONSchema), res.OutputJSON); len(errs) > 0 {
				outcome, reasons = "failed", errs
			}
		}
		att.Status = outcome
		if res.SessionID != "" {
			att.SessionID = res.SessionID
		}
		aspan.SetAttributes(attribute.String("pipeline.outcome", outcome), attribute.Int("pipeline.output_bytes", len(res.OutputJSON)))
		endSpan(aspan, runErr, outcome == "canceled", reasons)
		if outcome == "succeeded" {
			att.OutputJSON = res.OutputJSON
		}
		if reasons != nil {
			b, err := json.Marshal(reasons)
			if err != nil {
				return "", nil, false, fmt.Errorf("encode reasons: %w", err)
			}
			att.Reasons = string(b)
		}
		if err := e.updateAttempt(context.WithoutCancel(ctx), sc, att); err != nil {
			return "", nil, false, fmt.Errorf("update attempt: %w", err)
		}
		e.metrics.StepAttempt(outcome, time.Since(start))
		switch outcome {
		case "succeeded":
			return res.OutputJSON, nil, false, nil
		case "canceled":
			return "", nil, true, nil
		}
		var cfgErr *ConfigError
		if runErr != nil && errors.As(runErr, &cfgErr) {
			return "", reasons, false, nil
		}
		if count > 0 && !Progress(prev, reasons) {
			count++
		} else {
			count = 1
		}
		prev = reasons
		failed++
		if count >= limit || failed >= totalLimit {
			return "", reasons, false, nil
		}
	}
}

// maxSpanInput bounds the step input recorded on an attempt span.
const maxSpanInput = 512

// clip returns s cut to at most n bytes, marked when cut.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// endSpan records how a step or attempt ended and ends span.
func endSpan(span trace.Span, err error, canceled bool, reasons []string) {
	switch {
	case err != nil:
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	case canceled:
		span.SetAttributes(attribute.Bool("pipeline.canceled", true))
	case len(reasons) > 0:
		span.SetAttributes(attribute.StringSlice("pipeline.failure_reasons", reasons))
		span.SetStatus(codes.Error, strings.Join(reasons, "; "))
	}
	span.End()
}

func buildPrompt(step Step, input string, reasons []string) string {
	var b strings.Builder
	b.WriteString(step.Prompt)
	if input != "" {
		b.WriteString("\n\nInput:\n")
		b.WriteString(input)
	}
	if len(reasons) > 0 {
		b.WriteString("\n\nYour previous attempt failed for these reasons:\n")
		for _, r := range reasons {
			b.WriteString("- ")
			b.WriteString(r)
			b.WriteString("\n")
		}
		b.WriteString("Fix them in this attempt.")
	}
	return b.String()
}
