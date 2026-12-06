package roundhook

import (
	"testing"
	"time"
)

func TestNotExecutedExpiresOldRecords(t *testing.T) {
	neMu.Lock()
	notExecEv = map[string][]NotExecuted{
		"old-sess": {{Name: "a", At: time.Now().Add(-2 * notExecutedTTL)}},
		"new-sess": {{Name: "b", At: time.Now().Add(-time.Minute)}},
	}
	neMu.Unlock()

	// Recording under another key prunes the expired record.
	RecordNotExecuted(NotExecuted{Name: "c"}, "other")
	neMu.Lock()
	_, oldLeft := notExecEv["old-sess"]
	_, newLeft := notExecEv["new-sess"]
	neMu.Unlock()
	if oldLeft {
		t.Fatal("record older than the TTL was kept")
	}
	if !newLeft {
		t.Fatal("recent record was dropped")
	}
	if got := TakeNotExecuted("new-sess"); len(got) != 1 || got[0].Name != "b" {
		t.Fatalf("recent record not returned: %+v", got)
	}

	neMu.Lock()
	notExecEv["stale"] = []NotExecuted{{Name: "x", At: time.Now().Add(-2 * notExecutedTTL)}}
	neMu.Unlock()
	if got := TakeNotExecuted("stale"); len(got) != 0 {
		t.Fatalf("expired record returned: %+v", got)
	}
	ClearNotExecuted("other")
	if got := TakeNotExecuted("other"); len(got) != 0 {
		t.Fatalf("cleared record returned: %+v", got)
	}
}
