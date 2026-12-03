package tools

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSmallRewriteContextKeepsInstructionsTooLargeForPagedOverview(t *testing.T) {
	rules := strings.Repeat("专用规则", 1024)
	refs := strings.Repeat("自定义写作参考", 512)
	full := map[string]any{
		"world_rules": []string{"人工确认的世界观"},
		"working_memory": map[string]any{
			"user_rules": rules, "current_chapter_outline": "确认的章纲", "chapter_contract": "角色承诺",
			"recent_summaries": strings.Repeat("可选前情", 2048),
		},
		"reference_pack": map[string]any{"references": refs},
	}
	raw, err := smallRewriteContext(full)
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Working map[string]any    `json:"working_memory"`
		Refs    map[string]string `json:"reference_pack"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	if result.Working["user_rules"] != rules || result.Working["current_chapter_outline"] != "确认的章纲" ||
		result.Working["chapter_contract"] != "角色承诺" || result.Refs["references"] != refs {
		t.Fatal("standalone rewrite would have lost required material")
	}
	if _, ok := result.Working["recent_summaries"]; ok || strings.Contains(string(raw), "available_fields") {
		t.Fatal("standalone rewrite should reserve room for instructions and omit paging handles")
	}
}
