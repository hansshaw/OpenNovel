package tools

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/hansshaw/OpenNovel/internal/domain"
	"github.com/hansshaw/OpenNovel/internal/store"
)

// Only the serialized world_rules section uses this soft character budget. The
// worker's context manager still owns the complete request's model-token budget.
const worldRuleBudgetRunes = 4000

type WorldRuleDecision struct {
	ID       string   `json:"id"`
	Rule     string   `json:"rule"`
	Boundary string   `json:"boundary,omitempty"`
	Keywords []string `json:"keywords,omitempty"`
	Reason   string   `json:"reason"`
}

// WorldRuleSelection is an author-facing preview based on the current plan.
// Omitted rules may contain spoilers and must stay out of model requests.
type WorldRuleSelection struct {
	BudgetRunes int                 `json:"budget_runes"`
	UsedRunes   int                 `json:"used_runes"`
	OverBudget  bool                `json:"over_budget"`
	Included    []WorldRuleDecision `json:"included"`
	Omitted     []WorldRuleDecision `json:"omitted"`
}

func (t *ContextTool) buildChapterWorldRules(result map[string]any, state contextBuildState, reads *contextReads) {
	rules, err := t.store.World.LoadWorldRules()
	reads.require("world_rules", err)
	if len(rules) == 0 {
		return
	}
	selected, report := selectWorldRules(rules, state.chapter, state.currentEntry, state.chapterPlan, worldRuleBudgetRunes)
	if len(selected) > 0 {
		result["world_rules"] = selected
	}
	if len(report.Omitted) > 0 || report.OverBudget {
		result["world_rule_selection"] = map[string]any{
			"included": len(selected), "omitted": len(report.Omitted), "over_budget": report.OverBudget,
			"budget_runes": report.BudgetRunes, "used_runes": report.UsedRunes,
		}
	}
}

// ChapterWorldRuleSelection computes the writing preview without running an agent or modifying chapter state.
func ChapterWorldRuleSelection(st *store.Store, chapter int, rules []domain.WorldRule) (WorldRuleSelection, error) {
	outline, err := st.Outline.LoadOutlineView()
	if err != nil {
		return WorldRuleSelection{}, err
	}
	plan, err := st.Drafts.LoadChapterPlan(chapter)
	if err != nil {
		return WorldRuleSelection{}, err
	}
	_, selection := selectWorldRules(rules, chapter, findOutlineEntry(outline, chapter), plan, worldRuleBudgetRunes)
	return selection, nil
}

func worldRulePriority(rule domain.WorldRule, chapter int, focus string, phrases map[string]bool) (int, string) {
	switch {
	case rule.StartChapter > chapter:
		return -1, "本章尚未生效"
	case rule.EndChapter > 0 && chapter > rule.EndChapter:
		return -1, "已超过生效末章"
	case rule.AlwaysInclude:
		return 0, "常驻规则"
	}
	for _, keyword := range rule.Keywords {
		key := strings.TrimSpace(keyword)
		if key != "" && strings.Contains(focus, strings.ToLower(key)) {
			return 1, "命中关键词：" + key
		}
	}
	text := strings.ToLower(rule.Rule + "\n" + rule.Boundary)
	switch {
	case worldRulePhrases(text, func(s string) bool { return phrases[s] }):
		return 2, "章纲或章节计划提及规则内容"
	case len(rule.Keywords) > 0:
		return -1, "本章未命中关键词或规则内容"
	case rule.StartChapter > 0 || rule.EndChapter > 0:
		return 2, "生效章范围内"
	default:
		return 3, "通用规则"
	}
}

// Content-only rules can also match a phrase in the plan. Index four adjacent
// letters per word once so comparing a whole world book stays linear in its size.
func worldRulePhrases(text string, visit func(string) bool) bool {
	words := strings.FieldsFunc(text, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) })
	for _, word := range words {
		runes := []rune(word)
		if len(runes) >= 2 && len(runes) < 4 && visit(word) {
			return true
		}
		for i := 4; i <= len(runes); i++ {
			if visit(string(runes[i-4 : i])) {
				return true
			}
		}
	}
	return false
}

func selectWorldRules(rules []domain.WorldRule, chapter int, outline *domain.OutlineEntry, plan *domain.ChapterPlan, budget int) ([]domain.WorldRule, WorldRuleSelection) {
	report := WorldRuleSelection{BudgetRunes: budget, Included: []WorldRuleDecision{}, Omitted: []WorldRuleDecision{}}
	focusTerms := recallFocusTerms(outline, plan)
	if plan != nil {
		focusTerms = append(focusTerms, plan.Title, plan.Notes)
		focusTerms = append(focusTerms, plan.Contract.ForbiddenMoves...)
	}
	focus := strings.ToLower(strings.Join(focusTerms, "\n"))
	phrases := make(map[string]bool)
	worldRulePhrases(focus, func(s string) bool { phrases[s] = true; return false })

	// Preserve book order for ties, and render the selected rules in book order
	// even when a late matching rule displaced an earlier generic one.
	type candidate struct{ index, priority int }
	var candidates []candidate
	reasons := make([]string, len(rules))
	for i, rule := range rules {
		priority, reason := worldRulePriority(rule, chapter, focus, phrases)
		reasons[i] = reason
		if priority >= 0 {
			candidates = append(candidates, candidate{i, priority})
		}
	}
	slices.SortStableFunc(candidates, func(a, b candidate) int { return a.priority - b.priority })
	included := make([]bool, len(rules))
	for _, c := range candidates {
		data, _ := json.Marshal(rules[c.index]) // plain struct of strings, integers and bools
		cost := utf8.RuneCount(data) + 1        // separator (or opening bracket)
		if report.UsedRunes == 0 {
			cost++ // closing bracket
		}
		if c.priority != 0 && report.UsedRunes+cost > budget {
			reasons[c.index] = "预算不足（" + reasons[c.index] + "）"
			continue
		}
		included[c.index] = true
		report.UsedRunes += cost
	}
	report.OverBudget = report.UsedRunes > budget
	var selected []domain.WorldRule
	for i, rule := range rules {
		id := rule.ID
		if id == "" {
			id = fmt.Sprintf("第%d条", i+1)
		}
		entry := WorldRuleDecision{ID: id, Rule: rule.Rule, Reason: reasons[i], Boundary: rule.Boundary, Keywords: rule.Keywords}
		if included[i] {
			selected = append(selected, rule)
			report.Included = append(report.Included, entry)
		} else {
			report.Omitted = append(report.Omitted, entry)
		}
	}
	return selected, report
}
