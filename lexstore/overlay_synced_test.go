package lexstore

import (
	"context"
	"testing"
)

// A completed sync's fingerprint is kept with the overlay (and so survives a
// restart); declaring the overlay again, as the next sync does when it
// starts, clears it. Marking an undeclared partition is refused.
func TestMarkOverlaySyncedIsKeptUntilTheNextDeclare(t *testing.T) {
	s := openT(t, Options{})
	ctx := context.Background()
	if err := s.MarkOverlaySynced(ctx, "sp", "", "nope", "fp"); err == nil {
		t.Fatal("marked an undeclared overlay")
	}
	if err := s.DeclareOverlay(ctx, "sp", "src", OverlayRecord{PartitionID: "p1", BaseCommit: "b", TargetCommit: "h"}); err != nil {
		t.Fatal(err)
	}
	if rec, err := s.ReadOverlay(ctx, "sp", "src", "p1"); err != nil || rec == nil || rec.SyncedFingerprint != "" {
		t.Fatalf("before a sync: %+v %v", rec, err)
	}
	if err := s.MarkOverlaySynced(ctx, "sp", "src", "p1", "fp-1"); err != nil {
		t.Fatal(err)
	}
	rec, err := s.ReadOverlay(ctx, "sp", "src", "p1")
	if err != nil || rec == nil || rec.SyncedFingerprint != "fp-1" || rec.BaseCommit != "b" || rec.TargetCommit != "h" {
		t.Fatalf("after a sync: %+v %v", rec, err)
	}
	if err := s.DeclareOverlay(ctx, "sp", "src", OverlayRecord{PartitionID: "p1", BaseCommit: "b", TargetCommit: "h2"}); err != nil {
		t.Fatal(err)
	}
	if rec, _ := s.ReadOverlay(ctx, "sp", "src", "p1"); rec == nil || rec.SyncedFingerprint != "" {
		t.Fatalf("a new sync started but the old fingerprint stayed: %+v", rec)
	}
}
