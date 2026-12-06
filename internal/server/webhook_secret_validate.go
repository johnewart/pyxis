package server

import (
	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// validateWebhookNoInlineSecrets rejects http_webhook definitions that carry
// inline secret values. Webhook secrets must be named by credential reference
// so stored tool definitions stay secret-free. Non-webhook tools pass.
func validateWebhookNoInlineSecrets(td *llmv1.ToolDefinition) error {
	wh := td.GetHttpWebhook()
	if wh == nil {
		return nil
	}
	if wh.GetBearerToken() != "" {
		return status.Error(codes.InvalidArgument, "http_webhook.bearer_token must not be set inline; use bearer_credential_ref")
	}
	if wh.GetHmacSecret() != "" {
		return status.Error(codes.InvalidArgument, "http_webhook.hmac_secret must not be set inline; use hmac_credential_ref")
	}
	return nil
}
