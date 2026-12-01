package tools

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/hansshaw/OpenNovel/internal/domain"
	"github.com/hansshaw/OpenNovel/internal/store"
)

func TestWorldRuleBudgetPreservesWholePriorityRulesAndOrder(t *testing.T) {
	rules := []domain.WorldRule{
		{Rule: strings.Repeat("一般地理", 70)},
		{ID: "alias", Rule: "夜航前须登记", Keywords: []string{"海门", "雾港"}},
		{Rule: "山神需要碧玉符牌", Boundary: "祭祀后归还"},
		{ID: "pinned", Rule: "借命须还命", AlwaysInclude: true},
	}
	plan := &domain.ChapterPlan{Goal: "寻访雾港，抢回碧玉符牌。"}
	expected, _ := json.Marshal(rules[1:])
	budget := utf8.RuneCount(expected)
	got, report := selectWorldRules(rules, 6, nil, plan, budget)
	if !reflect.DeepEqual(got, rules[1:]) || report.UsedRunes != budget || report.OverBudget ||
		len(report.Omitted) != 1 || !strings.Contains(report.Omitted[0].Reason, "预算") ||
		report.Included[0].Reason != "命中关键词：雾港" || !strings.Contains(report.Included[1].Reason, "内容") {
		t.Fatalf("selection: %+v", report)
	}
	got, report = selectWorldRules(rules, 6, nil, plan, 1)
	if !reflect.DeepEqual(got, rules[3:]) || !report.OverBudget {
		t.Fatalf("pinned rule exceeded budget: %+v", report)
	}
}

func TestWorldRulesInChapterPreviewContextAndConsistency(t *testing.T) {
	st := store.NewStore(t.TempDir())
	if err := st.Init(); err != nil {
		t.Fatal(err)
	}
	rules := []domain.WorldRule{
		{ID: "local", Rule: "钟塔只许一人操钟", Keywords: []string{"七星塔"}, StartChapter: 2, EndChapter: 2},
		{Rule: "异地守仓人夜宿北墙", Keywords: []string{"白鹿驿"}},
		{Rule: "禁药配方是白砒", AlwaysInclude: true, StartChapter: 3},
		{Rule: "旧王尚掌兵", EndChapter: 1},
		{Rule: "商铺日落关门"},
	}
	raw, _ := json.Marshal(map[string]any{"type": "world_rules", "content": rules})
	if _, err := NewSaveFoundationTool(st).Execute(t.Context(), raw); err != nil {
		t.Fatal(err)
	}
	if err := st.Outline.SaveOutline([]domain.OutlineEntry{{Chapter: 1}, {Chapter: 2, CoreEvent: "七星塔开门"}}); err != nil {
		t.Fatal(err)
	}
	if err := st.Drafts.SaveDraft(2, "七星塔内传出钟声"); err != nil {
		t.Fatal(err)
	}
	contextTool := newTestContextTool(st, References{}, "")
	ctxRaw, err := contextTool.Execute(t.Context(), json.RawMessage(`{"chapter":2}`))
	if err != nil {
		t.Fatal(err)
	}
	var ctx struct {
		WorldRules []domain.WorldRule `json:"world_rules"`
	}
	if err := json.Unmarshal(ctxRaw, &ctx); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(ctx.WorldRules, []domain.WorldRule{rules[0], rules[4]}) {
		t.Fatalf("chapter rules: %+v", ctx.WorldRules)
	}
	if strings.Contains(string(ctxRaw), rules[2].Rule) || strings.Contains(string(ctxRaw), rules[1].Rule) {
		t.Fatal("omission metadata leaked rule text into chapter context")
	}
	report, err := ChapterWorldRuleSelection(st, 2, rules)
	if err != nil || len(report.Omitted) != 3 || len(report.Included) != 2 || report.Included[0].ID != "local" {
		t.Fatalf("author preview: %+v, err=%v", report, err)
	}
	full, err := NewCheckConsistencyTool(st).Execute(t.Context(), json.RawMessage(`{"chapter":2}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(full, &ctx); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(ctx.WorldRules, []domain.WorldRule{rules[0], rules[1], rules[4]}) {
		t.Fatalf("consistency must retain all applicable rules: %+v", ctx.WorldRules)
	}
	architect, err := contextTool.Execute(t.Context(), json.RawMessage(`{}`))
	if err != nil || !strings.Contains(string(architect), rules[2].Rule) {
		t.Fatalf("architect must see the whole book's rules: %s, err=%v", architect, err)
	}
	if err := st.World.SaveWorldRules([]domain.WorldRule{{StartChapter: 5, EndChapter: 3}}); err == nil {
		t.Fatal("accepted inverted range")
	}
	stored, err := st.World.LoadWorldRules()
	if err != nil || !reflect.DeepEqual(stored, rules) {
		t.Fatalf("invalid replacement modified rules: %+v, %v", stored, err)
	}
}
