package server

import (
	"context"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/serverutil"
	"github.com/johnewart/pyxis/internal/toolsurface"
	"github.com/johnewart/pyxis/llmdlog"
)

// ToolRecordWriter is the part of store.ToolRecordRepo the chat loop writes
// through.
type ToolRecordWriter interface {
	PutToolSet(ctx context.Context, sc serverutil.Scope, defs []*llmv1.ToolDefinition) (string, error)
	PutCallRecord(ctx context.Context, sc serverutil.Scope, sessionID string, turnSeq int64, registeredHash, offeredHash string) error
}

// recordToolSets saves one round's registered and offered sets under turnSeq.
// The write is an upsert per (session, turn_seq). A failure is logged and
// counted, never returned: it must not end the model call or the turn.
func (s *LlmServer) recordToolSets(ctx context.Context, sc serverutil.Scope, sessionID string, turnSeq int64, registered, offered toolsurface.ToolSet) {
	if s == nil || s.ToolRecords == nil || sessionID == "" || turnSeq <= 0 {
		return
	}
	fail := func(err error) {
		s.ToolRecordMetrics.Failed()
		llmdlog.Stdout("server", llmdlog.LevelWarn, "ChatStream: tool set record failed: session=%q turn_seq=%d err=%v", sessionID, turnSeq, err)
	}
	regHash, err := s.ToolRecords.PutToolSet(ctx, sc, registered.Definitions())
	if err != nil {
		fail(err)
		return
	}
	offHash, err := s.ToolRecords.PutToolSet(ctx, sc, offered.Definitions())
	if err != nil {
		fail(err)
		return
	}
	if err := s.ToolRecords.PutCallRecord(ctx, sc, sessionID, turnSeq, regHash, offHash); err != nil {
		fail(err)
		return
	}
	s.ToolRecordMetrics.Written()
}
