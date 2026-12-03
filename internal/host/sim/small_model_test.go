package sim

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/hansshaw/OpenNovel/internal/domain"
	"github.com/voocel/agentcore"
)

type smallSimulationModel struct {
	scriptedLLM
	payloads []string
	maximums []int
}

func (*smallSimulationModel) SmallModelMode() bool { return true }

func (m *smallSimulationModel) Generate(ctx context.Context, messages []agentcore.Message, tools []agentcore.ToolSpec, opts ...agentcore.CallOption) (*agentcore.LLMResponse, error) {
	m.payloads = append(m.payloads, messages[1].TextContent())
	m.maximums = append(m.maximums, agentcore.ResolveCallConfig(opts).MaxTokens)
	return m.scriptedLLM.Generate(ctx, messages, tools, opts...)
}

func TestSmallModelSamplesSourceAcrossWholeText(t *testing.T) {
	filler := strings.Repeat("雨", 50000)
	source := scannedSource{content: "开头" + filler + "中段" + filler + "结尾"}
	model := &smallSimulationModel{scriptedLLM: scriptedLLM{responses: []string{validSourceReportJSON("动作推进")}}}
	if _, err := AnalyzeSource(t.Context(), model, "分析语料", source); err != nil {
		t.Fatal(err)
	}
	var payload struct{ Content string }
	if err := json.Unmarshal([]byte(model.payloads[0]), &payload); err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{"开头", "中段", "结尾"} {
		if !strings.Contains(payload.Content, marker) {
			t.Fatalf("sample missing %q", marker)
		}
	}
	if utf8.RuneCountInString(payload.Content) > 5500 || model.maximums[0] != 3072 {
		t.Fatal("source request exceeded the small model budget")
	}
}

func TestSmallModelRollsUpReportsAndRetainsImportedEvidence(t *testing.T) {
	var reports []domain.SimulationSourceReport
	for i := range 5 {
		reports = append(reports, domain.SimulationSourceReport{
			RelativePath: fmt.Sprintf("%d.md", i),
			Summary:      strings.Repeat("通过动作逐步化解悬念。", 2000),
		})
	}
	existing := &domain.SimulationProfile{SourceReports: reports[:4]}
	model := &smallSimulationModel{scriptedLLM: scriptedLLM{responses: []string{validSynthesisJSON("第一批画像"), validSynthesisJSON("合成画像")}}}
	synthesis, err := MergeSynthesis(t.Context(), model, "合成", existing, reports[4:])
	if err != nil {
		t.Fatal(err)
	}
	type batch struct {
		Reports []domain.SimulationSourceReport `json:"source_reports"`
		Prior   domain.SimulationSynthesis      `json:"existing_profile"`
	}
	var seen []string
	for i, payload := range model.payloads {
		var b batch
		if err := json.Unmarshal([]byte(payload), &b); err != nil {
			t.Fatal(err)
		}
		if len(b.Reports) > 3 || utf8.RuneCountInString(payload) > 6000 || model.maximums[i] != 3072 {
			t.Fatal("unbounded synthesis request")
		}
		if i == 1 && b.Prior.Style.ProseTexture[0] != "第一批画像" {
			t.Fatal("intermediate synthesis was lost")
		}
		for _, r := range b.Reports {
			seen = append(seen, r.RelativePath)
		}
	}
	if strings.Join(seen, ",") != "0.md,1.md,2.md,3.md,4.md" || synthesis.Style.ProseTexture[0] != "合成画像" {
		t.Fatalf("missing evidence or final synthesis: %v", seen)
	}

	existing.Synthesis = *synthesis
	existing.Synthesis.Style.Mood = []string{strings.Repeat("喜", 50000)}
	model = &smallSimulationModel{scriptedLLM: scriptedLLM{responses: []string{validSynthesisJSON("增量画像")}}}
	if _, err := MergeSynthesis(t.Context(), model, "合成", existing, reports[4:]); err != nil {
		t.Fatal(err)
	}
	var incremental batch
	if err := json.Unmarshal([]byte(model.payloads[0]), &incremental); err != nil {
		t.Fatal(err)
	}
	if len(incremental.Reports) != 1 || incremental.Reports[0].RelativePath != "4.md" ||
		incremental.Prior.Style.ProseTexture[0] != "合成画像" || utf8.RuneCountInString(incremental.Prior.Style.Mood[0]) > 61 {
		t.Fatal("incremental merge failed to bound and preserve prior evidence")
	}
	if len(existing.Synthesis.Style.Mood[0]) != 150000 || len(reports[4].Summary) < 10000 {
		t.Fatal("request preparation mutated the on-disk profile data")
	}
}
