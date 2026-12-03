package bootstrap

import (
	"context"
	"encoding/json"
	"fmt"
	"unicode/utf8"

	"github.com/voocel/agentcore"
)

const (
	smallModelContextWindow = 24000
	smallModelMaxOutput     = 8000
)

func (ms *ModelSet) SmallModelMode() bool {
	ms.mu.RLock()
	defer ms.mu.RUnlock()
	return ms.config.SmallModelMode
}

func (m *SwappableModel) SmallModelMode() bool {
	return m.set != nil && m.set.SmallModelMode()
}

func (m *failoverModel) SmallModelMode() bool {
	return m.primary.SmallModelMode()
}

// Count ASCII and multibyte text separately so wrapping Chinese prose in an
// English JSON schema doesn't make it look like an all-ASCII request.
func estimateLocalText(text string) int {
	quarters := 0
	for _, r := range text {
		switch {
		case r < utf8.RuneSelf:
			quarters++
		case r > 0xffff:
			quarters += 12
		default:
			quarters += 6
		}
	}
	return (quarters + 3) / 4
}

// Account for the entire request, including schemas and prior tool arguments.
// Leave room for tokenizer differences and the endpoint's chat template.
func (m *outputLimitedModel) requestOptions(ctx context.Context, messages []agentcore.Message, tools []agentcore.ToolSpec, opts []agentcore.CallOption) ([]agentcore.CallOption, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	opts = m.callOptions(opts)
	if m.smallModelWindow == 0 {
		return opts, nil
	}
	call := agentcore.ResolveCallConfig(opts)
	input := 0
	for _, msg := range messages {
		input += 12
		if id, ok := msg.Metadata["tool_call_id"].(string); ok {
			input += estimateLocalText(id)
		}
		for _, block := range msg.Content {
			input += estimateLocalText(block.Text) + estimateLocalText(block.Thinking) + estimateLocalText(block.ToolName)
			if tc := block.ToolCall; tc != nil {
				input += estimateLocalText(tc.Name) + estimateLocalText(tc.ID) + estimateLocalText(string(tc.Args)) + estimateLocalText(tc.ThoughtSignature)
			}
			if block.Image != nil {
				input += 1200
			}
		}
	}
	for _, field := range []any{tools, call.ResponseFormat, call.ToolChoice} {
		raw, err := json.Marshal(field)
		if err != nil {
			return nil, fmt.Errorf("计算小模型请求预算: %w", err)
		}
		input += estimateLocalText(string(raw))
	}
	safety := max(64, m.smallModelWindow/10)
	available := m.smallModelWindow - input - safety
	if available < min(call.MaxTokens, 1024) {
		return nil, &agentcore.ContextOverflowError{Cause: fmt.Errorf("小模型上下文不足：预计输入 %d tokens，窗口 %d，预留 %d；请分段处理或精简当前输入", input, m.smallModelWindow, safety)}
	}
	if available < call.MaxTokens {
		opts = append(append([]agentcore.CallOption(nil), opts...), agentcore.WithMaxTokens(available))
	}
	return opts, nil
}
