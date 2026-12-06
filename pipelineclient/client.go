// Package pipelineclient is a Go client for PipelineService over an existing
// gRPC connection (typically Host.ClientConn). Watch reconnects with after_seq
// and yields typed events, delivering each attempt's final status once.
package pipelineclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	pipelinev1 "github.com/johnewart/pyxis/gen/pipeline/v1"
	"github.com/johnewart/pyxis/resultspec"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// Client wraps the generated PipelineService client.
type Client struct {
	rpc pipelinev1.PipelineServiceClient
	// ReconnectDelay is the pause before re-opening a dropped watch stream.
	ReconnectDelay time.Duration
	// MaxReconnects bounds consecutive failed reconnects; 0 means 10.
	MaxReconnects int
}

// New returns a Client on conn.
func New(conn grpc.ClientConnInterface) *Client {
	return &Client{rpc: pipelinev1.NewPipelineServiceClient(conn), ReconnectDelay: 100 * time.Millisecond}
}

// Start starts a run.
func (c *Client) Start(ctx context.Context, def *pipelinev1.PipelineDefinition, inputJSON string) (*pipelinev1.Run, error) {
	resp, err := c.rpc.StartRun(ctx, &pipelinev1.StartRunRequest{Definition: def, InputJson: inputJSON})
	if err != nil {
		return nil, fmt.Errorf("pipelineclient: start: %w", err)
	}
	return resp.GetRun(), nil
}

// Get returns one run.
func (c *Client) Get(ctx context.Context, runID string) (*pipelinev1.Run, error) {
	resp, err := c.rpc.GetRun(ctx, &pipelinev1.GetRunRequest{RunId: runID})
	if err != nil {
		return nil, fmt.Errorf("pipelineclient: get: %w", err)
	}
	return resp.GetRun(), nil
}

// Cancel cancels a run.
func (c *Client) Cancel(ctx context.Context, runID, reason string) (*pipelinev1.Run, error) {
	resp, err := c.rpc.CancelRun(ctx, &pipelinev1.CancelRunRequest{RunId: runID, Reason: reason})
	if err != nil {
		return nil, fmt.Errorf("pipelineclient: cancel: %w", err)
	}
	return resp.GetRun(), nil
}

// Event is one typed watch event: *RunStatusEvent, *FanOutProgressEvent,
// *ChildFinishedEvent or *StepFailedEvent.
type Event interface{ eventSeq() int64 }

// RunStatusEvent reports the run's status. Snapshot is set on a snapshot.
type RunStatusEvent struct {
	Seq      int64
	RunID    string
	Status   pipelinev1.RunStatus
	Snapshot *pipelinev1.Run
}

// FanOutProgressEvent reports fan-out progress.
type FanOutProgressEvent struct {
	Seq              int64
	RunID            string
	Completed, Total int32
}

// ChildFinishedEvent reports a succeeded attempt (a step or fan-out child)
// with its output.
type ChildFinishedEvent struct {
	Seq        int64
	RunID      string
	Attempt    *pipelinev1.StepAttempt
	OutputJSON string
}

// StepFailedEvent reports a failed or canceled attempt with its reasons.
type StepFailedEvent struct {
	Seq     int64
	RunID   string
	Attempt *pipelinev1.StepAttempt
	Reasons []string
}

func (e *RunStatusEvent) eventSeq() int64      { return e.Seq }
func (e *FanOutProgressEvent) eventSeq() int64 { return e.Seq }
func (e *ChildFinishedEvent) eventSeq() int64  { return e.Seq }
func (e *StepFailedEvent) eventSeq() int64     { return e.Seq }

// DecodeOutput decodes a child's output_json into out using resultspec.
func DecodeOutput(outputJSON string, out proto.Message) error {
	return resultspec.DecodeResult(&llmv1.TurnResult{Outcome: &llmv1.TurnResult_Json{Json: outputJSON}}, out)
}

// Decode decodes the finished child's output into out.
func (e *ChildFinishedEvent) Decode(out proto.Message) error { return DecodeOutput(e.OutputJSON, out) }

func isFinal(s pipelinev1.RunStatus) bool {
	return s == pipelinev1.RunStatus_RUN_STATUS_SUCCEEDED || s == pipelinev1.RunStatus_RUN_STATUS_FAILED ||
		s == pipelinev1.RunStatus_RUN_STATUS_CANCELED
}

func attemptKey(a *pipelinev1.StepAttempt) string {
	return fmt.Sprintf("%d|%s|%d|%s", a.GetStepIndex(), a.GetStepName(), a.GetAttempt(), a.GetInputJson())
}

