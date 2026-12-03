package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/hansshaw/OpenNovel/internal/domain"
	"github.com/hansshaw/OpenNovel/internal/store"
	"github.com/voocel/agentcore/schema"
)

// OutlineBatchTool holds the batches of one planning task. Only the last batch
// reaches SaveFoundationTool, so cancelling or failing a run leaves the active
// outline, approval fingerprint, and chapter numbering intact.
type OutlineBatchTool struct {
	foundation *SaveFoundationTool
	layered    bool
	mu         sync.Mutex
	batches    []outlineBatch
	next       int
}

type outlineBatch struct {
	Start       int                   `json:"start_chapter"`
	Total       int                   `json:"total_chapters"`
	VolumeTitle string                `json:"volume_title"`
	VolumeTheme string                `json:"volume_theme"`
	ArcTitle    string                `json:"arc_title"`
	ArcGoal     string                `json:"arc_goal"`
	Chapters    []domain.OutlineEntry `json:"chapters"`
}

func NewOutlineBatchTool(st *store.Store, layered bool) *OutlineBatchTool {
	return &OutlineBatchTool{foundation: NewSaveFoundationTool(st), layered: layered, next: 1}
}

func (t *OutlineBatchTool) Reset() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.batches = nil
	t.next = 1
}

func (t *OutlineBatchTool) Name() string  { return "stage_outline" }
func (t *OutlineBatchTool) Label() string { return "分批生成目录" }
func (t *OutlineBatchTool) Description() string {
	return "规划完整目录时按章号顺序暂存，每批 1–8 章。total_chapters 是整部作品的实际章数，末批自动合并并保存完整目录；中间批次不会替换当前目录。"
}
func (t *OutlineBatchTool) ReadOnly(json.RawMessage) bool        { return false }
func (t *OutlineBatchTool) ConcurrencySafe(json.RawMessage) bool { return false }
func (t *OutlineBatchTool) Schema() map[string]any {
	entry := schema.Object(
		schema.Property("title", schema.String("章名")).Required(),
		schema.Property("core_event", schema.String("核心事件")).Required(),
		schema.Property("hook", schema.String("章末钩子")).Required(),
		schema.Property("scenes", schema.Array("场景要点", schema.String(""))).Required(),
		schema.Property("setups", schema.Array("铺垫线索名", schema.String(""))),
		schema.Property("payoffs", schema.Array("兑现线索名", schema.String(""))),
	)
	props := []schema.Prop{
		schema.Property("start_chapter", schema.Int("本批首章序号，从 1 起")).Required(),
		schema.Property("total_chapters", schema.Int("全书章数；所有批次相同")).Required(),
		schema.Property("chapters", schema.Array("按序提交本批 1–8 个章节", entry)).Required(),
	}
	if t.layered {
		props = append(props,
			schema.Property("volume_title", schema.String("所属卷标题，同卷沿用原名")).Required(),
			schema.Property("volume_theme", schema.String("本卷主题")).Required(),
			schema.Property("arc_title", schema.String("所属弧标题，同弧沿用原名；每批只含同一弧")).Required(),
			schema.Property("arc_goal", schema.String("本弧目标")).Required(),
		)
	}
	return schema.Object(props...)
}

func (t *OutlineBatchTool) Execute(ctx context.Context, args json.RawMessage) (json.RawMessage, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := ensureWorkbenchPlanningMutationAllowed(t.foundation.store); err != nil {
		return nil, err
	}
	var b outlineBatch
	if err := json.Unmarshal(args, &b); err != nil {
		return nil, err
	}
	if b.Start < 1 || b.Total < b.Start || len(b.Chapters) < 1 || len(b.Chapters) > 8 || len(b.Chapters)-1 > b.Total-b.Start {
		return nil, fmt.Errorf("本批须含 1–8 个连续章节，且位于第 1 至 %d 章内；下一批从第 %d 章开始", b.Total, t.next)
	}
	if t.layered && (strings.TrimSpace(b.VolumeTitle) == "" || strings.TrimSpace(b.ArcTitle) == "" || strings.TrimSpace(b.ArcGoal) == "") {
		return nil, fmt.Errorf("每批必须说明所属卷、所属弧及弧目标")
	}
	if err := t.foundation.store.CheckExactChapterTarget(b.Total); err != nil {
		return nil, err
	}
	if _, err := validateOutlineStructure(b.Chapters); err != nil {
		return nil, err
	}
	for i, entry := range b.Chapters {
		for _, markers := range [][]string{entry.Setups, entry.Payoffs} {
			if _, err := domain.NormalizeOutlineMarkers(markers); err != nil {
				return nil, fmt.Errorf("第 %d 章线索标记：%w", b.Start+i, err)
			}
		}
	}
	if b.Start != t.next {
		return nil, fmt.Errorf("目录已暂存到第 %d 章；请从第 %d 章继续", t.next-1, t.next)
	}
	if len(t.batches) > 0 && b.Total != t.batches[0].Total {
		return nil, fmt.Errorf("总章数应保持 %d", t.batches[0].Total)
	}
	end := b.Start + len(b.Chapters) - 1
	batches := append(t.batches, b)
	if end < b.Total {
		t.batches = batches
		t.next = end + 1
		return json.Marshal(map[string]any{"staged_through": end, "next_chapter": t.next, "total_chapters": b.Total})
	}
	kind := "outline"
	var content any
	if t.layered {
		kind = "layered_outline"
		content = assembleVolumes(batches)
	} else {
		var entries []domain.OutlineEntry
		for _, batch := range batches {
			entries = append(entries, batch.Chapters...)
		}
		content = entries
	}
	input, err := json.Marshal(map[string]any{"type": kind, "content": content})
	if err != nil {
		return nil, err
	}
	result, err := t.foundation.Execute(ctx, input)
	if err == nil {
		t.batches = nil
		t.next = 1
	}
	return result, err
}

func assembleVolumes(batches []outlineBatch) []domain.VolumeOutline {
	var volumes []domain.VolumeOutline
	for _, b := range batches {
		if len(volumes) == 0 || volumes[len(volumes)-1].Title != b.VolumeTitle {
			volumes = append(volumes, domain.VolumeOutline{Title: b.VolumeTitle, Theme: b.VolumeTheme})
		}
		vol := &volumes[len(volumes)-1]
		if len(vol.Arcs) == 0 || vol.Arcs[len(vol.Arcs)-1].Title != b.ArcTitle {
			vol.Arcs = append(vol.Arcs, domain.ArcOutline{Title: b.ArcTitle, Goal: b.ArcGoal})
		}
		arc := &vol.Arcs[len(vol.Arcs)-1]
		arc.Chapters = append(arc.Chapters, b.Chapters...)
	}
	return volumes
}
