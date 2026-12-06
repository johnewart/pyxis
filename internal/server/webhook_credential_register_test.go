package server

import (
	"context"
	"strings"
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/assistant/session"
	"github.com/johnewart/pyxis/internal/store"
	"github.com/johnewart/pyxis/toolregistry"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
)

func webhookRegisterFixture(t *testing.T) (*LlmServer, context.Context, string) {
	t.Helper()
	ctx := testScope.IncomingContext(context.Background())
	mgr, db := sessionManagerWithSQLite(t, session.HubOptions{})
	const sid = "wh_cred_sess"
	if err := mgr.EnsureSession(ctx, &llmv1.EnsureSessionRequest{SessionId: sid}, testScope); err != nil {
		t.Fatal(err)
	}
	srv := &LlmServer{
		Tools:           toolregistry.New(),
		SessionRuntimes: mgr,
		TurnRegister:    store.NewTurnRegister(db),
	}
	return srv, ctx, sid
}

func webhookTool(wh *llmv1.ToolExecutionHttpWebhook) *llmv1.ToolDefinition {
	return &llmv1.ToolDefinition{
		Name:                 "hook",
		ParametersSchemaJson: `{"type":"object","properties":{}}`,
		Execution:            &llmv1.ToolDefinition_HttpWebhook{HttpWebhook: wh},
	}
}

func TestRegisterSessionTool_RejectsInlineWebhookSecret(t *testing.T) {
	srv, ctx, sid := webhookRegisterFixture(t)
	cases := map[string]*llmv1.ToolExecutionHttpWebhook{
		"bearer_token": {Url: "http://example.invalid/h", BearerToken: strPtr("s3cret-bearer")},
		"hmac_secret":  {Url: "http://example.invalid/h", HmacSecret: strPtr("s3cret-hmac")},
	}
	for name, wh := range cases {
		_, err := srv.RegisterSessionTool(ctx, &llmv1.RegisterSessionToolRequest{SessionId: sid, Tool: webhookTool(wh)})
		if status.Code(err) != codes.InvalidArgument {
			t.Fatalf("%s: code=%v err=%v, want InvalidArgument", name, status.Code(err), err)
		}
		if !strings.Contains(err.Error(), "credential_ref") {
			t.Errorf("%s: message %q should mention credential refs", name, err)
		}
	}
}

func TestRegisterSessionTool_CredentialRefSerializesWithoutSecret(t *testing.T) {
	srv, ctx, sid := webhookRegisterFixture(t)
	wh := &llmv1.ToolExecutionHttpWebhook{
		Url:                 "http://example.invalid/h",
		BearerCredentialRef: strPtr("cred-bearer-ref"),
		HmacCredentialRef:   strPtr("cred-hmac-ref"),
	}
	if _, err := srv.RegisterSessionTool(ctx, &llmv1.RegisterSessionToolRequest{SessionId: sid, Tool: webhookTool(wh)}); err != nil {
		t.Fatalf("RegisterSessionTool: %v", err)
	}
	if err := srv.SessionRuntimes.PersistToolSnapshot(ctx, testScope, sid); err != nil {
		t.Fatal(err)
	}
	ma, ok := srv.SessionRuntimes.Get(testScope, sid)
	if !ok {
		t.Fatal("session missing")
	}
	var sb strings.Builder
	for _, td := range ma.Tools.Snapshot() {
		b, err := protojson.Marshal(td)
		if err != nil {
			t.Fatal(err)
		}
		sb.Write(b)
	}
	s := sb.String()
	for _, ref := range []string{"cred-bearer-ref", "cred-hmac-ref"} {
		if !strings.Contains(s, ref) {
			t.Errorf("serialized tools missing ref %q: %s", ref, s)
		}
	}
	for _, secret := range []string{"s3cret-bearer", "s3cret-hmac"} {
		if strings.Contains(s, secret) {
			t.Errorf("serialized tools contain secret %q", secret)
		}
	}
}

func TestValidateWebhookNoInlineSecrets_NonWebhookIgnored(t *testing.T) {
	if err := validateWebhookNoInlineSecrets(&llmv1.ToolDefinition{Name: "x"}); err != nil {
		t.Fatal(err)
	}
}
