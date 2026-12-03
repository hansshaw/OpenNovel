package tools

import "encoding/json"

// A candidate rewrite has no tools to retrieve omitted fields. Keep its
// instructions intact even when they exceed the worker's overview budget;
// the request boundary checks these together with the writer directive,
// manuscript segment and requested output against the actual model window.
func smallRewriteContext(full map[string]any) (json.RawMessage, error) {
	view := map[string]any{}
	for _, key := range []string{"world_rules", "_warnings"} {
		if value, ok := full[key]; ok {
			view[key] = value
		}
	}
	for section, keys := range map[string][]string{
		"working_memory": {"user_rules", "current_chapter_outline", "chapter_contract", "rewrite_brief", "finale", "previous_tail", "following_chapter_opening", "style_references", "style_reference_policy"},
		"reference_pack": {"author_revision_style", "style_rules", "references"},
	} {
		values, _ := full[section].(map[string]any)
		selected := map[string]any{}
		for _, key := range keys {
			if value, ok := values[key]; ok {
				selected[key] = value
			}
		}
		if len(selected) > 0 {
			view[section] = selected
		}
	}
	raw, err := json.Marshal(view)
	if err != nil {
		return nil, err
	}
	remaining := smallContextBytes - len(raw)
	for _, item := range [][2]string{
		{"working_memory", "foreshadow_setup_quotes"}, {"working_memory", "next_chapter_outline"},
		{"working_memory", "simulation_profile"}, {"working_memory", "recent_summaries"},
		{"selected_memory", "story_threads"}, {"episodic_memory", "character_snapshots"},
	} {
		values, _ := full[item[0]].(map[string]any)
		value, ok := values[item[1]]
		if !ok || remaining <= 0 {
			continue
		}
		data, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		size := len(data) + len(item[0]) + len(item[1]) + 9
		if size > remaining {
			continue
		}
		section, _ := view[item[0]].(map[string]any)
		if section == nil {
			section = map[string]any{}
			view[item[0]] = section
		}
		section[item[1]] = value
		remaining -= size
	}
	return json.Marshal(view)
}
