package host

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/hansshaw/OpenNovel/assets"
	"github.com/hansshaw/OpenNovel/internal/bootstrap"
	"github.com/hansshaw/OpenNovel/internal/domain"
	"github.com/hansshaw/OpenNovel/internal/revision"
	"github.com/hansshaw/OpenNovel/internal/tools"
	"github.com/voocel/agentcore"
)

type chapterCandidateModel struct {
	fn    func([]agentcore.Message) ([]agentcore.StreamEvent, error)
	calls int
}

func (m *chapterCandidateModel) Generate(context.Context, []agentcore.Message, []agentcore.ToolSpec, ...agentcore.CallOption) (*agentcore.LLMResponse, error) {
	return nil, fmt.Errorf("must stream")
}
func (m *chapterCandidateModel) SupportsTools() bool { return false }
func (m *chapterCandidateModel) GenerateStream(_ context.Context, messages []agentcore.Message, specs []agentcore.ToolSpec, _ ...agentcore.CallOption) (<-chan agentcore.StreamEvent, error) {
	if len(specs) > 0 {
		return nil, fmt.Errorf("candidate must have no mutating tools")
	}
	m.calls++
	events, err := m.fn(messages)
	if err != nil {
		return nil, err
	}
	out := make(chan agentcore.StreamEvent, len(events))
	for _, event := range events {
		out <- event
	}
	close(out)
	return out, nil
}

func candidateDone(text string) agentcore.StreamEvent {
	return agentcore.StreamEvent{Type: agentcore.StreamEventDone, Message: agentcore.Message{Role: agentcore.RoleAssistant, StopReason: agentcore.StopReasonStop, Content: []agentcore.ContentBlock{agentcore.TextBlock(text)}}}
}

