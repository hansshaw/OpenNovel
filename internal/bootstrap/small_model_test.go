package bootstrap

import (
	"errors"
	"strings"
	"testing"

	"github.com/voocel/agentcore"
)

func TestSmallModelLimitsKeepLowerOverridesAndRestoreDefaults(t *testing.T) {
	cfg := Config{SmallModelMode: true, Providers: map[string]ProviderConfig{"local": {Models: []ModelConfig{
		{Name: "narrow", ContextWindow: 6000, MaxOutputTokens: 2000},
		{Name: "wide", ContextWindow: 64000, MaxOutputTokens: 32000},
	}}}}
	for _, name := range []string{"wide", "unknown-local"} {
		if n, src := cfg.ResolveContextWindow("local", name); n != 24000 || src != CtxWindowSmallModel {
			t.Fatalf("%s window %d %s", name, n, src)
		}
		if n, src := cfg.ResolveMaxOutputTokens("local", name); n != 8000 || src != OutputTokenSmallModel {
			t.Fatalf("%s output %d %s", name, n, src)
		}
	}
	if n, _ := cfg.ResolveMaxOutputTokens("local", "narrow"); n != 2000 {
		t.Fatal(n)
	}
	if n, _ := cfg.ResolveContextWindow("local", "narrow"); n != 6000 {
		t.Fatal(n)
	}
	cfg.SmallModelMode = false
	if n, _ := cfg.ResolveMaxOutputTokens("local", "wide"); n != 32000 {
		t.Fatal(n)
	}
	if n, _ := cfg.ResolveContextWindow("local", "wide"); n != 64000 {
		t.Fatal(n)
	}
}

func TestSmallModelAdmissionCountsToolAndResponseSchemasInBothTransports(t *testing.T) {
	inner := &recordingModel{}
	model := &outputLimitedModel{ChatModel: inner, limit: 8000, smallModelWindow: 24000}
	msgs := []agentcore.Message{agentcore.UserMsg(strings.Repeat("山", 10000))}
	if _, err := model.Generate(t.Context(), msgs, nil); err != nil {
		t.Fatal(err)
	}
	if got := inner.generateMaxTokens[0]; got <= 1024 || got >= 8000 {
		t.Fatal("expected output adjusted to the remaining context", got)
	}
	schema := strings.Repeat("说明", 9000)
	tools := []agentcore.ToolSpec{{Name: "write", Description: schema}}
	if _, err := model.GenerateStream(t.Context(), msgs, tools); !errors.Is(err, agentcore.ErrContextOverflow) {
		t.Fatalf("large tool schema: %v", err)
	}
	opt := func(c *agentcore.CallConfig) {
		c.ResponseFormat = &agentcore.ResponseFormat{Type: agentcore.ResponseFormatJSONSchema, JSONSchema: &agentcore.JSONSchema{Description: schema}}
	}
	if _, err := model.Generate(t.Context(), msgs, nil, opt); !errors.Is(err, agentcore.ErrContextOverflow) {
		t.Fatalf("large response schema: %v", err)
	}
	if len(inner.generateMaxTokens) != 1 || len(inner.streamMaxTokens) != 0 {
		t.Fatal("oversized call reached transport")
	}
}
