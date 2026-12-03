package sim

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/hansshaw/OpenNovel/internal/domain"
	"github.com/hansshaw/OpenNovel/internal/utils"
)

func smallModelMode(model LLMChat) bool {
	mode, ok := model.(interface{ SmallModelMode() bool })
	return ok && mode.SmallModelMode()
}

// Sample the beginning, middle and end of the original text. The scanner's
// hash and the profile stored on disk always describe the complete source.
func sampleSource(text string) string {
	const excerpt = 1800
	runes := []rune(text)
	if len(runes) <= 3*excerpt {
		return text
	}
	middle := (len(runes) - excerpt) / 2
	return strings.Join([]string{
		string(runes[:excerpt]),
		string(runes[middle : middle+excerpt]),
		string(runes[len(runes)-excerpt:]),
	}, "\n[…节选…]\n")
}

func mergeSmallModelReports(ctx context.Context, model LLMChat, systemPrompt string, existing *domain.SimulationProfile, reports []domain.SimulationSourceReport) (*domain.SimulationSynthesis, error) {
	var synthesis *domain.SimulationSynthesis
	if existing != nil {
		synthesis = &existing.Synthesis
		// An imported profile can contain per-source reports without a synthesis.
		if reflect.ValueOf(existing.Synthesis).IsZero() {
			reports = mergeSourceReports(existing, reports)
		}
	}
	if synthesis == nil && len(reports) == 0 {
		return nil, fmt.Errorf("没有可合并的语料报告")
	}
	systemPrompt += "\n每个字段保留一至两条可执行的短句，把本批新证据合入已有画像。同篇语料有变化时以新报告为准。"
	for batch := range slices.Chunk(reports, 3) {
		var prior *domain.SimulationSynthesis
		if synthesis != nil {
			bounded := synthesis.Compact(2, 60)
			prior = &bounded
		}
		evidence := make([]domain.SimulationSourceReport, 0, len(batch))
		for _, report := range batch {
			evidence = append(evidence, compactSourceReport(report))
		}
		payload, err := json.Marshal(map[string]any{"existing_profile": prior, "source_reports": evidence})
		if err != nil {
			return nil, err
		}
		next, err := generateStructured[domain.SimulationSynthesis](ctx, model, synthesisContract, systemPrompt, string(payload), nil)
		if err != nil {
			return nil, err
		}
		synthesis = &next
	}
	return synthesis, nil
}

func compactSourceReport(report domain.SimulationSourceReport) domain.SimulationSourceReport {
	items := func(values []string) []string {
		var out []string
		for _, value := range values[:min(len(values), 2)] {
			out = append(out, utils.TruncateRunes(value, 64))
		}
		return out
	}
	return domain.SimulationSourceReport{
		RelativePath:       utils.TruncateRunes(report.RelativePath, 96),
		Title:              utils.TruncateRunes(report.Title, 80),
		Summary:            utils.TruncateRunes(report.Summary, 240),
		StyleObservations:  items(report.StyleObservations),
		CommonWords:        items(report.CommonWords),
		PlotPatterns:       items(report.PlotPatterns),
		HookPatterns:       items(report.HookPatterns),
		PacingNotes:        items(report.PacingNotes),
		ReaderAppeal:       items(report.ReaderAppeal),
		ReusableTechniques: items(report.ReusableTechniques),
		Warnings:           items(report.Warnings),
	}
}
