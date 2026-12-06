package roundhook

import (
	"strings"
	"sync"
	"time"
)

// NotExecuted is one tool call answered "Not executed" when a CLI turn ended.
type NotExecuted struct {
	Name   string
	CallID string
	Reason string
	At     time.Time // set by RecordNotExecuted
}

// notExecutedTTL bounds how long a record is kept for a session that never
// resumes. Expired records are dropped whenever one is recorded or taken.
const notExecutedTTL = time.Hour

var (
	neMu      sync.Mutex
	notExecEv = map[string][]NotExecuted{}
)

// pruneLocked drops expired records. The caller holds neMu.
func pruneLocked(now time.Time) {
	for k, list := range notExecEv {
		keep := list[:0]
		for _, n := range list {
			if now.Sub(n.At) < notExecutedTTL {
				keep = append(keep, n)
			}
		}
		if len(keep) == 0 {
			delete(notExecEv, k)
		} else {
			notExecEv[k] = keep
		}
	}
}

// RecordNotExecuted stores a refused call under the first non-empty key.
func RecordNotExecuted(n NotExecuted, keys ...string) {
	now := time.Now()
	n.At = now
	for _, k := range keys {
		if k = strings.TrimSpace(k); k != "" {
			neMu.Lock()
			pruneLocked(now)
			notExecEv[k] = append(notExecEv[k], n)
			neMu.Unlock()
			return
		}
	}
}

// ClearNotExecuted drops the records stored under any key; call it when a
// session is destroyed or evicted.
func ClearNotExecuted(keys ...string) {
	neMu.Lock()
	defer neMu.Unlock()
	for _, k := range keys {
		delete(notExecEv, strings.TrimSpace(k))
	}
}

// TakeNotExecuted returns the records stored under any key and clears them,
// so a second call returns nothing.
func TakeNotExecuted(keys ...string) []NotExecuted {
	neMu.Lock()
	defer neMu.Unlock()
	pruneLocked(time.Now())
	var out []NotExecuted
	for _, k := range keys {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		out = append(out, notExecEv[k]...)
		delete(notExecEv, k)
	}
	return out
}
