package store

import (
	"testing"

	"github.com/hansshaw/OpenNovel/internal/domain"
)

func TestChapterForeshadowEvidenceUsesTheAcceptedManuscript(t *testing.T) {
	st := newTestStore(t)
	raw := "\ufeff🌙\r\n井里有红印。\r\n风起。风起。"
	facts := domain.ChapterFacts{ForeshadowUpdates: []domain.ForeshadowUpdate{
		{ID: "井", Action: "plant", Description: "井底的红印", Quote: "井里有红印。", QuoteContentSHA256: "来自调用方的错误绑定"},
		{ID: "风", Action: "plant", Quote: "风起。"},
		{ID: "玉", Action: "resolve", Quote: "玉佩碎了"},
		{ID: "谜", Action: "advance"},
	}}
	save := func(content string, facts domain.ChapterFacts) int {
		t.Helper()
		if err := st.Drafts.SaveFinalChapter(1, content); err != nil {
			t.Fatal(err)
		}
		record, err := st.ChapterRecords.Accept(1, domain.ChapterOriginGenerated, content, facts, domain.StyleDelta{})
		if err != nil {
			t.Fatal(err)
		}
		return record.Revision
	}
	assertStatuses := func(want ...string) []domain.ForeshadowEvidence {
		t.Helper()
		rows, err := st.ChapterForeshadowEvidence(1)
		if err != nil || len(rows) != len(want) {
			t.Fatalf("actions = %+v, %v, want %v", rows, err, want)
		}
		for i, row := range rows {
			source := row.Source
			if source.Status != want[i] || source.Chapter != 1 ||
				(source.Status != "verified" && (source.Start != nil || source.End != nil)) {
				t.Fatalf("action %s = %+v, want %s", row.ID, source, want[i])
			}
		}
		return rows
	}
	assertJump := func(raw string, start int) {
		t.Helper()
		source := assertStatuses("verified", "ambiguous", "unmatched", "missing")[0].Source
		if source.Start == nil || source.End == nil || *source.Start != start || source.ContentHash != domain.ChapterSourceSHA256(raw) {
			t.Fatalf("inexact source binding: %+v", source)
		}
		selection := domain.ChapterSelection{Chapter: 1, BaseHash: source.ContentHash, Start: *source.Start, End: *source.End}
		from, to, err := selection.ByteRange(raw)
		if err != nil || raw[from:to] != source.Quote {
			t.Fatalf("selected bytes %d:%d, %v, want %q", from, to, err, source.Quote)
		}
	}
	if save(raw, facts) != save(raw, facts) {
		t.Fatal("replaying identical submitted facts created another revision")
	}
	assertJump(raw, 4) // BOM, surrogate pair, normalized newline.
	lf := domain.NormalizeChapterContent(raw)
	if err := st.Drafts.SaveFinalChapter(1, lf); err != nil {
		t.Fatal(err)
	}
	assertJump(lf, 3) // Same accepted story; exact byte hash and offsets now belong to this file.
	if err := st.Drafts.SaveFinalChapter(1, "井里有红印。外部手改。"); err != nil {
		t.Fatal(err)
	}
	assertStatuses("stale", "stale", "stale", "missing")
	if err := st.Drafts.SaveFinalChapter(1, ""); err != nil {
		t.Fatal(err)
	}
	assertStatuses("unavailable", "unavailable", "unavailable", "missing")
	if err := st.Drafts.SaveFinalChapter(1, raw); err != nil {
		t.Fatal(err)
	}
	assertJump(raw, 4)

	// An omitted plant is preserved for downstream actions. A declared plant
	// with no fresh quote also keeps only its historical manuscript binding.
	newFacts := domain.ChapterFacts{ForeshadowUpdates: []domain.ForeshadowUpdate{{ID: "风", Action: "plant"}}}
	save("改稿里不再有井。风起。", newFacts)
	assertStatuses("stale", "stale")
	newFacts.ForeshadowUpdates[0].Quote = "风起。"
	save("改稿里不再有井。风起。", newFacts)
	assertStatuses("stale", "verified")
	rows, err := st.ChapterForeshadowEvidence(5)
	if err != nil || len(rows) != 0 {
		t.Fatalf("legacy missing record = %+v, %v", rows, err)
	}
}
