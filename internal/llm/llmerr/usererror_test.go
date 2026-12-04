package llmerr

import (
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestToStatus_StartFailedShowsTheCause(t *testing.T) {
	raw := fmt.Errorf("claude-code-cli-v2: start: %w", &exec.Error{Name: "/x/claude/versions/1.0.0", Err: syscall.ENOENT})
	err := ToStatus(StartFailed("the Claude Code CLI", "/x/claude/versions/1.0.0", raw), llmv1.LlmProviderType_LLM_PROVIDER_TYPE_CLAUDE_CODE_V2)
	st, _ := status.FromError(err)
	if st.Code() != codes.FailedPrecondition {
		t.Fatalf("code = %v, want FailedPrecondition", st.Code())
	}
	for _, want := range []string{"could not start the Claude Code CLI at /x/claude/versions/1.0.0", "not found", "binary setting"} {
		if !strings.Contains(st.Message(), want) {
			t.Errorf("message %q missing %q", st.Message(), want)
		}
	}
	if _, ok := FromStatus(err); !ok {
		t.Error("LlmError detail missing")
	}
}
