package server

import (
	"context"
	"strings"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/llm/imageinput"
	"github.com/johnewart/pyxis/internal/llm/providerkind"
	"github.com/johnewart/pyxis/internal/serverutil"
	"github.com/johnewart/pyxis/internal/store"
	"github.com/johnewart/pyxis/llmdlog"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// overrideFromStore converts a stored capability row to an imageinput override.
func overrideFromStore(c store.ModelCapability) imageinput.Override {
	o := imageinput.Override{Source: imageinput.SourceLearned}
	switch c.ImageInput {
	case store.ImageInputYes:
		o.Support = imageinput.Yes
	case store.ImageInputNo:
		o.Support = imageinput.No
	}
	if c.ImageInputSource == store.CapabilitySourceUser {
		o.Source = imageinput.SourceUser
	}
	return o
}

func imageInputToProto(s imageinput.Support) llmv1.ModelImageInput {
	switch s {
	case imageinput.Yes:
		return llmv1.ModelImageInput_MODEL_IMAGE_INPUT_YES
	case imageinput.No:
		return llmv1.ModelImageInput_MODEL_IMAGE_INPUT_NO
	default:
		return llmv1.ModelImageInput_MODEL_IMAGE_INPUT_UNSPECIFIED
	}
}

func capabilitySourceToProto(s imageinput.Source) llmv1.ModelCapabilitySource {
	switch s {
	case imageinput.SourceLearned:
		return llmv1.ModelCapabilitySource_MODEL_CAPABILITY_SOURCE_LEARNED
	case imageinput.SourceUser:
		return llmv1.ModelCapabilitySource_MODEL_CAPABILITY_SOURCE_USER
	default:
		return llmv1.ModelCapabilitySource_MODEL_CAPABILITY_SOURCE_PROVIDER_DEFAULT
	}
}

// modelImageInput is whether a provider's model takes image input: its stored
// override, else the provider kind's default. A failed read falls back to the
// default (logged): the turn must not fail over a capability lookup.
func (s *LlmServer) modelImageInput(ctx context.Context, sc serverutil.Scope, kind providerkind.Kind, providerID, model string) (imageinput.Support, imageinput.Source) {
	var o imageinput.Override
	if s.ModelCapabilities != nil && strings.TrimSpace(providerID) != "" && strings.TrimSpace(model) != "" {
		c, ok, err := s.ModelCapabilities.Get(ctx, sc, providerID, model)
		switch {
		case err != nil:
			llmdlog.Stdout("server", llmdlog.LevelWarn,
				"model capabilities: read failed, using provider default: provider=%q model=%q err=%v", providerID, model, err)
		case ok:
			o = overrideFromStore(c)
		}
	}
	return imageinput.Resolve(kind, o)
}

// learnNoImageInput records that a model rejected image input.
func (s *LlmServer) learnNoImageInput(ctx context.Context, sc serverutil.Scope, providerID, model string) {
	if s.ModelCapabilities == nil || strings.TrimSpace(model) == "" {
		return
	}
	if err := s.ModelCapabilities.MarkLearnedNoImageInput(ctx, sc, providerID, model); err != nil {
		llmdlog.Stdout("server", llmdlog.LevelWarn,
			"model capabilities: recording no image input failed: provider=%q model=%q err=%v", providerID, model, err)
	}
}

// fillCatalogCapabilities sets image input on catalog entries: one override
// read per provider listed.
func (s *LlmServer) fillCatalogCapabilities(ctx context.Context, sc serverutil.Scope, models []*llmv1.CatalogLlmModel) {
	type provInfo struct {
		kind      providerkind.Kind
		overrides map[string]store.ModelCapability
	}
	byProvider := map[string]*provInfo{}
	for _, m := range models {
		pid := m.GetProviderId()
		p := byProvider[pid]
		if p == nil {
			p = &provInfo{kind: providerKindFromComposite(s.Providers, ctx, sc, pid)}
			if s.ModelCapabilities != nil {
				ov, err := s.ModelCapabilities.List(ctx, sc, pid)
				if err != nil {
					llmdlog.Stdout("server", llmdlog.LevelWarn,
						"model capabilities: list failed, showing provider defaults: provider=%q err=%v", pid, err)
				}
				p.overrides = ov
			}
			byProvider[pid] = p
		}
		var o imageinput.Override
		if c, ok := p.overrides[m.GetModelId()]; ok {
			o = overrideFromStore(c)
		}
		sup, src := imageinput.Resolve(p.kind, o)
		m.ImageInput = imageInputToProto(sup)
		m.ImageInputSource = capabilitySourceToProto(src)
	}
}

// SetLlmModelCapabilities overrides (or, with UNSPECIFIED, resets) whether a
// model takes image input.
func (s *LlmServer) SetLlmModelCapabilities(ctx context.Context, req *llmv1.SetLlmModelCapabilitiesRequest) (*llmv1.SetLlmModelCapabilitiesResponse, error) {
	if s.ModelCapabilities == nil {
		return nil, status.Error(codes.FailedPrecondition, "model capability persistence not configured")
	}
	pid, model := strings.TrimSpace(req.GetProviderId()), strings.TrimSpace(req.GetModelId())
	if pid == "" || model == "" {
		return nil, status.Error(codes.InvalidArgument, "provider_id and model_id are required")
	}
	sc, err := s.scope(ctx)
	if err != nil {
		return nil, err
	}
	kind := providerKindFromComposite(s.Providers, ctx, sc, pid)
	if !kind.Valid() {
		return nil, status.Errorf(codes.NotFound, "unknown provider %q", pid)
	}
	switch req.GetImageInput() {
	case llmv1.ModelImageInput_MODEL_IMAGE_INPUT_UNSPECIFIED:
		err = s.ModelCapabilities.ClearImageInput(ctx, sc, pid, model)
	case llmv1.ModelImageInput_MODEL_IMAGE_INPUT_YES:
		if !imageinput.CanSendImages(kind) {
			return nil, status.Errorf(codes.FailedPrecondition, "%s providers cannot send images to a model", kind.DisplayName())
		}
		err = s.ModelCapabilities.SetImageInput(ctx, sc, pid, model, store.ImageInputYes)
	case llmv1.ModelImageInput_MODEL_IMAGE_INPUT_NO:
		err = s.ModelCapabilities.SetImageInput(ctx, sc, pid, model, store.ImageInputNo)
	default:
		return nil, status.Errorf(codes.InvalidArgument, "unknown image_input %v", req.GetImageInput())
	}
	if err != nil {
		return nil, status.Errorf(codes.Internal, "%v", err)
	}
	sup, src := s.modelImageInput(ctx, sc, kind, pid, model)
	return &llmv1.SetLlmModelCapabilitiesResponse{Model: &llmv1.CatalogLlmModel{
		ProviderId: pid, ModelId: model,
		ImageInput: imageInputToProto(sup), ImageInputSource: capabilitySourceToProto(src),
	}}, nil
}
