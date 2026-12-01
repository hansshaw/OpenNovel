package host

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hansshaw/OpenNovel/internal/bootstrap"
	"github.com/hansshaw/OpenNovel/internal/domain"
	"github.com/hansshaw/OpenNovel/internal/tools"
	"github.com/voocel/agentcore"
)

func (h *Host) beginChapterVersionOperation(ctx context.Context, action string) (context.Context, func(), error) {
	if err := h.acquireExclusive(action); err != nil {
		return nil, nil, err
	}
	h.mu.Lock()
	if h.closing {
		h.exclusive = ""
		h.mu.Unlock()
		return nil, nil, fmt.Errorf("工作台正在关闭")
	}
	ctx, cancel := context.WithCancel(ctx)
	h.exclusiveCancel = cancel
	h.asyncWG.Add(1)
	h.mu.Unlock()
	return ctx, func() { h.releaseExclusive(); h.asyncWG.Done() }, nil
}

// SaveWorkbenchChapterContent keeps both manuscripts and saves immediately,
// without a model dependency. Existing revision-sync gates subsequent writing.
func (h *Host) SaveWorkbenchChapterContent(ctx context.Context, chapter int, title, content, expectedSHA string) (domain.ChapterVersion, error) {
	ctx, done, err := h.beginChapterVersionOperation(ctx, "保存章节正文")
	if err != nil {
		return domain.ChapterVersion{}, err
	}
	defer done()
	if err := ctx.Err(); err != nil {
		return domain.ChapterVersion{}, err
	}
	if err := h.requireNoPendingChapterTransaction(); err != nil {
		return domain.ChapterVersion{}, err
	}
	return h.store.ChapterVersions.SaveManual(chapter, title, content, expectedSHA)
}

func (h *Host) ApplyWorkbenchChapterVersion(ctx context.Context, chapter int, id, expectedSHA string) (domain.ChapterVersion, error) {
	ctx, done, err := h.beginChapterVersionOperation(ctx, "应用章节版本")
	if err != nil {
		return domain.ChapterVersion{}, err
	}
	defer done()
	if err := ctx.Err(); err != nil {
		return domain.ChapterVersion{}, err
	}
	if err := h.requireNoPendingChapterTransaction(); err != nil {
		return domain.ChapterVersion{}, err
	}
	return h.store.ChapterVersions.Apply(chapter, id, expectedSHA)
}

func (h *Host) requireNoPendingChapterTransaction() error {
	if pending, err := h.store.Signals.LoadPendingCommit(); err != nil {
		return err
	} else if pending != nil {
		return fmt.Errorf("章节提交尚未完成，请先恢复任务")
	}
	if pending, err := h.store.Revisions.LoadPending(); err != nil {
		return err
	} else if pending != nil {
		return fmt.Errorf("修订同步尚未完成，请先同步修订")
	}
	return nil
}

// RewriteWorkbenchChapters uses the writer's configured streaming client and
// current novel_context, but provides no mutating tools. A model can only return
// a candidate manuscript. The original files, acceptance records and progress
// stay unchanged unless the user explicitly selected autoApply.
func (h *Host) RewriteWorkbenchChapters(ctx context.Context, chapters []int, instruction string, autoApply bool) ([]domain.ChapterVersion, error) {
	return h.rewriteWorkbenchChapters(ctx, chapters, instruction, autoApply, nil)
}

func (h *Host) RewriteWorkbenchSelection(ctx context.Context, selection domain.ChapterSelection, instruction string, autoApply bool) ([]domain.ChapterVersion, error) {
	return h.rewriteWorkbenchChapters(ctx, []int{selection.Chapter}, instruction, autoApply, &selection)
}

