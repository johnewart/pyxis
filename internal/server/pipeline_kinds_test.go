package server

import (
	"testing"

	pipelinev1 "github.com/johnewart/pyxis/gen/pipeline/v1"
	"github.com/johnewart/pyxis/internal/pipeline"
)

func TestFanOutFieldsRoundTripThroughProto(t *testing.T) {
	in := pipeline.Step{
		Name: "fan", Kind: pipeline.StepKindFanOut,
		FanOut: &pipeline.FanOut{
			ListField: "items", ProfileField: "pf", ProviderField: "pv", ModelField: "md",
			Child: &pipeline.Step{Name: "child", Prompt: "do", RetryLimit: 1},
		},
	}
	ps := &pipelinev1.PipelineStep{Name: in.Name}
	fillStepProto(ps, &in)
	fo := ps.GetFanOut()
	if fo.GetProfileField() != "pf" || fo.GetProviderField() != "pv" || fo.GetModelField() != "md" {
		t.Fatalf("proto fan_out = %+v", fo)
	}
	var out pipeline.Step
	if err := applyStepKind(&out, ps, 0); err != nil {
		t.Fatal(err)
	}
	if out.FanOut == nil || out.FanOut.ProfileField != "pf" || out.FanOut.ProviderField != "pv" || out.FanOut.ModelField != "md" {
		t.Fatalf("round trip = %+v", out.FanOut)
	}
}
