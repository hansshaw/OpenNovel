package tools

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
)

// WithSmallModelMode enables a bounded overview plus lossless, on-demand
// paging. The normal envelope is still the only source for every field,
// including chapter-filtered world rules and user-selected references.
func (t ContextTool) WithSmallModelMode(enabled func() bool) *ContextTool {
	t.smallModelMode = enabled
	return &t
}

func (t *ContextTool) compact() bool { return t.smallModelMode != nil && t.smallModelMode() }

const smallContextBytes = 10000

var contextSections = []string{"working_memory", "foundation_memory", "planning_memory", "selected_memory", "episodic_memory", "reference_pack"}

var contextPriority = []string{
	"working_memory.workbench_policy", "working_memory.user_rules", "working_memory.rewrite_brief",
	"working_memory.current_chapter_outline", "working_memory.chapter_contract", "working_memory.chapter_draft",
	"foundation_memory.foundation_status", "progress_status", "planning_memory.outline_detail",
	"working_memory.initial_brief", "working_memory.chapter_plan", "working_memory.previous_tail",
	"working_memory.following_chapter_opening", "working_memory.finale", "working_memory.foreshadow_setup_quotes",
	"world_rules", "foundation_memory.book", "book", "working_memory.next_chapter_outline",
	"planning_memory.compass", "planning_memory.completion_signals", "planning_memory.layered_outline",
	"planning_memory.outline", "reference_pack.style_rules", "working_memory.style_references", "planning_memory.style_references",
}

func smallContextView(result map[string]any, field string, offset int) (json.RawMessage, error) {
	if offset < 0 || offset > 0 && field == "" {
		return nil, fmt.Errorf("offset 需要配合 field，并须大于等于零")
	}
	fields := map[string]any{}
	for key, value := range result {
		if section, ok := value.(map[string]any); ok && slices.Contains(contextSections, key) {
			for name, item := range section {
				fields[key+"."+name] = item
			}
		} else {
			fields[key] = value
		}
	}
	if field != "" {
		value, ok := fields[field]
		if !ok {
			return nil, fmt.Errorf("未找到上下文字段 %q，请按概览返回的字段名读取", field)
		}
		raw, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		content := string(raw)
		if plain, ok := value.(string); ok {
			content = plain
		}
		runes := []rune(content)
		if offset > len(runes) {
			return nil, fmt.Errorf("offset 超出字段长度 %d", len(runes))
		}
		end := offset + min(2000, len(runes)-offset)
		page := map[string]any{"field": field, "offset": offset, "text": string(runes[offset:end])}
		if end < len(runes) {
			page["next_offset"] = end
		}
		return json.Marshal(page)
	}

	// Keep whole values and existing JSON paths. List skipped fields so the
	// worker can inspect the complete artifact before making a decision.
	var order []string
	for name := range fields {
		order = append(order, name)
	}
	sort.Strings(order)
	order = append(slices.Clone(contextPriority), order...)
	view := map[string]any{}
	remaining := smallContextBytes - 1200 // leave space for the manifest and section keys
	var omitted []string
	for _, path := range order {
		value, ok := fields[path]
		if !ok {
			continue
		}
		delete(fields, path)
		raw, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		size := len(raw) + len(path) + 6
		if size > remaining || path == "reference_pack.references" || path == "premise_sections" || path == "foundation_memory.premise_sections" {
			omitted = append(omitted, path)
			continue
		}
		section, key, nested := strings.Cut(path, ".")
		if nested {
			group, ok := view[section].(map[string]any)
			if !ok {
				group = map[string]any{}
				view[section] = group
			}
			group[key] = value
		} else {
			view[path] = value
		}
		remaining -= size
	}
	if len(omitted) > 0 {
		view["available_fields"] = omitted
	}
	return json.Marshal(view)
}
