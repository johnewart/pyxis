package pipeline

import (
	"context"
	"fmt"
	"sync"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
)

// Hook is a transport-neutral extension point. It takes and returns only proto
// messages, so an in-process implementation and a future gRPC hook stream are
// interchangeable. A returned error (including a disconnect) fails the attempt.
type Hook interface {
	Call(ctx context.Context, req *llmv1.HookRequest) (*llmv1.HookVerdict, error)
}

// HookFunc adapts a function to Hook.
type HookFunc func(ctx context.Context, req *llmv1.HookRequest) (*llmv1.HookVerdict, error)

// Call calls f.
func (f HookFunc) Call(ctx context.Context, req *llmv1.HookRequest) (*llmv1.HookVerdict, error) {
	return f(ctx, req)
}

type hookKey struct {
	kind llmv1.HookKind
	name string
}

// Registry resolves hooks by kind and name. It is safe for concurrent use.
type Registry struct {
	mu    sync.RWMutex
	hooks map[hookKey]Hook
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{hooks: map[hookKey]Hook{}}
}

// Register adds or replaces the hook for kind and name.
func (r *Registry) Register(kind llmv1.HookKind, name string, h Hook) error {
	if h == nil || name == "" {
		return fmt.Errorf("register hook: name and hook are required")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hooks[hookKey{kind, name}] = h
	return nil
}

// Unregister removes a hook.
func (r *Registry) Unregister(kind llmv1.HookKind, name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.hooks, hookKey{kind, name})
}

// Lookup returns the hook for kind and name.
func (r *Registry) Lookup(kind llmv1.HookKind, name string) (Hook, bool) {
	if r == nil {
		return nil, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	h, ok := r.hooks[hookKey{kind, name}]
	return h, ok
}
