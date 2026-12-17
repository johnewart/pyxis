package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	pipelinev1 "github.com/johnewart/pyxis/gen/pipeline/v1"
	"github.com/johnewart/pyxis/internal/pipeline"
	"github.com/johnewart/pyxis/internal/serverutil"
	"github.com/johnewart/pyxis/internal/store"
	"github.com/johnewart/pyxis/toolschema"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	defaultRunListPage = 50
	maxRunListPage     = 500
)

// RunReader is the read side of the run repository the server uses. Tests
// wrap it to count reads.
type RunReader interface {
	GetRun(ctx context.Context, sc serverutil.Scope, id string) (*store.PipelineRunRow, error)
	ListRunsPage(ctx context.Context, sc serverutil.Scope, statuses []string, limit int, afterID string) ([]store.PipelineRunRow, error)
	ListAttempts(ctx context.Context, sc serverutil.Scope, runID string) ([]store.PipelineStepAttemptRow, error)
}

// PipelineServer implements pipeline.v1.PipelineService over the pipeline
// engine and its run repository.
type PipelineServer struct {
	pipelinev1.UnimplementedPipelineServiceServer
	Engine *pipeline.Engine
	Repo   RunReader
}

var _ pipelinev1.PipelineServiceServer = (*PipelineServer)(nil)

func (s *PipelineServer) ready() error {
	if s == nil || s.Engine == nil || s.Repo == nil {
		return status.Error(codes.FailedPrecondition, "pipeline service is not configured")
	}
	return nil
}

func newRunID() (string, error) {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate run id: %w", err)
	}
	return "run-" + hex.EncodeToString(b[:]), nil
}

// StartRun implements PipelineService.
func (s *PipelineServer) StartRun(ctx context.Context, req *pipelinev1.StartRunRequest) (*pipelinev1.StartRunResponse, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	sc, err := serverutil.ScopeFromContext(ctx)
	if err != nil {
		return nil, err
	}
	def := req.GetDefinition()
	if len(def.GetSteps()) == 0 {
		return nil, status.Error(codes.InvalidArgument, "definition must have at least one step")
	}
	d := pipeline.Definition{}
	for i, st := range def.GetSteps() {
		if strings.TrimSpace(st.GetName()) == "" {
			return nil, status.Errorf(codes.InvalidArgument, "step %d: name is required", i)
		}
		if err := toolschema.CheckObjectSchema(st.GetInputSchemaJson()); err != nil {
			return nil, status.Errorf(codes.InvalidArgument, "step %d: input_schema_json: %v", i, err)
		}
		if st.GetRetryLimit() < 0 {
			return nil, status.Errorf(codes.InvalidArgument, "step %d: retry_limit must not be negative", i)
		}
		ps := pipeline.Step{
			Name: st.GetName(), Prompt: st.GetPrompt(), AgentProfile: st.GetAgentProfile(), Story: st.GetStory(),
			InputSchemaJSON: st.GetInputSchemaJson(), RetryLimit: int(st.GetRetryLimit()),
		}
		if os := st.GetOutputSchema(); os != nil {
			if err := checkResultSpecSchema(os); err != nil {
				return nil, status.Errorf(codes.InvalidArgument, "step %d: output_schema: %v", i, err)
			}
			ps.Output = &pipeline.OutputSchema{JSONSchema: os.GetJsonSchema(), Name: os.GetName(), MaxCorrections: int(os.GetMaxCorrections())}
		}
		if err := applyStepKind(&ps, st, 0); err != nil {
			return nil, status.Errorf(codes.InvalidArgument, "step %d: %v", i, err)
		}
		d.Steps = append(d.Steps, ps)
	}
	if in := req.GetInputJson(); strings.TrimSpace(in) != "" && !json.Valid([]byte(in)) {
		return nil, status.Error(codes.InvalidArgument, "input_json is not valid JSON")
	}
	id, err := newRunID()
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	if err := s.Engine.StartRun(ctx, sc, id, def.GetName(), d, req.GetInputJson(), req.GetMetadata()); err != nil {
		log.Printf("pipeline server: start run: %v", err)
		return nil, status.Error(codes.Internal, err.Error())
	}
	run, err := s.loadRun(ctx, sc, id)
	if err != nil {
		return nil, err
	}
	return &pipelinev1.StartRunResponse{Run: run}, nil
}