func (h *Host) rewriteWorkbenchChapters(ctx context.Context, chapters []int, instruction string, autoApply bool, selection *domain.ChapterSelection) ([]domain.ChapterVersion, error) {
	ctx, done, err := h.beginChapterVersionOperation(ctx, "批量重写章节")
	if err != nil {
		return nil, err
	}
	defer done()
	if err := h.budget.Refuse(); err != nil {
		return nil, err
	}
	if err := h.requireNoPendingChapterTransaction(); err != nil {
		return nil, err
	}
	if err := h.requireCleanChapters(); err != nil {
		return nil, err
	}
	instruction = strings.TrimSpace(instruction)
	if instruction == "" || len(instruction) > 64<<10 {
		return nil, fmt.Errorf("请填写 1–65536 字节的明确重写指令")
	}
	if len(chapters) == 0 || len(chapters) > 100 {
		return nil, fmt.Errorf("每批请选择 1–100 个已完成章节")
	}
	chapters = slices.Clone(chapters)
	slices.Sort(chapters)
	progress, err := h.store.Progress.Load()
	if err != nil {
		return nil, err
	}
	if progress == nil || len(progress.PendingRewrites) > 0 {
		return nil, fmt.Errorf("请先完成当前章节任务")
	}
	fingerprint, err := h.store.PlanningFingerprint()
	if err != nil {
		return nil, err
	}
	meta, err := h.store.RunMeta.Load()
	if err != nil {
		return nil, err
	}
	if meta == nil || meta.Workbench == nil || meta.Workbench.ApprovedFingerprint != fingerprint || meta.Workbench.PlanningRevisionPending {
		return nil, fmt.Errorf("请先完成当前规划审查并确认目录")
	}
	if foundation, err := currentFoundationFingerprint(h.store); err != nil {
		return nil, err
	} else if foundation != meta.Workbench.ApprovedFoundationFingerprint {
		return nil, fmt.Errorf("请先重新审查并确认当前基础设定")
	}
	for i, chapter := range chapters {
		if chapter <= 0 || !slices.Contains(progress.CompletedChapters, chapter) || i > 0 && chapter == chapters[i-1] {
			return nil, fmt.Errorf("仅支持不重复的已完成章节")
		}
	}
	var selectedInput map[string]string
	if selection != nil {
		source, err := h.store.Drafts.LoadChapterText(selection.Chapter)
		if err != nil {
			return nil, err
		}
		selectedInput, err = chapterSelectionInput(*selection, source)
		if err != nil {
			return nil, err
		}
	}
	if err := h.store.RunMeta.UpdateWorkbench(func(w *domain.WorkbenchControl) error {
		for _, chapter := range chapters {
			w.Feedback = append(w.Feedback, domain.WorkbenchFeedback{Kind: "chapter", Chapter: chapter, Text: instruction, Time: time.Now().Format(time.RFC3339)})
		}
		return nil
	}); err != nil {
		return nil, err
	}
	contextTool := tools.NewContextTool(h.store, h.bundle.References, h.cfg.Style, h.styleStats, h.cfg.StyleReferenceProfiles).WithRewriteReferences(h.bundle.CandidateRewriteReferences())
	model := h.models.ForRoleWithFailover("writer", nil)
	provider, name, _ := h.models.CurrentSelection("writer")
	maxTokens, _ := h.cfg.ResolveMaxOutputTokens(provider, name)
	var versions []domain.ChapterVersion
	baseHashes := map[int]string{}
	for _, chapter := range chapters {
		if err := ctx.Err(); err != nil {
			return versions, err
		}
		if err := h.budget.Refuse(); err != nil {
			return versions, err
		}
		content, err := h.store.Drafts.LoadChapterText(chapter)
		if err != nil || strings.TrimSpace(content) == "" {
			return versions, fmt.Errorf("第 %d 章原正文不可用", chapter)
		}
		entry, err := h.store.Outline.GetChapterOutline(chapter)
		if err != nil {
			return versions, err
		}
		title := fmt.Sprintf("第 %d 章", chapter)
		if entry != nil && entry.Title != "" {
			title = entry.Title
		}
		if selection != nil && domain.ChapterSourceSHA256(content) != selection.BaseHash {
			return versions, fmt.Errorf("选区对应的正文已变化，请刷新后重新选择")
		}
		if _, err := h.store.ChapterVersions.EnsureCurrent(chapter, title, content); err != nil {
			return versions, err
		}
		baseHashes[chapter] = domain.ChapterContentSHA256(content)
		args, _ := json.Marshal(map[string]int{"chapter": chapter})
		currentContext, err := contextTool.Execute(ctx, args)
		if err != nil {
			return versions, err
		}
		request := map[string]any{"chapter": chapter, "title": title, "instruction": instruction, "novel_context": json.RawMessage(currentContext)}
		system := "你是小说章节重写作者。以 original_content 为底稿，按 instruction 指定的范围与篇幅修改。用户明确要求的字数和局部修改优先于内置写作建议。只改指定片段时，其余正文原样保留。保持本书用户原则、已确认设定、人物口吻和章节规划。仿写参考只借鉴表达，不照搬句子或情节。用原文已铺垫的细节兑现线索，让人物按当时已知的信息行动。若有 working_memory.following_chapter_opening，让章末接得上下一章。写完核对改动是否完成、前后动作与人物关系是否连贯。仅输出含原章节标题的完整候选正文。"
		if selection != nil {
			request["selection"] = selectedInput
			system = `你是小说局部改写作者。只按 instruction 修改 selection.text，before 和 after 是相邻原文，用于衔接。遵守书中已确认的事实、风格和人物口吻。仅输出一个 JSON 对象 {"replacement":"选区替换后的文本"}，保持必要的换行和空白；作者明确要求删除选区时可返回空字符串。不要输出章节全文、解释或代码围栏。`
		} else {
			request["original_content"] = content
		}
		payload, err := json.Marshal(request)
		if err != nil {
			return versions, err
		}
		if h.bundle.Voice != "" {
			system += "\n\n写作标准：\n" + h.bundle.Voice
		}
		if style := h.bundle.Styles[h.cfg.Style]; style != "" {
			system += "\n\n项目风格：\n" + style
		}
		if directive := h.cfg.RoleDirectives["writer"]; directive != "" {
			system += "\n\n项目作者指令：\n" + directive
		}
		h.emitEvent(Event{Time: time.Now(), Category: "SYSTEM", Agent: "writer", Summary: fmt.Sprintf("正在生成第 %d 章重写候选（原稿保留）", chapter)})
		message, err := streamChapterCandidate(bootstrap.WithModelRequestAgent(ctx, "writer"), model, []agentcore.Message{agentcore.SystemMsg(system), agentcore.UserMsg(string(payload))}, h.emitDelta, agentcore.WithMaxTokens(maxTokens))
		if err != nil {
			return versions, fmt.Errorf("第 %d 章重写失败（原稿保留）: %w", chapter, err)
		}
		if h.usage != nil {
			h.usage.Record("writer", instruction, message)
		}
		if err := ctx.Err(); err != nil {
			return versions, err
		}
		var version domain.ChapterVersion
		if selection == nil {
			version, err = h.store.ChapterVersions.Append(chapter, title, message.TextContent(), instruction, "rewrite")
		} else {
			var replacement map[string]*string
			if err := json.Unmarshal([]byte(message.TextContent()), &replacement); err != nil || len(replacement) != 1 || replacement["replacement"] == nil {
				return versions, fmt.Errorf("模型未返回有效的选区替换内容，请重新提交")
			}
			version, err = h.store.ChapterVersions.AppendSelection(*selection, title, *replacement["replacement"], instruction)
		}
		if err != nil {
			return versions, err
		}
		versions = append(versions, version)
		h.emitEvent(Event{Time: time.Now(), Category: "SYSTEM", Agent: "writer", Level: "success", Summary: fmt.Sprintf("第 %d 章版本 %d 已保存，原稿保持原样", chapter, version.Number)})
	}
	if autoApply {
		for i, version := range versions {
			if err := ctx.Err(); err != nil {
				return versions, err
			}
			applied, err := h.store.ChapterVersions.Apply(version.Chapter, version.ID, baseHashes[version.Chapter])
			if err != nil {
				return versions, fmt.Errorf("候选已保存，第 %d 章自动覆盖失败: %w", version.Chapter, err)
			}
			versions[i] = applied
		}
	}
	return versions, nil
}

