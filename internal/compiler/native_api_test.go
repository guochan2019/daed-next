package compiler

import (
	"strings"
	"testing"

	"daed-next/internal/model"
)

func TestRenderConfigIncludesNativeAPI(t *testing.T) {
	cfg := RenderConfig(model.AppState{})
	if !strings.Contains(cfg, "api {") || !strings.Contains(cfg, "127.0.0.1:9527") || !strings.Contains(cfg, "allow_anonymous_loopback: true") {
		t.Fatalf("rendered config is missing the native API block:\n%s", cfg)
	}
}