// GetRun implements PipelineService.
func (s *PipelineServer) GetRun(ctx context.Context, req *pipelinev1.GetRunRequest) (*pipelinev1.GetRunResponse, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	sc, err := serverutil.ScopeFromContext(ctx)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.GetRunId()) == "" {
		return nil, status.Error(codes.InvalidArgument, "run_id is required")
	}
	run, err := s.loadRun(ctx, sc, req.GetRunId())
	if err != nil {
		return nil, err
	}
	return &pipelinev1.GetRunResponse{Run: run}, nil
}

// ListRuns implements PipelineService. page_token is the offset of the first run.
func (s *PipelineServer) ListRuns(ctx context.Context, req *pipelinev1.ListRunsRequest) (*pipelinev1.ListRunsResponse, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	sc, err := serverutil.ScopeFromContext(ctx)
	if err != nil {
		return nil, err
	}
	// The page token is the id of the last run on the previous page (a keyset
	// cursor), so runs created between requests do not shift the pages.
	afterID := strings.TrimSpace(req.GetPageToken())
	size := int(req.GetPageSize())
	if size < 0 {
		return nil, status.Error(codes.InvalidArgument, "page_size must not be negative")
	}
	if size == 0 {
		size = defaultRunListPage
	}
	if size > maxRunListPage {
		size = maxRunListPage
	}
	var statuses []string
	switch req.GetStatus() {
	case pipelinev1.RunStatus_RUN_STATUS_PENDING:
		statuses = []string{store.PipelineRunPending}
	case pipelinev1.RunStatus_RUN_STATUS_RUNNING:
		statuses = []string{store.PipelineRunRunning}
	case pipelinev1.RunStatus_RUN_STATUS_SUCCEEDED:
		statuses = []string{store.PipelineRunSucceeded}
	case pipelinev1.RunStatus_RUN_STATUS_FAILED:
		statuses = []string{store.PipelineRunFailed, "interrupted"}
	case pipelinev1.RunStatus_RUN_STATUS_CANCELED:
		statuses = []string{store.PipelineRunCanceled}
	}
	matched, err := s.Repo.ListRunsPage(ctx, sc, statuses, size+1, afterID)
	if errors.Is(err, store.ErrPipelineRunNotFound) {
		return nil, status.Error(codes.InvalidArgument, "invalid page_token")
	}
	if err != nil {
		log.Printf("pipeline server: list runs: %v", err)
		return nil, status.Error(codes.Internal, err.Error())
	}
	resp := &pipelinev1.ListRunsResponse{}
	end := len(matched)
	if end > size {
		end = size
		resp.NextPageToken = matched[size-1].ID
	}
	for i := 0; i < end; i++ {
		run, err := s.runFromRow(ctx, sc, &matched[i])
		if err != nil {
			return nil, err
		}
		resp.Runs = append(resp.Runs, run)
	}
	return resp, nil
}

// CancelRun implements PipelineService.
func (s *PipelineServer) CancelRun(ctx context.Context, req *pipelinev1.CancelRunRequest) (*pipelinev1.CancelRunResponse, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	sc, err := serverutil.ScopeFromContext(ctx)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.GetRunId()) == "" {
		return nil, status.Error(codes.InvalidArgument, "run_id is required")
	}
	if err := s.Engine.CancelRun(ctx, sc, strings.TrimSpace(req.GetRunId())); err != nil {
		if errors.Is(err, store.ErrPipelineRunNotFound) {
			return nil, status.Error(codes.NotFound, "pipeline run not found")
		}
		log.Printf("pipeline server: cancel run %s: %v", req.GetRunId(), err)
		return nil, status.Error(codes.Internal, err.Error())
	}
	run, err := s.loadRun(ctx, sc, req.GetRunId())
	if err != nil {
		return nil, err
	}
	return &pipelinev1.CancelRunResponse{Run: run}, nil
}