func chapterVersionHost(t *testing.T, model *chapterCandidateModel) *Host {
	t.Helper()
	h := workbenchRevisionHost(t)
	h.models = &bootstrap.ModelSet{Default: bootstrap.NewSwappableModel("test", "writer", model, nil)}
	h.bundle = assets.Load("default", assets.LoadOptions{})
	h.styleStats = tools.NewStyleStatsIndex(h.store)
	h.cfg.Style = "default"
	for _, err := range []error{
		h.store.Book.Save(domain.BookMetadata{Title: "故事", Synopsis: "简介"}),
		h.store.Outline.SavePremise("主角不能更换身份"),
		h.store.Outline.SaveOutline([]domain.OutlineEntry{{Chapter: 1, Title: "一", CoreEvent: "最新人工规划", Hook: "疑问"}, {Chapter: 2, Title: "二", CoreEvent: "见面", Hook: "转折"}}),
		h.store.Characters.Save(nil), h.store.World.SaveWorldRules(nil),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	for chapter := 1; chapter <= 2; chapter++ {
		text := fmt.Sprintf("原稿%d", chapter)
		if err := h.store.Drafts.SaveFinalChapter(chapter, text); err != nil {
			t.Fatal(err)
		}
		if _, err := h.store.ChapterRecords.Accept(chapter, domain.ChapterOriginGenerated, text, domain.ChapterFacts{Title: fmt.Sprintf("章%d", chapter)}, domain.StyleDelta{}); err != nil {
			t.Fatal(err)
		}
		if err := h.store.Progress.MarkChapterComplete(chapter, domain.WordCount(text), "", ""); err != nil {
			t.Fatal(err)
		}
	}
	fp, err := h.store.PlanningFingerprint()
	if err != nil {
		t.Fatal(err)
	}
	foundation, err := h.store.FoundationFingerprint()
	if err != nil {
		t.Fatal(err)
	}
	if err := h.store.RunMeta.UpdateWorkbench(func(w *domain.WorkbenchControl) error {
		w.ApprovedFingerprint = fp
		w.ApprovedFoundationFingerprint = foundation
		w.AcceptedChapter = 2
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return h
}

func TestBatchChapterRewriteProducesCandidatesWithoutReplacingConfirmedOriginals(t *testing.T) {
	model := &chapterCandidateModel{fn: func(messages []agentcore.Message) ([]agentcore.StreamEvent, error) {
		if !strings.Contains(messages[1].TextContent(), "最新人工规划") {
			t.Fatal("saved planning was not used")
		}
		return []agentcore.StreamEvent{{Type: agentcore.StreamEventTextDelta, Delta: "旧预览"}, candidateDone("完整重写正文")}, nil
	}}
	h := chapterVersionHost(t, model)
	versions, err := h.RewriteWorkbenchChapters(context.Background(), []int{2, 1}, "保持主角，语气更克制", false)
	if err != nil || len(versions) != 2 || model.calls != 2 {
		t.Fatal(versions, err, model.calls)
	}
	for chapter := 1; chapter <= 2; chapter++ {
		current, _ := h.store.Drafts.LoadChapterText(chapter)
		if current != fmt.Sprintf("原稿%d", chapter) {
			t.Fatal("original replaced", current)
		}
		items, _ := h.store.ChapterVersions.List(chapter, current)
		if len(items) != 2 || items[1].Number != 2 || items[1].Content != "完整重写正文" || items[1].Active || !items[0].Active {
			t.Fatal(items)
		}
	}
	changes, err := revision.Scan(h.store)
	if err != nil || len(changes) != 0 {
		t.Fatal("candidate polluted accepted facts", changes, err)
	}
	meta, _ := h.store.RunMeta.Load()
	if len(meta.Workbench.Feedback) != 2 || meta.Workbench.AcceptedChapter != 2 {
		t.Fatal(meta.Workbench)
	}
}

func TestCandidateRewriteKeepsStoryAndUserReferencesWithoutFullChapterTutorials(t *testing.T) {
	var request struct {
		Original    string         `json:"original_content"`
		Instruction string         `json:"instruction"`
		Context     map[string]any `json:"novel_context"`
	}
	var system string
	model := &chapterCandidateModel{fn: func(messages []agentcore.Message) ([]agentcore.StreamEvent, error) {
		system = messages[0].TextContent()
		if err := json.Unmarshal([]byte(messages[1].TextContent()), &request); err != nil {
			t.Fatal(err)
		}
		return []agentcore.StreamEvent{candidateDone("完成的候选正文")}, nil
	}}
	h := chapterVersionHost(t, model)
	dir := t.TempDir()
	for name, value := range map[string]string{
		"voice.md": "本书作者要求保留方言", "anti-ai-tone.md": "本书禁用的修辞",
		"styles/fantasy.md": "本书幻想文风", "genres/fantasy/style-references.md": "本书替换的题材参考",
	} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	h.bundle = assets.Load("fantasy", assets.LoadOptions{BookStyleDir: dir})
	h.bundle.References.ChapterGuide += "\n自定义章法补充"
	h.cfg.Style = "fantasy"
	h.cfg.RoleDirectives = map[string]string{"writer": "项目作者指令"}
	const instruction = "仅改第一句，用十个字写出停顿"
	if _, err := h.RewriteWorkbenchChapters(t.Context(), []int{1}, instruction, false); err != nil {
		t.Fatal(err)
	}
	if request.Original != "原稿1" || request.Instruction != instruction {
		t.Fatal("lost manuscript or user's exact edit instruction")
	}
	for _, phrase := range []string{"字数和局部修改优先", "其余正文原样保留", "本书作者要求保留方言", "本书幻想文风", "项目作者指令"} {
		if !strings.Contains(system, phrase) {
			t.Errorf("missing %q in system prompt", phrase)
		}
	}
	normalTool := tools.NewContextTool(h.store, h.bundle.References, h.cfg.Style, h.styleStats, h.cfg.StyleReferenceProfiles)
	raw, err := normalTool.Execute(t.Context(), json.RawMessage(`{"chapter":1}`))
	if err != nil {
		t.Fatal(err)
	}
	var normal map[string]any
	if err := json.Unmarshal(raw, &normal); err != nil {
		t.Fatal(err)
	}
	candidatePack := request.Context["reference_pack"].(map[string]any)
	normalPack := normal["reference_pack"].(map[string]any)
	selected := candidatePack["references"].(map[string]any)
	full := normalPack["references"].(map[string]any)
	for _, name := range []string{"quality_checklist", "hook_techniques", "dialogue_writing", "chapter_template", "content_expansion", "consistency"} {
		if _, ok := selected[name]; ok || full[name] == nil {
			t.Errorf("wrong rewrite or normal selection for %q", name)
		}
	}
	for _, name := range []string{"anti_ai_tone", "style_reference", "chapter_guide"} {
		if selected[name] == nil || selected[name] != full[name] {
			t.Errorf("custom %s changed or missing", name)
		}
	}
	if !strings.Contains(selected["anti_ai_tone"].(string), "本书禁用的修辞") || selected["style_reference"] != "本书替换的题材参考" {
		t.Fatal("lost book-level overrides")
	}
	delete(normalPack, "references")
	delete(candidatePack, "references")
	delete(normal, "_loading_summary")
	delete(request.Context, "_loading_summary")
	if !reflect.DeepEqual(normal, request.Context) {
		t.Fatal("rewrite selection changed story facts, user rules or other chapter memory")
	}
}

func TestBatchAutoApplyWaitsForAllCandidatesAndRequiresFactSync(t *testing.T) {
	var h *Host
	model := &chapterCandidateModel{fn: func([]agentcore.Message) ([]agentcore.StreamEvent, error) {
		for chapter := 1; chapter <= 2; chapter++ {
			current, _ := h.store.Drafts.LoadChapterText(chapter)
			if current != fmt.Sprintf("原稿%d", chapter) {
				t.Fatal("autoApply wrote before all candidates completed")
			}
		}
		return []agentcore.StreamEvent{candidateDone("修改后的正文")}, nil
	}}
	h = chapterVersionHost(t, model)
	versions, err := h.RewriteWorkbenchChapters(context.Background(), []int{1, 2}, "重写明确选择的两章", true)
	if err != nil || len(versions) != 2 || !versions[0].Active || !versions[1].Active {
		t.Fatal(versions, err)
	}
	changes, err := revision.Scan(h.store)
	if err != nil || len(changes) != 2 {
		t.Fatal(changes, err)
	}
	if err := h.requireCleanChapters(); err == nil {
		t.Fatal("generation must be blocked until facts are synced")
	}
}

func TestCandidateStreamRejectsPartialAndLengthButUsesAuthoritativeDone(t *testing.T) {
	for _, test := range []struct {
		name      string
		events    []agentcore.StreamEvent
		wantError bool
	}{
		{"partial", []agentcore.StreamEvent{{Type: agentcore.StreamEventTextDelta, Delta: "半章"}}, true},
		{"length", []agentcore.StreamEvent{{Type: agentcore.StreamEventDone, Message: agentcore.Message{Role: agentcore.RoleAssistant, StopReason: agentcore.StopReasonLength, Content: []agentcore.ContentBlock{agentcore.TextBlock("半章")}}}}, true},
		{"complete", []agentcore.StreamEvent{{Type: agentcore.StreamEventTextDelta, Delta: "过期预览"}, candidateDone("完整正文")}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			model := &chapterCandidateModel{fn: func([]agentcore.Message) ([]agentcore.StreamEvent, error) { return test.events, nil }}
			message, err := streamChapterCandidate(context.Background(), model, nil, nil)
			if (err != nil) != test.wantError {
				t.Fatal(message, err)
			}
			if !test.wantError && message.TextContent() != "完整正文" {
				t.Fatal(message)
			}
		})
	}
}

func TestBatchRewriteValidatesAllSelectedChaptersBeforeAnyModelRequest(t *testing.T) {
	model := &chapterCandidateModel{fn: func([]agentcore.Message) ([]agentcore.StreamEvent, error) {
		return []agentcore.StreamEvent{candidateDone("new")}, nil
	}}
	h := chapterVersionHost(t, model)
	for _, chapters := range [][]int{{1, 1}, {1, 3}, {0}, nil} {
		if _, err := h.RewriteWorkbenchChapters(context.Background(), chapters, "重写", false); err == nil {
			t.Fatal("invalid batch accepted", chapters)
		}
	}
	if model.calls != 0 {
		t.Fatal("invalid batch called model")
	}
	if err := h.store.RunMeta.UpdateWorkbench(func(w *domain.WorkbenchControl) error { w.ApprovedFingerprint = "old"; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := h.RewriteWorkbenchChapters(context.Background(), []int{1}, "重写", false); err == nil {
		t.Fatal("unapproved planning accepted")
	}
	if model.calls != 0 {
		t.Fatal("unapproved plan called model")
	}
}

func TestBatchEOFOrCancellationNeverAutoAppliesEarlierCandidates(t *testing.T) {
	for _, cancelSecond := range []bool{false, true} {
		t.Run(fmt.Sprintf("cancel=%t", cancelSecond), func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			calls := 0
			model := &chapterCandidateModel{fn: func([]agentcore.Message) ([]agentcore.StreamEvent, error) {
				calls++
				if calls == 1 {
					return []agentcore.StreamEvent{candidateDone("第一章完整候选")}, nil
				}
				if cancelSecond {
					cancel()
				}
				return []agentcore.StreamEvent{{Type: agentcore.StreamEventTextDelta, Delta: "第二章中断的半稿"}}, nil
			}}
			h := chapterVersionHost(t, model)
			versions, err := h.RewriteWorkbenchChapters(ctx, []int{1, 2}, "两章重写", true)
			if err == nil || len(versions) != 1 || versions[0].Active {
				t.Fatal(versions, err)
			}
			for chapter := 1; chapter <= 2; chapter++ {
				text, _ := h.store.Drafts.LoadChapterText(chapter)
				if text != fmt.Sprintf("原稿%d", chapter) {
					t.Fatal("failed batch applied partial output", text)
				}
				items, _ := h.store.ChapterVersions.List(chapter, text)
				want := 1
				if chapter == 1 {
					want = 2
				}
				if len(items) != want {
					t.Fatal("published incomplete chapter", items)
				}
			}
		})
	}
}

func TestBatchAutoApplyReportsAlreadyAppliedVersionsOnAConflictingLaterChapter(t *testing.T) {
	var h *Host
	calls := 0
	model := &chapterCandidateModel{fn: func([]agentcore.Message) ([]agentcore.StreamEvent, error) {
		calls++
		if calls == 2 {
			if err := h.store.Drafts.SaveFinalChapter(2, "用户外部编辑不能丢失"); err != nil {
				t.Fatal(err)
			}
		}
		return []agentcore.StreamEvent{candidateDone("完整新稿")}, nil
	}}
	h = chapterVersionHost(t, model)
	versions, err := h.RewriteWorkbenchChapters(context.Background(), []int{1, 2}, "重写", true)
	if err == nil || len(versions) != 2 || !versions[0].Active || versions[1].Active || !strings.Contains(err.Error(), "第 2 章自动覆盖失败") {
		t.Fatal(versions, err)
	}
	text, _ := h.store.Drafts.LoadChapterText(2)
	if text != "用户外部编辑不能丢失" {
		t.Fatal("external edit overwritten", text)
	}
}

func TestSelectionRewritePreservesExactUnselectedBytesAndUsesCandidateWorkflow(t *testing.T) {
	const source = "\ufeff门外\r\n  风😀又起。\r结尾\r\n"
	const prefix = "\ufeff门外\r\n  风"
	const suffix = "起。\r结尾\r\n"
	for _, autoApply := range []bool{false, true} {
		t.Run(fmt.Sprintf("auto=%t", autoApply), func(t *testing.T) {
			model := &chapterCandidateModel{fn: func(messages []agentcore.Message) ([]agentcore.StreamEvent, error) {
				var request struct {
					Original  *string           `json:"original_content"`
					Selection map[string]string `json:"selection"`
				}
				if err := json.Unmarshal([]byte(messages[1].TextContent()), &request); err != nil {
					t.Fatal(err)
				}
				if request.Original != nil || request.Selection["text"] != "😀又" || request.Selection["before"] != prefix || request.Selection["after"] != suffix {
					t.Fatalf("wrong selection or neighbors %#v", request)
				}
				return []agentcore.StreamEvent{candidateDone(`{"replacement":"  再\n"}`)}, nil
			}}
			h := chapterVersionHost(t, model)
			if err := h.store.Drafts.SaveFinalChapter(1, source); err != nil {
				t.Fatal(err)
			}
			if _, err := h.store.ChapterRecords.Accept(1, domain.ChapterOriginGenerated, source, domain.ChapterFacts{Title: "一"}, domain.StyleDelta{}); err != nil {
				t.Fatal(err)
			}
			selection := domain.ChapterSelection{Chapter: 1, BaseHash: domain.ChapterSourceSHA256(source), Start: 7, End: 10}
			versions, err := h.RewriteWorkbenchSelection(t.Context(), selection, "只改选中文字", autoApply)
			want := prefix + "  再\n" + suffix
			if err != nil || len(versions) != 1 || versions[0].Content != want || versions[0].Kind != "selection" || versions[0].Selection == nil || *versions[0].Selection != selection || versions[0].Active != autoApply {
				t.Fatal(versions, err)
			}
			current, err := h.store.Drafts.LoadChapterText(1)
			if !autoApply {
				if err != nil || current != source {
					t.Fatal("changed original", current, err)
				}
				if _, err := h.ApplyWorkbenchChapterVersion(t.Context(), 1, versions[0].ID, domain.ChapterContentSHA256(source)); err != nil {
					t.Fatal(err)
				}
				current, err = h.store.Drafts.LoadChapterText(1)
			}
			if err != nil || current != want || h.requireCleanChapters() == nil {
				t.Fatal("expected adopted candidate and fact sync", current, err)
			}
		})
	}
}

func TestSelectionRewriteRejectsStaleInvalidAndIncompleteResults(t *testing.T) {
	for _, mode := range []string{"stale", "outside", "pending", "bad-json", "wrong-key", "null", "length", "drift-during", "pending-during"} {
		t.Run(mode, func(t *testing.T) {
			var h *Host
			model := &chapterCandidateModel{fn: func([]agentcore.Message) ([]agentcore.StreamEvent, error) {
				switch mode {
				case "bad-json":
					return []agentcore.StreamEvent{candidateDone("整章全文")}, nil
				case "wrong-key":
					return []agentcore.StreamEvent{candidateDone(`{"content":"改写"}`)}, nil
				case "null":
					return []agentcore.StreamEvent{candidateDone(`{"replacement":null}`)}, nil
				case "length":
					event := candidateDone(`{"replacement":"改"`)
					event.Message.StopReason = agentcore.StopReasonLength
					return []agentcore.StreamEvent{event}, nil
				case "drift-during":
					if err := h.store.Drafts.SaveFinalChapter(1, "\ufeff原稿1"); err != nil {
						t.Fatal(err)
					}
				case "pending-during":
					if err := h.store.Signals.SavePendingCommit(domain.PendingCommit{Chapter: 1, Stage: domain.CommitStageStarted}); err != nil {
						t.Fatal(err)
					}
				}
				return []agentcore.StreamEvent{candidateDone(`{"replacement":"改写"}`)}, nil
			}}
			h = chapterVersionHost(t, model)
			selection := domain.ChapterSelection{Chapter: 1, BaseHash: domain.ChapterSourceSHA256("原稿1"), Start: 1, End: 2}
			switch mode {
			case "stale":
				selection.BaseHash = domain.ChapterSourceSHA256("旧稿")
			case "outside":
				selection.End = 100
			case "pending":
				if err := h.store.Signals.SavePendingCommit(domain.PendingCommit{Chapter: 1, Stage: domain.CommitStageStarted}); err != nil {
					t.Fatal(err)
				}
			}
			if versions, err := h.RewriteWorkbenchSelection(t.Context(), selection, "改一段", true); err == nil || len(versions) != 0 {
				t.Fatal(versions, err)
			}
			wantCalls := 1
			if mode == "stale" || mode == "outside" || mode == "pending" {
				wantCalls = 0
			}
			if model.calls != wantCalls {
				t.Fatalf("calls %d, want %d", model.calls, wantCalls)
			}
			items, err := h.store.ChapterVersions.List(1, "原稿1")
			if err != nil || len(items) > 1 || len(items) == 1 && items[0].Kind != "original" {
				t.Fatal("published invalid selection", items, err)
			}
		})
	}
}

func TestDelayedSelectionApplyRequiresOriginalRawBytes(t *testing.T) {
	h := chapterVersionHost(t, &chapterCandidateModel{fn: func([]agentcore.Message) ([]agentcore.StreamEvent, error) {
		return []agentcore.StreamEvent{candidateDone(`{"replacement":"新"}`)}, nil
	}})
	selection := domain.ChapterSelection{Chapter: 1, BaseHash: domain.ChapterSourceSHA256("原稿1"), Start: 1, End: 2}
	versions, err := h.RewriteWorkbenchSelection(t.Context(), selection, "改一段", false)
	if err != nil || len(versions) != 1 {
		t.Fatal(versions, err)
	}
	const changed = "\ufeff原稿1"
	if err := h.store.Drafts.SaveFinalChapter(1, changed); err != nil {
		t.Fatal(err)
	}
	if _, err := h.ApplyWorkbenchChapterVersion(t.Context(), 1, versions[0].ID, domain.ChapterContentSHA256(changed)); err == nil {
		t.Fatal("stale candidate applied after reload")
	}
	if got, err := h.store.Drafts.LoadChapterText(1); err != nil || got != changed {
		t.Fatal("overwrote author's changes", got, err)
	}
}

func TestSmallModelRewriteAssemblesOnlyCompleteParts(t *testing.T) {
	source := strings.Repeat("第一行。\n第二行。\n", 700)
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprint(fail), func(t *testing.T) {
			var seen strings.Builder
			model := &chapterCandidateModel{fn: func(messages []agentcore.Message) ([]agentcore.StreamEvent, error) {
				var in struct {
					Part      int
					Parts     int
					Selection map[string]string
					Original  string `json:"original_content"`
				}
				if err := json.Unmarshal([]byte(messages[1].TextContent()), &in); err != nil {
					t.Fatal(err)
				}
				if in.Parts < 2 || in.Original != "" || len([]rune(in.Selection["text"])) > 1800 || in.Part > 1 && in.Selection["before"] == "" {
					t.Fatal(in)
				}
				seen.WriteString(in.Selection["text"])
				if fail && in.Part == 2 {
					return []agentcore.StreamEvent{{Type: agentcore.StreamEventTextDelta, Delta: "半段"}}, nil
				}
				body, _ := json.Marshal(map[string]string{"replacement": strings.ReplaceAll(in.Selection["text"], "行", "段")})
				return []agentcore.StreamEvent{candidateDone(string(body))}, nil
			}}
			h := chapterVersionHost(t, model)
			h.cfg.SmallModelMode = true
			if err := h.store.Drafts.SaveFinalChapter(1, source); err != nil {
				t.Fatal(err)
			}
			if _, err := h.store.ChapterRecords.Accept(1, domain.ChapterOriginGenerated, source, domain.ChapterFacts{Title: "章1"}, domain.StyleDelta{}); err != nil {
				t.Fatal(err)
			}
			versions, err := h.RewriteWorkbenchChapters(t.Context(), []int{1}, "把行改为段", false)
			if fail {
				if err == nil || len(versions) != 0 || model.calls != 2 {
					t.Fatal(versions, err)
				}
				items, err := h.store.ChapterVersions.List(1, source)
				if err != nil || len(items) != 1 {
					t.Fatal(items, err)
				}
				return
			}
			if err != nil || len(versions) != 1 {
				t.Fatal(err)
			}
			if seen.String() != source || strings.TrimSpace(versions[0].Content) != strings.TrimSpace(strings.ReplaceAll(source, "行", "段")) {
				t.Fatal("lost source or candidate text across a boundary")
			}
		})
	}
}
