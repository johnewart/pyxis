package pipelineclient

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"

	pipelinev1 "github.com/johnewart/pyxis/gen/pipeline/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
)

type fakeServer struct {
	pipelinev1.UnimplementedPipelineServiceServer
	mu       sync.Mutex
	afterSeq []int64
}

func (f *fakeServer) WatchRun(req *pipelinev1.WatchRunRequest, s pipelinev1.PipelineService_WatchRunServer) error {
	f.mu.Lock()
	f.afterSeq = append(f.afterSeq, req.GetAfterSeq())
	n := len(f.afterSeq)
	f.mu.Unlock()
	run := pipelinev1.RunStatus_RUN_STATUS_RUNNING
	done := pipelinev1.RunStatus_RUN_STATUS_SUCCEEDED
	a1 := &pipelinev1.StepAttempt{StepName: "a", Attempt: 1, Status: done, OutputJson: `{"completed":2,"total":5}`}
	if n == 1 {
		if err := s.Send(&pipelinev1.RunEvent{RunId: "r", Seq: 1, RunStatus: run, Snapshot: &pipelinev1.Run{RunId: "r"}}); err != nil {
			return err
		}
		// intermediate then final for a1
		if err := s.Send(&pipelinev1.RunEvent{RunId: "r", Seq: 2, RunStatus: run, Attempt: &pipelinev1.StepAttempt{StepName: "a", Attempt: 1, Status: run}}); err != nil {
			return err
		}
		if err := s.Send(&pipelinev1.RunEvent{RunId: "r", Seq: 3, RunStatus: run, Attempt: a1}); err != nil {
			return err
		}
		return context.Canceled // drop the stream
	}
	// Reconnect: replay a1 (duplicate), then a failing attempt and the end.
	if err := s.Send(&pipelinev1.RunEvent{RunId: "r", Seq: 3, RunStatus: run, Attempt: a1}); err != nil {
		return err
	}
	if err := s.Send(&pipelinev1.RunEvent{RunId: "r", Seq: 4, RunStatus: run, FanOutProgress: &pipelinev1.FanOutProgress{Completed: 1, Total: 2}}); err != nil {
		return err
	}
	if err := s.Send(&pipelinev1.RunEvent{RunId: "r", Seq: 5, RunStatus: run, Attempt: &pipelinev1.StepAttempt{StepName: "b", Attempt: 1, Status: pipelinev1.RunStatus_RUN_STATUS_FAILED, FailureReasons: []string{"bad"}}}); err != nil {
		return err
	}
	return s.Send(&pipelinev1.RunEvent{RunId: "r", Seq: 6, RunStatus: pipelinev1.RunStatus_RUN_STATUS_FAILED})
}

func TestWatchReconnectsDeliversFinalOnce(t *testing.T) {
	lis := bufconn.Listen(1 << 20)
	srv := grpc.NewServer()
	fs := &fakeServer{}
	pipelinev1.RegisterPipelineServiceServer(srv, fs)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	conn, err := grpc.NewClient("passthrough:///x",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	c := New(conn)
	c.ReconnectDelay = time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ch, wait := c.Watch(ctx, "r")
	var finished, failed, progress, status int
	for ev := range ch {
		switch e := ev.(type) {
		case *ChildFinishedEvent:
			finished++
			var p pipelinev1.FanOutProgress
			if err := e.Decode(&p); err != nil || p.GetTotal() != 5 {
				t.Fatalf("decode: %v %v", err, &p)
			}
		case *StepFailedEvent:
			failed++
			if len(e.Reasons) != 1 || e.Reasons[0] != "bad" {
				t.Fatalf("reasons = %v", e.Reasons)
			}
		case *FanOutProgressEvent:
			progress++
		case *RunStatusEvent:
			status++
		}
	}
	if err := wait(); err != nil {
		t.Fatal(err)
	}
	if finished != 1 || failed != 1 || progress != 1 || status != 2 {
		t.Fatalf("finished=%d failed=%d progress=%d status=%d", finished, failed, progress, status)
	}
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if len(fs.afterSeq) != 2 || fs.afterSeq[0] != 0 || fs.afterSeq[1] != 3 {
		t.Fatalf("after_seq per connect = %v, want [0 3]", fs.afterSeq)
	}
}

type restartServer struct {
	pipelinev1.UnimplementedPipelineServiceServer
	mu sync.Mutex
	n  int
}

func (f *restartServer) WatchRun(_ *pipelinev1.WatchRunRequest, s pipelinev1.PipelineService_WatchRunServer) error {
	f.mu.Lock()
	f.n++
	n := f.n
	f.mu.Unlock()
	run := pipelinev1.RunStatus_RUN_STATUS_RUNNING
	if n == 1 {
		for seq := int64(1); seq <= 6; seq++ {
			if err := s.Send(&pipelinev1.RunEvent{RunId: "r", Seq: seq, RunStatus: run}); err != nil {
				return err
			}
		}
		return context.Canceled
	}
	// Engine restarted: snapshot at seq 0, then seq restarts at 1.
	if err := s.Send(&pipelinev1.RunEvent{RunId: "r", Seq: 0, RunStatus: run, Snapshot: &pipelinev1.Run{RunId: "r"}}); err != nil {
		return err
	}
	if err := s.Send(&pipelinev1.RunEvent{RunId: "r", Seq: 1, RunStatus: run, Attempt: &pipelinev1.StepAttempt{StepName: "a", Attempt: 1, Status: pipelinev1.RunStatus_RUN_STATUS_SUCCEEDED}}); err != nil {
		return err
	}
	return s.Send(&pipelinev1.RunEvent{RunId: "r", Seq: 2, RunStatus: pipelinev1.RunStatus_RUN_STATUS_SUCCEEDED})
}

func TestWatchSeqResetAfterSnapshot(t *testing.T) {
	lis := bufconn.Listen(1 << 20)
	srv := grpc.NewServer()
	pipelinev1.RegisterPipelineServiceServer(srv, &restartServer{})
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	conn, err := grpc.NewClient("passthrough:///x",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	c := New(conn)
	c.ReconnectDelay = time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ch, wait := c.Watch(ctx, "r")
	terminal := false
	for ev := range ch {
		if e, ok := ev.(*RunStatusEvent); ok && e.Status == pipelinev1.RunStatus_RUN_STATUS_SUCCEEDED {
			terminal = true
		}
	}
	if err := wait(); err != nil {
		t.Fatal(err)
	}
	if !terminal {
		t.Fatal("terminal status after snapshot seq reset was not delivered")
	}
}

func TestDecodeOutput(t *testing.T) {
	var p pipelinev1.FanOutProgress
	if err := DecodeOutput(`{"completed":3,"total":7}`, &p); err != nil {
		t.Fatal(err)
	}
	if p.GetCompleted() != 3 || p.GetTotal() != 7 {
		t.Fatalf("got %v", &p)
	}
	if err := DecodeOutput(`not json`, &p); err == nil {
		t.Fatal("want error")
	}
}
