package toolregistry

import (
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/toolschema"
	"google.golang.org/protobuf/proto"
)

// Registry stores ToolDefinition values keyed by name for use on LLM requests.
type Registry struct {
	mu     sync.RWMutex
	byName map[string]*llmv1.ToolDefinition
	owners map[string]string
}

func New() *Registry {
	return &Registry{byName: make(map[string]*llmv1.ToolDefinition), owners: make(map[string]string)}
}

// RegisterBuiltin registers a tool the server needs in order to operate. The
// tool is always protected and records owner.
func (r *Registry) RegisterBuiltin(t *llmv1.ToolDefinition, owner string) error {
	if t == nil {
		return fmt.Errorf("tool is nil")
	}
	cp := proto.Clone(t).(*llmv1.ToolDefinition)
	cp.Protected = true
	if strings.TrimSpace(owner) == "" {
		owner = "builtin"
	}
	return r.register(cp, owner)
}

// Owner returns the recorded owner of a tool.
func (r *Registry) Owner(name string) (string, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	o, ok := r.owners[strings.TrimSpace(name)]
	return o, ok
}

// Register adds a tool, or replaces an existing tool of the same name when
// that tool is not protected. A tool may set Protected to declare itself
// non-replaceable.
func (r *Registry) Register(t *llmv1.ToolDefinition) error {
	return r.register(t, "")
}

func (r *Registry) register(t *llmv1.ToolDefinition, owner string) error {
	if t == nil {
		return fmt.Errorf("tool is nil")
	}
	name := strings.TrimSpace(t.GetName())
	if name == "" {
		return fmt.Errorf("tool name is required")
	}
	// Checks parameters_schema_json is a JSON object schema; a bad one is refused.
	cp, err := toolschema.Resolve(t)
	if err != nil {
		return fmt.Errorf("tool %q: %w", name, err)
	}
	cp.Name = name
	if owner == "" {
		owner = "late-binding"
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.byName == nil {
		r.byName = make(map[string]*llmv1.ToolDefinition)
	}
	if r.owners == nil {
		r.owners = make(map[string]string)
	}
	if old, ok := r.byName[name]; ok && old != nil {
		if old.GetProtected() {
			return fmt.Errorf("tool %q is protected and owned by %q; it cannot be replaced", name, r.owners[name])
		}
		slog.Info("toolregistry: replacing tool", "tool", name, "previous_owner", r.owners[name], "owner", owner)
	}
	r.byName[name] = cp
	r.owners[name] = owner
	return nil
}

// Unregister removes a tool by name. It returns false if the tool was not present.
func (r *Registry) Unregister(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.byName == nil {
		return false
	}
	if _, ok := r.byName[name]; !ok {
		return false
	}
	delete(r.byName, name)
	delete(r.owners, name)
	return true
}

// Get returns a clone of the registered tool definition for name, if present.
// The returned value is independent of the registry (same cloning contract as Snapshot).
func (r *Registry) Get(name string) (*llmv1.ToolDefinition, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.byName == nil {
		return nil, false
	}
	t, ok := r.byName[name]
	if !ok || t == nil {
		return nil, false
	}
	return proto.Clone(t).(*llmv1.ToolDefinition), true
}

// Snapshot returns a stable-ordered copy of registered tools (including execution bindings).
func (r *Registry) Snapshot() []*llmv1.ToolDefinition {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if len(r.byName) == 0 {
		return nil
	}
	names := make([]string, 0, len(r.byName))
	for n := range r.byName {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]*llmv1.ToolDefinition, 0, len(names))
	for _, n := range names {
		t := r.byName[n]
		if t == nil {
			continue
		}
		out = append(out, proto.Clone(t).(*llmv1.ToolDefinition))
	}
	return out
}