// Watch streams typed events for a run until it reaches a terminal status, ctx
// ends or reconnecting fails. The channel is closed at the end; call the
// returned func afterwards for the error (nil on a terminal status).
// A dropped stream is re-opened with after_seq; each attempt's final status is
// delivered once and intermediate attempt states are not.
func (c *Client) Watch(ctx context.Context, runID string) (<-chan Event, func() error) {
	out := make(chan Event, 16)
	var werr error
	go func() {
		defer close(out)
		werr = c.watch(ctx, runID, out)
	}()
	return out, func() error { return werr }
}

func (c *Client) watch(ctx context.Context, runID string, out chan<- Event) error {
	maxFail := c.MaxReconnects
	if maxFail <= 0 {
		maxFail = 10
	}
	var lastSeq int64
	delivered := map[string]bool{}
	fails := 0
	send := func(e Event) bool {
		select {
		case out <- e:
			return true
		case <-ctx.Done():
			return false
		}
	}
	for {
		stream, err := c.rpc.WatchRun(ctx, &pipelinev1.WatchRunRequest{RunId: runID, AfterSeq: lastSeq})
		if err == nil {
			var terminal bool
			terminal, err = c.drain(ctx, stream, &lastSeq, delivered, send, &fails)
			if terminal {
				return nil
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		if st, ok := status.FromError(err); ok && (st.Code() == codes.NotFound || st.Code() == codes.InvalidArgument || st.Code() == codes.PermissionDenied) {
			return fmt.Errorf("pipelineclient: watch: %w", err)
		}
		fails++
		slog.Warn("pipelineclient: watch stream dropped; reconnecting", "run_id", runID, "after_seq", lastSeq, "err", err)
		if fails > maxFail {
			return fmt.Errorf("pipelineclient: watch: giving up after %d reconnects: %w", fails-1, err)
		}
		select {
		case <-time.After(c.ReconnectDelay):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (c *Client) drain(ctx context.Context, stream pipelinev1.PipelineService_WatchRunClient, lastSeq *int64,
	delivered map[string]bool, send func(Event) bool, fails *int) (bool, error) {
	for {
		ev, err := stream.Recv()
		if err != nil {
			return false, err
		}
		*fails = 0
		if ev.GetSeq() > 0 && ev.GetSeq() <= *lastSeq && ev.GetSnapshot() == nil {
			continue
		}
		if ev.GetSnapshot() != nil {
			// A snapshot may start a new bus epoch (engine restart), so
			// numbering restarts from the snapshot's seq. Attempt finals are
			// deduplicated by the delivered map, not by seq.
			*lastSeq = ev.GetSeq()
		} else if ev.GetSeq() > *lastSeq {
			*lastSeq = ev.GetSeq()
		}
		rid := ev.GetRunId()
		if snap := ev.GetSnapshot(); snap != nil {
			for _, a := range snap.GetAttempts() {
				if !c.emitAttempt(rid, ev.GetSeq(), a, delivered, send) {
					return false, ctx.Err()
				}
			}
			if !send(&RunStatusEvent{Seq: ev.GetSeq(), RunID: rid, Status: ev.GetRunStatus(), Snapshot: snap}) {
				return false, ctx.Err()
			}
		} else if a := ev.GetAttempt(); a != nil {
			if !c.emitAttempt(rid, ev.GetSeq(), a, delivered, send) {
				return false, ctx.Err()
			}
		} else if fp := ev.GetFanOutProgress(); fp != nil {
			if !send(&FanOutProgressEvent{Seq: ev.GetSeq(), RunID: rid, Completed: fp.GetCompleted(), Total: fp.GetTotal()}) {
				return false, ctx.Err()
			}
		} else if !send(&RunStatusEvent{Seq: ev.GetSeq(), RunID: rid, Status: ev.GetRunStatus()}) {
			return false, ctx.Err()
		}
		if isFinal(ev.GetRunStatus()) {
			return true, nil
		}
	}
}

// emitAttempt sends the attempt's final status once; returns false when ctx ended.
func (c *Client) emitAttempt(runID string, seq int64, a *pipelinev1.StepAttempt, delivered map[string]bool, send func(Event) bool) bool {
	if !isFinal(a.GetStatus()) {
		return true
	}
	k := attemptKey(a)
	if delivered[k] {
		return true
	}
	delivered[k] = true
	if a.GetStatus() == pipelinev1.RunStatus_RUN_STATUS_SUCCEEDED {
		return send(&ChildFinishedEvent{Seq: seq, RunID: runID, Attempt: a, OutputJSON: a.GetOutputJson()})
	}
	return send(&StepFailedEvent{Seq: seq, RunID: runID, Attempt: a, Reasons: a.GetFailureReasons()})
}
