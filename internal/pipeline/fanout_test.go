package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/johnewart/pyxis/internal/store"
)

func fanOutDef(maxParallel int) Definition {
	return Definition{Steps: []Step{{
		Name: "fan", Kind: StepKindFanOut,
		FanOut: &FanOut{ListField: "items", MaxParallel: maxParallel, Child: &Step{Name: "child", Prompt: "do", RetryLimit: 1}},
	}}}
}

func itemsInput(n int) string {
	xs := make([]int, n)
	for i := range xs {
		xs[i] = i
	}
	b, _ := json.Marshal(map[string]any{"items": xs})
	return string(b)
}

func runFanOutTest(t *testing.T, fr *fakeRunner, opts Options, def Definition, input string) (*Engine, *store.PipelineRunRepo, *store.PipelineRunRow) {
	t.Helper()
	repo := newRepo(t)
	e := New(repo, fr, opts)
	if err := e.StartRun(context.Background(), testScope, "r1", "p", def, input); err != nil {
		t.Fatal(err)
	}
	waitRun(t, e, "r1")
	row, err := repo.GetRun(context.Background(), testScope, "r1")
	if err != nil {
		t.Fatal(err)
	}
	return e, repo, row
}

func TestFanOutRespectsParallelCapAndCollectsInOrder(t *testing.T) {
	const n, cap = 12, 3
	var inflight, peak atomic.Int32
	fr := &fakeRunner{fn: func(_ context.Context, req StepRequest) (StepResult, error) {
		cur := inflight.Add(1)
		defer inflight.Add(-1)
		for {
			p := peak.Load()
			if cur <= p || peak.CompareAndSwap(p, cur) {
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
		return StepResult{OutputJSON: fmt.Sprintf(`{"v":%s}`, req.InputJSON)}, nil
	}}
	_, _, row := runFanOutTest(t, fr, Options{}, fanOutDef(cap), itemsInput(n))
	if row.Status != store.PipelineRunSucceeded {
		t.Fatalf("run = %s %s", row.Status, row.FailureReason)
	}
	if p := peak.Load(); p > cap || p < 2 {
		t.Fatalf("peak in flight = %d, want 2..%d", p, cap)
	}
	var res FanOutResult
	if err := json.Unmarshal([]byte(row.OutputJSON), &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != n || res.Total != n || res.Failed != 0 {
		t.Fatalf("result = %+v", res)
	}
	for i, it := range res.Items {
		if it.Index != i || it.Status != "succeeded" || string(it.Output) != fmt.Sprintf(`{"v":%d}`, i) {
			t.Fatalf("item %d = %+v", i, it)
		}
	}
}

func TestFanOutRunLevelSessionLimit(t *testing.T) {
	var inflight, peak atomic.Int32
	fr := &fakeRunner{fn: func(_ context.Context, req StepRequest) (StepResult, error) {
		cur := inflight.Add(1)
		defer inflight.Add(-1)
		for {
			p := peak.Load()
			if cur <= p || peak.CompareAndSwap(p, cur) {
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
		return StepResult{OutputJSON: `{}`}, nil
	}}
	_, _, row := runFanOutTest(t, fr, Options{MaxParallelSessions: 2}, fanOutDef(10), itemsInput(8))
	if row.Status != store.PipelineRunSucceeded {
		t.Fatalf("run = %s %s", row.Status, row.FailureReason)
	}
	if p := peak.Load(); p > 2 {
		t.Fatalf("peak in flight = %d, want <= 2", p)
	}
}

func TestFanOutRecordsFailedChild(t *testing.T) {
	fr := &fakeRunner{fn: func(_ context.Context, req StepRequest) (StepResult, error) {
		if req.InputJSON == "1" {
			return StepResult{Reasons: []string{"bad item"}}, nil
		}
		return StepResult{OutputJSON: `{"ok":true}`}, nil
	}}
	_, repo, row := runFanOutTest(t, fr, Options{}, fanOutDef(2), itemsInput(3))
	var res FanOutResult
	if err := json.Unmarshal([]byte(row.OutputJSON), &res); err != nil {
		t.Fatalf("output %q: %v", row.OutputJSON, err)
	}
	if len(res.Items) != 3 || res.Failed != 1 {
		t.Fatalf("result = %+v", res)
	}
	if res.Items[1].Status != "failed" || len(res.Items[1].Reasons) != 1 || res.Items[1].Reasons[0] != "bad item" {
		t.Fatalf("item 1 = %+v", res.Items[1])
	}
	if res.Items[0].Status != "succeeded" || res.Items[2].Status != "succeeded" {
		t.Fatalf("other items = %+v", res.Items)
	}
	atts, err := repo.ListAttempts(context.Background(), testScope, "r1")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, a := range atts {
		if a.StepIndex == ChildStepIndex(0, 1) {
			found = true
			if a.Status != "failed" || a.Reasons == "" || a.StepName != "fan[1]" {
				t.Fatalf("child step run = %+v", a)
			}
		}
	}
	if !found {
		t.Fatalf("no step run stored for failed child: %+v", atts)
	}
}

func TestWatchReportsFanOutProgress(t *testing.T) {
	gate := make(chan struct{})
	fr := &fakeRunner{fn: func(_ context.Context, req StepRequest) (StepResult, error) {
		<-gate
		return StepResult{OutputJSON: `{}`}, nil
	}}
	repo := newRepo(t)
	e := New(repo, fr, Options{})
	if err := e.StartRun(context.Background(), testScope, "r1", "p", fanOutDef(1), itemsInput(3)); err != nil {
		t.Fatal(err)
	}
	ch, cancel := e.WatchProgress("r1")
	defer cancel()
	close(gate)
	var frames []ProgressFrame
	timeout := time.After(10 * time.Second)
loop:
	for {
		select {
		case f, ok := <-ch:
			if !ok {
				break loop
			}
			frames = append(frames, f)
		case <-timeout:
			t.Fatal("timed out waiting for progress frames")
		}
	}
	waitRun(t, e, "r1")
	if len(frames) == 0 {
		t.Fatal("no progress frames")
	}
	prev := -1
	for _, f := range frames {
		if f.Total != 3 || f.Completed < prev || f.Completed > 3 {
			t.Fatalf("bad frame %+v in %+v", f, frames)
		}
		prev = f.Completed
	}
	if last := frames[len(frames)-1]; last.Completed != 3 {
		t.Fatalf("last frame = %+v, want 3 of 3", last)
	}
}
