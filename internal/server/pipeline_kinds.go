package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/johnewart/pyxis/gen/llmv1"
	pipelinev1 "github.com/johnewart/pyxis/gen/pipeline/v1"
	"github.com/johnewart/pyxis/internal/pipeline"
)

const maxFanOutDepth = 2

// fillStepProto is the reverse of applyStepKind: it sets the output schema,
// kind and judge or fan_out config of ps from st (recursively for fan_out).
func fillStepProto(ps *pipelinev1.PipelineStep, st *pipeline.Step) {
	if st.Output != nil {
		ps.OutputSchema = &llmv1.ResultSpec{JsonSchema: st.Output.JSONSchema, Name: st.Output.Name, MaxCorrections: int32(st.Output.MaxCorrections)}
	}
	switch st.Kind {
	case pipeline.StepKindJudge:
		ps.Kind = pipelinev1.StepKind_STEP_KIND_JUDGE
		ps.Judge = &pipelinev1.JudgeConfig{JudgeName: st.Judge, TimeoutMs: int32(st.JudgeTimeoutMS)}
	case pipeline.StepKindFanOut:
		ps.Kind = pipelinev1.StepKind_STEP_KIND_FAN_OUT
		if st.FanOut != nil {
			fo := &pipelinev1.FanOutConfig{SourceStep: st.FanOut.SourceStep, ListField: st.FanOut.ListField, MaxParallel: int32(st.FanOut.MaxParallel), ProfileField: st.FanOut.ProfileField, ProviderField: st.FanOut.ProviderField, ModelField: st.FanOut.ModelField}
			if c := st.FanOut.Child; c != nil {
				fo.Child = &pipelinev1.PipelineStep{
					Name: c.Name, Prompt: c.Prompt, AgentProfile: c.AgentProfile, Story: c.Story,
					InputSchemaJson: c.InputSchemaJSON, RetryLimit: int32(c.RetryLimit),
				}
				fillStepProto(fo.Child, c)
			}
			ps.FanOut = fo
		}
	}
}

// applyStepKind copies the step kind and its judge or fan_out config from the
// proto step onto ps.
func applyStepKind(ps *pipeline.Step, st *pipelinev1.PipelineStep, depth int) error {
	switch st.GetKind() {
	case pipelinev1.StepKind_STEP_KIND_JUDGE:
		j := st.GetJudge()
		if strings.TrimSpace(j.GetJudgeName()) == "" {
			return errors.New("judge step needs judge.judge_name")
		}
		if j.GetTimeoutMs() < 0 {
			return errors.New("judge.timeout_ms must not be negative")
		}
		ps.Kind, ps.Judge, ps.JudgeTimeoutMS = pipeline.StepKindJudge, j.GetJudgeName(), int(j.GetTimeoutMs())
	case pipelinev1.StepKind_STEP_KIND_FAN_OUT:
		fo := st.GetFanOut()
		if fo.GetChild() == nil {
			return errors.New("fan_out step needs fan_out.child")
		}
		if fo.GetMaxParallel() < 0 {
			return errors.New("fan_out.max_parallel must not be negative")
		}
		if depth >= maxFanOutDepth {
			return fmt.Errorf("fan_out steps nest at most %d deep", maxFanOutDepth)
		}
		c := fo.GetChild()
		child := pipeline.Step{Name: c.GetName(), Prompt: c.GetPrompt(), AgentProfile: c.GetAgentProfile(), Story: c.GetStory(), RetryLimit: int(c.GetRetryLimit())}
		if os := c.GetOutputSchema(); os != nil {
			if !json.Valid([]byte(os.GetJsonSchema())) {
				return errors.New("fan_out.child output_schema.json_schema is not valid JSON")
			}
			child.Output = &pipeline.OutputSchema{JSONSchema: os.GetJsonSchema(), Name: os.GetName(), MaxCorrections: int(os.GetMaxCorrections())}
		}
		if err := applyStepKind(&child, c, depth+1); err != nil {
			return err
		}
		ps.Kind = pipeline.StepKindFanOut
		ps.FanOut = &pipeline.FanOut{SourceStep: fo.GetSourceStep(), ListField: fo.GetListField(), MaxParallel: int(fo.GetMaxParallel()), ProfileField: fo.GetProfileField(), ProviderField: fo.GetProviderField(), ModelField: fo.GetModelField(), Child: &child}
	}
	return nil
}
