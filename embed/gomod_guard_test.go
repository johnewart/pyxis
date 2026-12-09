/*
 * Copyright 2026 John Ewart <john@johnewart.net>
 */

package embed_test

import (
	"os"
	"strings"
	"testing"
)

// The ONNX embedder lives in the nested module embed/onnx so that no consumer
// of the root module inherits onnxruntime. If onnxruntime ever appears in the
// root go.mod, that separation is gone.
func TestRootModuleDoesNotRequireOnnxruntime(t *testing.T) {
	data, err := os.ReadFile("../go.mod")
	if err != nil {
		t.Fatalf("reading root go.mod: %v", err)
	}
	if strings.Contains(string(data), "onnxruntime") {
		t.Fatalf("root go.mod mentions onnxruntime; it must stay out of the root module:\n%s", data)
	}
}
