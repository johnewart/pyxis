package server_test

import (
	"context"
	"net"
	"path/filepath"
	"testing"
	"time"

	pipelinev1 "github.com/johnewart/pyxis/gen/pipeline/v1"
	"github.com/johnewart/pyxis/internal/pipeline"
	"github.com/johnewart/pyxis/internal/pipeline/runner"
	"github.com/johnewart/pyxis/internal/server"
	"github.com/johnewart/pyxis/llmdhost"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// The real server satisfies the pipeline runner's LLM interface.
var _ runner.LLM = (*server.LlmServer)(nil)

// blockingRunner returns immediately for "fast" steps and blocks until its
// context ends for "slow" steps.
type blockingRunner struct{ started chan string }

func (r *blockingRunner) RunStep(ctx context.Context, req pipeline.StepRequest) (pipeline.StepResult, error) {
	if req.StepName == "slow" {
		select {
		case r.started <- req.RunID:
		default:
		}
		<-ctx.Done()
		return pipeline.StepResult{}, ctx.Err()
	}
	return pipeline.StepResult{OutputJSON: `{"ok":true}`}, nil
}

func TestPipelineService_RegisteredAndServesRuns(t *testing.T) {
	dir := t.TempDir()
	runner := &blockingRunner{started: make(chan string, 4)}
	h, err := llmdhost.New(llmdhost.Config{
		DatabaseDSN:         filepath.Join(dir, "llmd.sqlite"),
		KnowledgeSQLitePath: filepath.Join(dir, "llmd-knowledge.sqlite"),
		RuntimeIdleEvict:    -1,
		PipelineRunner:      runner,
	})
	if err != nil {
		t.Fatalf("llmdhost.New: %v", err)
	}
	defer h.Close()

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := grpc.NewServer()
	h.Register(srv)
	go func() { _ = srv.Serve(lis) }()
	defer srv.Stop()

	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	c := pipelinev1.NewPipelineServiceClient(conn)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ctx = metadata.AppendToOutgoingContext(ctx, "llmd-tenant-id", "t1", "llmd-scope-id", "s1")

	// Bad input and missing scope map to gRPC status codes.
	if _, err := c.StartRun(ctx, &pipelinev1.StartRunRequest{Definition: &pipelinev1.PipelineDefinition{Name: "empty"}}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("empty definition: code = %v, want InvalidArgument", status.Code(err))
	}
	if _, err := c.GetRun(context.Background(), &pipelinev1.GetRunRequest{RunId: "x"}); err == nil {
		t.Fatal("GetRun without scope metadata succeeded")
	}
	if _, err := c.GetRun(ctx, &pipelinev1.GetRunRequest{RunId: "missing"}); status.Code(err) != codes.NotFound {
		t.Fatalf("missing run: code = %v, want NotFound", status.Code(err))
	}

	// A run that finishes.
	start, err := c.StartRun(ctx, &pipelinev1.StartRunRequest{
		Definition: &pipelinev1.PipelineDefinition{Name: "p", Steps: []*pipelinev1.PipelineStep{{Name: "fast", Prompt: "go"}}},
		InputJson:  `{}`,
	})
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	id := start.GetRun().GetRunId()
	deadline := time.Now().Add(10 * time.Second)
	for {
		got, err := c.GetRun(ctx, &pipelinev1.GetRunRequest{RunId: id})
		if err != nil {
			t.Fatalf("GetRun: %v", err)
		}
		if got.GetRun().GetStatus() == pipelinev1.RunStatus_RUN_STATUS_SUCCEEDED {
			if got.GetRun().GetOutputJson() != `{"ok":true}` {
				t.Fatalf("output = %q", got.GetRun().GetOutputJson())
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("run did not succeed, status %v", got.GetRun().GetStatus())
		}
		time.Sleep(20 * time.Millisecond)
	}

	// A run that is canceled in flight.
	slow, err := c.StartRun(ctx, &pipelinev1.StartRunRequest{
		Definition: &pipelinev1.PipelineDefinition{Name: "p", Steps: []*pipelinev1.PipelineStep{{Name: "slow", Prompt: "wait"}}},
	})
	if err != nil {
		t.Fatalf("StartRun slow: %v", err)
	}
	select {
	case <-runner.started:
	case <-time.After(10 * time.Second):
		t.Fatal("slow step never started")
	}
	canceled, err := c.CancelRun(ctx, &pipelinev1.CancelRunRequest{RunId: slow.GetRun().GetRunId()})
	if err != nil {
		t.Fatalf("CancelRun: %v", err)
	}
	if canceled.GetRun().GetStatus() != pipelinev1.RunStatus_RUN_STATUS_CANCELED {
		t.Fatalf("status after cancel = %v", canceled.GetRun().GetStatus())
	}
	list, err := c.ListRuns(ctx, &pipelinev1.ListRunsRequest{})
	if err != nil || len(list.GetRuns()) != 2 {
		t.Fatalf("ListRuns: %v, %d runs", err, len(list.GetRuns()))
	}
}

func TestStartRunMetadataReturnedByGetRun(t *testing.T) {
	dir := t.TempDir()
	h, err := llmdhost.New(llmdhost.Config{
		DatabaseDSN:         filepath.Join(dir, "llmd.sqlite"),
		KnowledgeSQLitePath: filepath.Join(dir, "llmd-knowledge.sqlite"),
		RuntimeIdleEvict:    -1,
		PipelineRunner:      &blockingRunner{started: make(chan string, 4)},
	})
	if err != nil {
		t.Fatalf("llmdhost.New: %v", err)
	}
	defer h.Close()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := grpc.NewServer()
	h.Register(srv)
	go func() { _ = srv.Serve(lis) }()
	defer srv.Stop()
	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	c := pipelinev1.NewPipelineServiceClient(conn)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ctx = metadata.AppendToOutgoingContext(ctx, "llmd-tenant-id", "t1", "llmd-scope-id", "s1")

	start, err := c.StartRun(ctx, &pipelinev1.StartRunRequest{
		Definition: &pipelinev1.PipelineDefinition{Name: "p", Steps: []*pipelinev1.PipelineStep{{Name: "fast", Prompt: "go"}}},
		Metadata:   map[string]string{"checkout": "c1"},
	})
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	if got := start.GetRun().GetMetadata()["checkout"]; got != "c1" {
		t.Fatalf("StartRun run metadata = %v", start.GetRun().GetMetadata())
	}
	got, err := c.GetRun(ctx, &pipelinev1.GetRunRequest{RunId: start.GetRun().GetRunId()})
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if m := got.GetRun().GetMetadata(); len(m) != 1 || m["checkout"] != "c1" {
		t.Fatalf("GetRun metadata = %v", m)
	}
}