// WatchRun implements PipelineService: a snapshot event, then an event for
// each change until the run is terminal or the client disconnects.
func (s *PipelineServer) WatchRun(req *pipelinev1.WatchRunRequest, stream pipelinev1.PipelineService_WatchRunServer) error {
	if err := s.ready(); err != nil {
		return err
	}
	ctx := stream.Context()
	sc, err := serverutil.ScopeFromContext(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(req.GetRunId()) == "" {
		return status.Error(codes.InvalidArgument, "run_id is required")
	}
	id := req.GetRunId()
	progress, stopProgress := s.Engine.WatchProgress(id)
	defer stopProgress()
	after := req.GetAfterSeq()
	for {
		sub := s.Engine.SubscribeEvents(id, after)
		again, err := s.watchEvents(ctx, sc, id, after > 0 && sub.OK, sub, &progress, stream)
		sub.Cancel()
		if err != nil || !again {
			return err
		}
		after = 0
	}
}

// watchEvents serves one bus subscription. It returns again=true when the
// subscriber lagged and must be re-subscribed after a fresh snapshot.
func (s *PipelineServer) watchEvents(ctx context.Context, sc serverutil.Scope, id string, replay bool, sub pipeline.EventSubscription,
	progress *<-chan pipeline.ProgressFrame, stream pipelinev1.PipelineService_WatchRunServer) (bool, error) {
	seen := map[string]pipelinev1.RunStatus{}
	last := pipelinev1.RunStatus_RUN_STATUS_RUNNING
	send := func(ev *pipelinev1.RunEvent) error {
		ev.AtUnixMs = time.Now().UnixMilli()
		return stream.Send(ev)
	}
	handle := func(ev pipeline.Event) error {
		switch ev.Kind {
		case pipeline.EventRun:
			if ev.Run == nil {
				return nil
			}
			last = runStatusToProto(ev.Run.Status)
			return send(&pipelinev1.RunEvent{RunId: id, RunStatus: last, Seq: ev.Seq})
		case pipeline.EventAttempt:
			if ev.Attempt == nil {
				return nil
			}
			pa, err := attemptToProto(ev.Attempt)
			if err != nil {
				return err
			}
			k := attemptKey(pa)
			if st, ok := seen[k]; ok && st == pa.GetStatus() && isTerminal(st) {
				return nil
			}
			seen[k] = pa.GetStatus()
			return send(&pipelinev1.RunEvent{RunId: id, RunStatus: last, Attempt: pa, Seq: ev.Seq})
		}
		return nil
	}
	if replay {
		for _, ev := range sub.Replay {
			if err := handle(ev); err != nil {
				return false, err
			}
			if isTerminal(last) {
				return false, nil
			}
		}
	} else {
		run, err := s.loadRun(ctx, sc, id)
		if err != nil {
			return false, err
		}
		if err := send(&pipelinev1.RunEvent{RunId: id, RunStatus: run.GetStatus(), Snapshot: run}); err != nil {
			return false, err
		}
		for _, a := range run.GetAttempts() {
			seen[attemptKey(a)] = a.GetStatus()
		}
		last = run.GetStatus()
		if isTerminal(last) {
			return false, nil
		}
	}
	events := sub.Events
	for {
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case f, ok := <-*progress:
			if !ok {
				*progress = nil
				continue
			}
			if err := send(&pipelinev1.RunEvent{
				RunId: f.RunID, RunStatus: last,
				FanOutProgress: &pipelinev1.FanOutProgress{Completed: int32(f.Completed), Total: int32(f.Total)},
			}); err != nil {
				return false, err
			}
		case ev, ok := <-events:
			if !ok {
				select {
				case <-sub.Lagged:
					return true, nil
				default:
				}
				// The run ended or the subscription was canceled.
				return false, nil
			}
			if err := handle(ev); err != nil {
				return false, err
			}
			if isTerminal(last) {
				return false, nil
			}
		}
	}
}

func attemptToProto(a *store.PipelineStepAttemptRow) (*pipelinev1.StepAttempt, error) {
	pa := &pipelinev1.StepAttempt{
		StepIndex: int32(a.StepIndex), StepName: a.StepName, Attempt: int32(a.Attempt),
		Status: runStatusToProto(a.Status), InputJson: a.InputJSON, OutputJson: a.OutputJSON,
		StartedAtUnixMs: a.CreatedAt.UnixMilli(), SessionId: a.SessionID,
	}
	if a.FinishedAt != nil {
		pa.FinishedAtUnixMs = a.FinishedAt.UnixMilli()
	}
	if a.Reasons != "" {
		if err := json.Unmarshal([]byte(a.Reasons), &pa.FailureReasons); err != nil {
			log.Printf("pipeline server: run %s: decode reasons: %v", a.RunID, err)
			return nil, status.Error(codes.Internal, "stored failure reasons are invalid")
		}
	}
	return pa, nil
}

func attemptKey(a *pipelinev1.StepAttempt) string {
	return fmt.Sprintf("%d/%d", a.GetStepIndex(), a.GetAttempt())
}

