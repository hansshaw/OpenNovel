package revision

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/hansshaw/OpenNovel/internal/domain"
	"github.com/voocel/agentcore"
)

type smallRevisionModel struct {
	revisionModel
	readNew, readOld strings.Builder
	revisedPayload   string
	downstream       []string
	failOnFinal      bool
}

func (*smallRevisionModel) SmallModelMode() bool { return true }

func (m *smallRevisionModel) Generate(ctx context.Context, msgs []agentcore.Message, specs []agentcore.ToolSpec, opts ...agentcore.CallOption) (*agentcore.LLMResponse, error) {
	task, payload := msgs[0].TextContent(), msgs[1].TextContent()
	switch {
	case strings.Contains(task, "以下是连续材料的一部分"):
		if strings.Contains(task, "从修订后正文") {
			m.readNew.WriteString(payload)
		} else if strings.Contains(task, "旧版被改写部分") {
			m.readOld.WriteString(payload)
		}
		m.response = `{"notes":"证据"}`
	case strings.Contains(task, "所附后续章节对照"):
		m.downstream = append(m.downstream, payload)
		if m.failOnFinal && strings.Contains(payload, "最后一章") {
			return nil, errors.New("末组失败")
		}
		m.response = `{"issues":["冲突"]}`
	default:
		m.revisedPayload = payload
		m.response = `{"change_summary":"变化","story_changed":true,"facts":{"title":"章","summary":"摘要","characters":[],"key_events":["事"],"timeline_events":[],"foreshadow_updates":[],"relationship_changes":[],"state_changes":[],"cast_intros":[],"hook_type":null,"dominant_strand":null},"style_delta":{"prose":[],"dialogue":[],"taboos":[]},"outline_impact":null,"downstream_issues":[]}`
	}
	return m.revisionModel.Generate(ctx, msgs, specs, opts...)
}

func TestSmallRevisionReadsWholeChapterAndChecksEveryDownstreamBatch(t *testing.T) {
	change := Change{Chapter: 1, Before: strings.Repeat("旧文。", 4000), After: strings.Repeat("用户修订。", 4000)}
	downstream := []domain.ChapterSummary{}
	for i := 2; i <= 8; i++ {
		downstream = append(downstream, domain.ChapterSummary{Chapter: i, Title: fmt.Sprintf("证物-%d", i), Summary: strings.Repeat("后", 1200)})
	}
	downstream[len(downstream)-1].Title = "最后一章"
	model := &smallRevisionModel{}
	analysis, err := Analyze(t.Context(), model, "修订分析", change, domain.ChapterRecord{}, downstream)
	if err != nil {
		t.Fatal(err)
	}
	if model.readNew.String() != change.After || model.readOld.String() != change.Before {
		t.Fatal("evidence calls did not cover every source paragraph in order")
	}
	if !strings.Contains(model.revisedPayload, "revised_content_notes") || strings.Contains(model.revisedPayload, "changed_excerpt") || len(model.downstream) < 2 {
		t.Fatalf("expected condensed facts and separate impact batches, payload length %d, batches %d", len(model.revisedPayload), len(model.downstream))
	}
	seen := strings.Join(model.downstream, "\n")
	for _, summary := range downstream {
		if strings.Count(seen, summary.Title) != 1 {
			t.Fatalf("missing or duplicated downstream chapter %d", summary.Chapter)
		}
	}
	for _, batch := range model.downstream {
		if utf8.RuneCountInString(batch) > 4000 {
			t.Fatalf("oversized check batch: %d runes", utf8.RuneCountInString(batch))
		}
	}
	if len(analysis.DownstreamIssues) != 1 || analysis.DownstreamIssues[0] != "冲突" {
		t.Fatalf("issues = %v", analysis.DownstreamIssues)
	}
	model.failOnFinal = true
	if failed, err := Analyze(t.Context(), model, "修订分析", change, domain.ChapterRecord{}, downstream); err == nil || failed.ChangeSummary != "" {
		t.Fatalf("partially checked analysis escaped a failed batch, err %v", err)
	}
}

func TestSmallRevisionShortChapterSendsRevisedTextOnce(t *testing.T) {
	model := &smallRevisionModel{}
	change := Change{Chapter: 1, Before: "共同行\n旧句", After: "共同行\n改后的句子"}
	if _, err := Analyze(t.Context(), model, "修订分析", change, domain.ChapterRecord{}, nil); err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal([]byte(model.revisedPayload), &fields); err != nil {
		t.Fatal(err)
	}
	if fields["revised_content"] != change.After || fields["changed_before"] != "旧句" ||
		strings.Count(model.revisedPayload, "改后的句子") != 1 || model.readNew.Len() != 0 || len(model.downstream) != 0 {
		t.Fatalf("unexpected compact payload: %s", model.revisedPayload)
	}
}
