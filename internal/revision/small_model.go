package revision

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/hansshaw/OpenNovel/internal/domain"
	"github.com/hansshaw/OpenNovel/internal/llmcontract"
	"github.com/hansshaw/OpenNovel/internal/utils"
	"github.com/voocel/agentcore"
	"github.com/voocel/agentcore/schema"
)

type revisionNote struct {
	Notes string `json:"notes"`
}

var revisionEvidenceContract = llmcontract.Contract{
	Name:   "chapter_revision_evidence",
	Schema: schema.Object(schema.Property("notes", schema.String("本段中与任务有关的证据，至多 600 字")).Required()),
}

var revisionConflictsContract = llmcontract.Contract{
	Name:   "chapter_revision_conflicts",
	Schema: schema.Object(schema.Property("issues", schema.Array("与后续已完成章节的具体冲突，没有则为空数组", schema.String("章号及事实冲突"))).Required()),
}

// Keep short evidence verbatim. For long sources every span is read in order;
// successive passes reduce the resulting notes, never the unread source.
func revisionEvidence(ctx context.Context, model agentcore.ChatModel, task, source string, limit int) (string, error) {
	for utf8.RuneCountInString(source) > limit {
		var notes []string
		for _, part := range utils.SplitProse(source, 3000) {
			note, err := llmcontract.Execute(ctx, model, llmcontract.Request[revisionNote]{
				Agent: "revision", Contract: revisionEvidenceContract, Payload: part,
				SystemPrompt: task + "。以下是连续材料的一部分。仅摘录可核对的证据，保留人名、章号、伏笔 ID、事件顺序、状态变化和关键原句。限 600 字。",
				Options:      []agentcore.CallOption{agentcore.WithMaxTokens(1800)},
				Validate: func(v *revisionNote) error {
					if strings.TrimSpace(v.Notes) == "" || utf8.RuneCountInString(v.Notes) > 600 {
						return fmt.Errorf("notes 必须为 1 至 600 字的证据摘录")
					}
					return nil
				},
			})
			if err != nil {
				return "", fmt.Errorf("%s: %w", task, err)
			}
			notes = append(notes, note.Notes)
		}
		source = strings.Join(notes, "\n")
	}
	return source, nil
}

func analyzeSmallRevision(ctx context.Context, model agentcore.ChatModel, system string, change Change, previous domain.ChapterRecord, downstream []domain.ChapterSummary) (domain.RevisionAnalysis, error) {
	var zero domain.RevisionAnalysis
	diff := changedExcerpt(change.Before, change.After)
	fields := map[string]any{"chapter": change.Chapter, "changed_new_lines": []int{diff.AfterStart, diff.AfterEnd}}
	previousJSON, err := json.Marshal(previous.Facts)
	if err != nil {
		return zero, err
	}
	for _, source := range []struct {
		key, task, text string
		limit           int
	}{
		{"revised_content", "从修订后正文提取重建本章事实所需的证据，伏笔引句须逐字保留", change.After, 4400},
		{"changed_before", "提取旧版被改写部分的剧情与风格证据以区分新增、删除及改写", diff.Before, 2000},
		{"previous_facts", "保留旧版章节事实及伏笔 ID，用于核对变更", string(previousJSON), 2000},
	} {
		if utf8.RuneCountInString(source.text) <= source.limit {
			fields[source.key] = source.text
			if source.key == "previous_facts" {
				fields[source.key] = json.RawMessage(previousJSON)
			}
			continue
		}
		notes, err := revisionEvidence(ctx, model, source.task, source.text, source.limit)
		if err != nil {
			return zero, err
		}
		fields[source.key+"_notes"] = notes
	}

	// Check a long list of later chapters against the actual revision in batches.
	// This also avoids mixing later plot events into the revised chapter's facts.
	summariesJSON, err := json.Marshal(downstream)
	if err != nil {
		return zero, err
	}
	const downstreamLimit = 3000
	batchDownstream := utf8.RuneCount(summariesJSON) > downstreamLimit
	if !batchDownstream {
		fields["downstream_summaries"] = downstream
	}
	system += "\n小模型输入约定：changed_before 是旧稿被修改的范围，changed_new_lines 是对应的新稿行号。以 revised_content 为准；如某字段改用 _notes，它是由该来源全部片段按顺序提取的证据。只根据已提供的后续章节列出冲突。"
	analysis, err := analyzePayload(ctx, model, system, change.Chapter, fields)
	if err != nil || !batchDownstream {
		return analysis, err
	}

	facts, err := json.Marshal(analysis.Facts)
	if err != nil {
		return zero, err
	}
	changeNotes, err := revisionEvidence(ctx, model, "提炼修改概述及修订后的事实以核对后续章节是否冲突", analysis.ChangeSummary+"\n"+string(facts), 3500)
	if err != nil {
		return zero, err
	}
	analysis.DownstreamIssues = nil
	var batch strings.Builder
	checkBatch := func() error {
		result, err := llmcontract.Execute(ctx, model, llmcontract.Request[struct {
			Issues []string `json:"issues"`
		}]{
			Agent: "revision", Contract: revisionConflictsContract,
			SystemPrompt: "将修订后的事实与所附后续章节对照，只列有直接证据的冲突并注明章号。",
			Payload:      fmt.Sprintf("第 %d 章修订：\n%s\n后续章节：\n%s", change.Chapter, changeNotes, batch.String()),
			Options:      []agentcore.CallOption{agentcore.WithMaxTokens(2400)},
		})
		if err != nil {
			return err
		}
		for _, issue := range result.Issues {
			issue = strings.TrimSpace(issue)
			if issue == "" {
				return fmt.Errorf("后续章节冲突记录为空")
			}
			if !slices.Contains(analysis.DownstreamIssues, issue) {
				analysis.DownstreamIssues = append(analysis.DownstreamIssues, issue)
			}
		}
		batch.Reset()
		return nil
	}
	batchRunes := 0
	for _, summary := range downstream {
		raw, err := json.Marshal(summary)
		if err != nil {
			return zero, err
		}
		evidence, err := revisionEvidence(ctx, model, "提取后续已完成章的情节事实", string(raw), downstreamLimit)
		if err != nil {
			return zero, err
		}
		entry := fmt.Sprintf("第 %d 章：%s\n", summary.Chapter, evidence)
		size := utf8.RuneCountInString(entry)
		if batchRunes > 0 && batchRunes+size > downstreamLimit {
			if err := checkBatch(); err != nil {
				return zero, err
			}
			batchRunes = 0
		}
		batch.WriteString(entry)
		batchRunes += size
	}
	if err := checkBatch(); err != nil {
		return zero, err
	}
	return analysis, nil
}