func isTerminal(st pipelinev1.RunStatus) bool {
	switch st {
	case pipelinev1.RunStatus_RUN_STATUS_SUCCEEDED, pipelinev1.RunStatus_RUN_STATUS_FAILED, pipelinev1.RunStatus_RUN_STATUS_CANCELED:
		return true
	}
	return false
}

func (s *PipelineServer) loadRun(ctx context.Context, sc serverutil.Scope, id string) (*pipelinev1.Run, error) {
	row, err := s.Repo.GetRun(ctx, sc, id)
	if err != nil {
		if errors.Is(err, store.ErrPipelineRunNotFound) {
			return nil, status.Error(codes.NotFound, "pipeline run not found")
		}
		log.Printf("pipeline server: get run %s: %v", id, err)
		return nil, status.Error(codes.Internal, err.Error())
	}
	return s.runFromRow(ctx, sc, row)
}

func (s *PipelineServer) runFromRow(ctx context.Context, sc serverutil.Scope, row *store.PipelineRunRow) (*pipelinev1.Run, error) {
	run := &pipelinev1.Run{
		RunId:           row.ID,
		Status:          runStatusToProto(row.Status),
		InputJson:       row.InputJSON,
		OutputJson:      row.OutputJSON,
		CurrentStep:     int32(row.CurrentStep),
		CreatedAtUnixMs: row.CreatedAt.UnixMilli(),
		UpdatedAtUnixMs: row.UpdatedAt.UnixMilli(),
		Definition:      &pipelinev1.PipelineDefinition{Name: row.PipelineName},
		Metadata:        pipeline.DecodeMetadata(row.ID, row.MetadataJSON),
	}
	if row.FailureReason != "" {
		run.FailureReasons = []string{row.FailureReason}
	}
	var def pipeline.Definition
	if err := json.Unmarshal([]byte(row.DefinitionJSON), &def); err != nil {
		log.Printf("pipeline server: run %s: decode definition: %v", row.ID, err)
		return nil, status.Error(codes.Internal, "stored pipeline definition is invalid")
	}
	for _, st := range def.Steps {
		ps := &pipelinev1.PipelineStep{
			Name: st.Name, Prompt: st.Prompt, AgentProfile: st.AgentProfile, Story: st.Story,
			InputSchemaJson: st.InputSchemaJSON, RetryLimit: int32(st.RetryLimit),
		}
		fillStepProto(ps, &st)
		run.Definition.Steps = append(run.Definition.Steps, ps)
	}
	atts, err := s.Repo.ListAttempts(ctx, sc, row.ID)
	if err != nil {
		log.Printf("pipeline server: list attempts %s: %v", row.ID, err)
		return nil, status.Error(codes.Internal, err.Error())
	}
	for i := range atts {
		a := &atts[i]
		pa := &pipelinev1.StepAttempt{
			StepIndex: int32(a.StepIndex), StepName: a.StepName, Attempt: int32(a.Attempt),
			Status: runStatusToProto(a.Status), InputJson: a.InputJSON, OutputJson: a.OutputJSON,
			StartedAtUnixMs: a.CreatedAt.UnixMilli(), SessionId: a.SessionID,
		}
		if a.FinishedAt != nil {
			pa.FinishedAtUnixMs = a.FinishedAt.UnixMilli()
		}
		if a.Reasons != "" {
			if err := json.Unmarshal([]byte(a.Reasons), &pa.FailureReasons); err != nil {
				log.Printf("pipeline server: run %s: decode reasons: %v", row.ID, err)
				return nil, status.Error(codes.Internal, "stored failure reasons are invalid")
			}
		}
		run.Attempts = append(run.Attempts, pa)
	}
	return run, nil
}

func runStatusToProto(s string) pipelinev1.RunStatus {
	switch s {
	case store.PipelineRunPending:
		return pipelinev1.RunStatus_RUN_STATUS_PENDING
	case store.PipelineRunRunning:
		return pipelinev1.RunStatus_RUN_STATUS_RUNNING
	case store.PipelineRunSucceeded:
		return pipelinev1.RunStatus_RUN_STATUS_SUCCEEDED
	case store.PipelineRunFailed, "interrupted":
		return pipelinev1.RunStatus_RUN_STATUS_FAILED
	case store.PipelineRunCanceled:
		return pipelinev1.RunStatus_RUN_STATUS_CANCELED
	}
	return pipelinev1.RunStatus_RUN_STATUS_UNSPECIFIED
}
