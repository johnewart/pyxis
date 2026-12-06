package llmdhost

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	knowledgev1 "github.com/johnewart/pyxis/gen/knowledge/v1"
	pipelinev1 "github.com/johnewart/pyxis/gen/pipeline/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func TestHostClientConnReachesTwoServices(t *testing.T) {
	dir := t.TempDir()
	h, err := New(Config{
		DatabaseDSN:         filepath.Join(dir, "llmd.sqlite"),
		KnowledgeSQLitePath: filepath.Join(dir, "knowledge.sqlite"),
		RuntimeIdleEvict:    -1,
		PipelineRunner:      noopRunner{},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	conn, err := h.ClientConn()
	if err != nil {
		t.Fatal(err)
	}
	conn2, _ := h.ClientConn()
	if conn != conn2 {
		t.Fatal("ClientConn is not shared")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// Same scope metadata as any other caller: without it the call is refused.
	if _, err := pipelinev1.NewPipelineServiceClient(conn).ListRuns(ctx, &pipelinev1.ListRunsRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("unscoped ListRuns = %v, want Unauthenticated", err)
	}
	ctx = metadata.AppendToOutgoingContext(ctx, "llmd-tenant-id", "t1")
	if _, err := pipelinev1.NewPipelineServiceClient(conn).ListRuns(ctx, &pipelinev1.ListRunsRequest{}); err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	// Any answer but Unimplemented/Unavailable proves the service is reachable.
	_, err = knowledgev1.NewKnowledgeServiceClient(conn).CountDocuments(ctx, &knowledgev1.CountDocumentsRequest{})
	if c := status.Code(err); c == codes.Unimplemented || c == codes.Unavailable {
		t.Fatalf("CountDocuments: %v", err)
	}
}
