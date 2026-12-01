// Modified by hansshaw for AI Novel Studio, 2026-10-24.
// Original third-party attribution and license terms are retained in NOTICE.

package tools

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/hansshaw/OpenNovel/internal/domain"
	"github.com/hansshaw/OpenNovel/internal/errs"
	"github.com/hansshaw/OpenNovel/internal/revision"
	"github.com/hansshaw/OpenNovel/internal/store"
	"github.com/voocel/agentcore/schema"
)

// CheckConsistencyTool 返回章节内容和全部状态数据，供 Agent 自行对照判断。
// 纯 IO 工具：只负责加载数据，不注入指令。
type CheckConsistencyTool struct {
	store *store.Store
}

func NewCheckConsistencyTool(store *store.Store) *CheckConsistencyTool {
	return &CheckConsistencyTool{store: store}
}

func (t *CheckConsistencyTool) Name() string { return "check_consistency" }
func (t *CheckConsistencyTool) Description() string {
	return "加载已写草稿和对照数据（世界规则、伏笔、关系、别名、最近摘要），供你检查一致性。必须在 draft_chapter 之后调用"
}
func (t *CheckConsistencyTool) Label() string { return "一致性检查" }

// 只读工具（仅追加 checkpoint 事件，不改状态），可被并发调度。
func (t *CheckConsistencyTool) ReadOnly(_ json.RawMessage) bool        { return true }
func (t *CheckConsistencyTool) ConcurrencySafe(_ json.RawMessage) bool { return true }

func (t *CheckConsistencyTool) Schema() map[string]any {
	return schema.Object(
		schema.Property("chapter", schema.Int("要检查的章节号")).Required(),
	)
}

func (t *CheckConsistencyTool) Execute(_ context.Context, args json.RawMessage) (json.RawMessage, error) {
	var a struct {
		Chapter int `json:"chapter"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return nil, fmt.Errorf("invalid args: %w: %w", errs.ErrToolArgs, err)
	}
	if a.Chapter <= 0 {
		return nil, fmt.Errorf("chapter must be > 0: %w", errs.ErrToolArgs)
	}

	result := map[string]any{"chapter": a.Chapter}
	var warnings []string
	warn := func(scope string, err error) {
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("%s 读取失败: %v", scope, err))
		}
	}

	// 章节内容
	content, wordCount, err := t.store.Drafts.LoadChapterContent(a.Chapter)
	if err != nil {
		return nil, fmt.Errorf("load chapter content: %w: %w", errs.ErrStoreRead, err)
	}
	if content == "" {
		return nil, fmt.Errorf("no content found for chapter %d: %w", a.Chapter, errs.ErrToolPrecondition)
	}
	result["content"] = content
	result["word_count"] = wordCount

	// 对照数据：保留全局性的一致性检查数据，避免重复加载 novel_context 已有的窗口数据
	if rules, err := t.store.World.LoadWorldRules(); len(rules) > 0 {
		applicable := make([]domain.WorldRule, 0, len(rules))
		for _, rule := range rules {
			if rule.AppliesToChapter(a.Chapter) {
				applicable = append(applicable, rule)
			}
		}
		result["world_rules"] = applicable
	} else {
		warn("world_rules", err)
	}
	progress, progressErr := t.store.Progress.Load()
	warn("progress", progressErr)
	if progressErr == nil {
		opening, err := revision.LoadChapterOpening(t.store, progress, a.Chapter)
		warn("chapter_opening", err)
		if len(opening.Foreshadow) > 0 {
			result["foreshadow_ledger"] = opening.Foreshadow
		}
		if len(opening.Relationships) > 0 {
			result["relationships"] = opening.Relationships
		}
	}
	if plan, err := t.store.Drafts.LoadChapterPlan(a.Chapter); err != nil {
		warn("chapter_plan", err)
	} else if plan != nil {
		result["chapter_plan"] = plan
	}
	if outline, err := t.store.Outline.LoadOutlineView(); err != nil {
		warn("outline", err)
	} else if entry := findOutlineEntry(outline, a.Chapter); entry != nil {
		result["current_chapter_outline"] = entry
		if sources := priorPayoffSetups(outline, a.Chapter); len(sources) > 0 {
			result["payoff_setup_chapters"] = sources
		}
	}
	if chars, err := t.store.Characters.Load(); len(chars) > 0 {
		aliasMap := make(map[string]string)
		for _, c := range chars {
			for _, alias := range c.Aliases {
				aliasMap[alias] = c.Name
			}
		}
		if len(aliasMap) > 0 {
			result["alias_map"] = aliasMap
		}
	} else {
		warn("characters", err)
	}
	if summaries, err := t.store.Summaries.LoadRecentSummaries(a.Chapter, 2); len(summaries) > 0 {
		result["recent_summaries"] = summaries
	} else {
		warn("recent_summaries", err)
	}

	if _, err := t.store.Checkpoints.AppendArtifact(
		domain.ChapterScope(a.Chapter), "consistency_check",
		fmt.Sprintf("drafts/%02d.draft.md", a.Chapter),
	); err != nil {
		return nil, fmt.Errorf("checkpoint consistency check: %w", err)
	}
	if len(warnings) > 0 {
		result["status"] = "partial"
		result["_warnings"] = warnings
	}

	return json.Marshal(result)
}