// Supply nearby prose for continuity without asking the writer to reproduce it.
func chapterSelectionInput(selection domain.ChapterSelection, content string) (map[string]string, error) {
	start, end, err := selection.ByteRange(content)
	if err != nil {
		return nil, err
	}
	before, after := start, end
	const neighborRunes = 400
	for range neighborRunes {
		_, left := utf8.DecodeLastRuneInString(content[:before])
		_, right := utf8.DecodeRuneInString(content[after:])
		before -= left
		after += right
		if before == 0 && after == len(content) {
			break
		}
	}
	return map[string]string{"before": content[before:start], "text": content[start:end], "after": content[end:after]}, nil
}

func streamChapterCandidate(ctx context.Context, model agentcore.ChatModel, messages []agentcore.Message, onDelta func(string), options ...agentcore.CallOption) (agentcore.Message, error) {
	stream, err := model.GenerateStream(ctx, messages, nil, options...)
	if err != nil {
		return agentcore.Message{}, err
	}
	for {
		select {
		case <-ctx.Done():
			return agentcore.Message{}, ctx.Err()
		case event, ok := <-stream:
			if !ok {
				return agentcore.Message{}, fmt.Errorf("流在完整结束标记前中断，未发布不完整版本")
			}
			switch event.Type {
			case agentcore.StreamEventTextDelta:
				if onDelta != nil {
					onDelta(event.Delta)
				}
			case agentcore.StreamEventError:
				if event.Err != nil {
					return agentcore.Message{}, event.Err
				}
				return agentcore.Message{}, fmt.Errorf("模型流读取失败")
			case agentcore.StreamEventDone:
				if err := ctx.Err(); err != nil {
					return agentcore.Message{}, err
				}
				reason := event.Message.StopReason
				if reason == "" {
					reason = event.StopReason
				}
				switch reason {
				case agentcore.StopReasonLength, agentcore.StopReasonSafety, agentcore.StopReasonError, agentcore.StopReasonAborted, agentcore.StopReasonToolUse:
					return agentcore.Message{}, fmt.Errorf("模型输出未完整结束：%s", reason)
				}
				if strings.TrimSpace(event.Message.TextContent()) == "" {
					return agentcore.Message{}, fmt.Errorf("模型未返回完整正文")
				}
				return event.Message, nil
			}
		}
	}
}
