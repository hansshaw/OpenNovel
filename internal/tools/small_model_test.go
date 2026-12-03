package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/hansshaw/OpenNovel/internal/domain"
	"github.com/hansshaw/OpenNovel/internal/store"
)

func TestOutlineBatchesPublishOnlyTheCompletePlan(t *testing.T) {
	for _, layered := range []bool{false, true} {
		t.Run(fmt.Sprintf("layered=%t", layered), func(t *testing.T) {
			st := store.NewStore(t.TempDir())
			if err := st.Init(); err != nil {
				t.Fatal(err)
			}
			original := []domain.OutlineEntry{{Title: "原目录", CoreEvent: "原事件", Hook: "原钩子"}}
			if _, err := st.ReplaceFlatOutline(original); err != nil {
				t.Fatal(err)
			}
			if err := st.RunMeta.SetTargetChapters(5); err != nil {
				t.Fatal(err)
			}
			tool := NewOutlineBatchTool(st, layered)
			send := func(start, total, count int, volume, arc string) (json.RawMessage, error) {
				b := outlineBatch{Start: start, Total: total, VolumeTitle: volume, VolumeTheme: "主题", ArcTitle: arc, ArcGoal: "目标"}
				for i := 0; i < count; i++ {
					b.Chapters = append(b.Chapters, domain.OutlineEntry{Title: fmt.Sprintf("第%d章", start+i), CoreEvent: "事件", Hook: "疑问", Scenes: []string{"场景"}})
				}
				raw, err := json.Marshal(b)
				if err != nil {
					t.Fatal(err)
				}
				return tool.Execute(context.Background(), raw)
			}
			if _, err := send(1, 4, 2, "上卷", "开场"); err == nil {
				t.Fatal("accepted a different project target")
			}
			if _, err := send(1, 5, 2, "上卷", "开场"); err != nil {
				t.Fatal(err)
			}
			if _, err := send(1, 5, 2, "上卷", "开场"); err == nil {
				t.Fatal("duplicate batch advanced the cursor")
			}
			if _, err := send(4, 5, 2, "下卷", "收官"); err == nil {
				t.Fatal("accepted a chapter gap")
			}
			if _, err := send(3, 5, 1, "上卷", "开场"); err != nil {
				t.Fatal(err)
			}
			entries, err := st.Outline.LoadOutlineView()
			if err != nil || len(entries) != 1 || entries[0].Title != "原目录" {
				t.Fatalf("staging changed active outline: %v %v", entries, err)
			}
			result, err := send(4, 5, 2, "下卷", "收官")
			if err != nil || !strings.Contains(string(result), `"target_met":true`) {
				t.Fatalf("commit: %s %v", result, err)
			}
			entries, err = st.Outline.LoadOutlineView()
			if err != nil || len(entries) != 5 || entries[4].Chapter != 5 {
				t.Fatalf("full outline: %v %v", entries, err)
			}
			if layered {
				volumes, err := st.Outline.LoadLayeredOutline()
				if err != nil || len(volumes) != 2 || !volumes[1].Final || len(volumes[0].Arcs) != 1 || len(volumes[0].Arcs[0].Chapters) != 3 {
					t.Fatalf("layered plan %v %v", volumes, err)
				}
			}
		})
	}
}

func TestSmallContextPagesPreserveOversizedFields(t *testing.T) {
	long := strings.Repeat("用户原始要求、🌊\n", 1000)
	view := map[string]any{"working_memory": map[string]any{"initial_brief": long, "current_chapter_outline": "已确认目标"}, "reference_pack": map[string]any{"references": strings.Repeat("指南", 20000)}}
	raw, err := smallContextView(view, "", 0)
	if err != nil || len(raw) > smallContextBytes || !strings.Contains(string(raw), "已确认目标") {
		t.Fatalf("overview: %s %v", raw, err)
	}
	var overview struct {
		Available []string `json:"available_fields"`
	}
	if err := json.Unmarshal(raw, &overview); err != nil || !slices.Contains(overview.Available, "working_memory.initial_brief") {
		t.Fatalf("missing paging handle: %s %v", raw, err)
	}
	var joined strings.Builder
	for offset := 0; ; {
		raw, err := smallContextView(view, "working_memory.initial_brief", offset)
		if err != nil {
			t.Fatal(err)
		}
		var page struct {
			Text string
			Next int `json:"next_offset"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			t.Fatal(err)
		}
		joined.WriteString(page.Text)
		if page.Next == 0 {
			break
		}
		if page.Next <= offset {
			t.Fatal("page did not advance")
		}
		offset = page.Next
	}
	if joined.String() != long {
		t.Fatal("paging lost source text")
	}
}

func TestSmallModelChapterPagingRetainsTheWholeManuscript(t *testing.T) {
	st := store.NewStore(t.TempDir())
	text := strings.Repeat("段落🌊\n", 1200)
	if err := st.Drafts.SaveDraft(1, text); err != nil {
		t.Fatal(err)
	}
	read := NewReadChapterTool(st)
	whole, err := read.Execute(context.Background(), json.RawMessage(`{"chapter":1,"source":"draft"}`))
	if err != nil {
		t.Fatal(err)
	}
	var source struct{ Content string }
	if err := json.Unmarshal(whole, &source); err != nil || source.Content != text {
		t.Fatal("default read must return entire draft", err)
	}
	read = read.WithPaging()
	var joined strings.Builder
	for offset := 0; ; {
		raw, err := read.Execute(context.Background(), json.RawMessage(fmt.Sprintf(`{"chapter":1,"source":"draft","offset":%d}`, offset)))
		if err != nil {
			t.Fatal(err)
		}
		var page struct {
			Content string
			Next    int `json:"next_offset"`
		}
		if err := json.Unmarshal(raw, &page); err != nil || len([]rune(page.Content)) > 2400 {
			t.Fatal("invalid manuscript page", err)
		}
		joined.WriteString(page.Content)
		if page.Next == 0 {
			break
		}
		offset = page.Next
	}
	if joined.String() != text {
		t.Fatal("paged draft differs from original")
	}
}
