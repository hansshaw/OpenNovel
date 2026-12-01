package desktopui

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/hansshaw/OpenNovel/internal/domain"
	"github.com/hansshaw/OpenNovel/internal/store"
	"github.com/hansshaw/OpenNovel/internal/tools"
)

func TestReviewSourceBindsExactAcceptedTextAndDetectsStaleVersion(t *testing.T) {
	server := newTestServer(t, true)
	st := store.NewStore(server.dir)
	const text = "\ufeff😀\r\n他推开门。\r好好好"
	if err := st.Drafts.SaveFinalChapter(1, text); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ChapterRecords.Accept(1, domain.ChapterOriginGenerated, text, domain.ChapterFacts{}, domain.StyleDelta{}); err != nil {
		t.Fatal(err)
	}
	if err := st.Progress.Init(2); err != nil {
		t.Fatal(err)
	}
	if err := st.Progress.MarkChapterComplete(1, 10, "", ""); err != nil {
		t.Fatal(err)
	}
	tool := tools.NewSaveReviewTool(st)
	review := domain.ReviewEntry{
		Chapter: 1, Scope: "chapter", Verdict: "accept", Summary: "章评",
		Dimensions: []domain.DimensionScore{{Dimension: "语言", Score: 82, Comment: "对白清楚"}},
	}
	for _, quote := range []string{"他推开门。", "他没推开门。", "好好", ""} {
		issue := domain.ConsistencyIssue{Severity: "warning", Description: "需要作者核对", Evidence: "叙事判断"}
		if quote != "" {
			issue.Source = &domain.ReviewSource{Chapter: 1, Quote: quote, Status: "verified", ContentHash: "伪造摘要"}
		}
		review.Issues = append(review.Issues, issue)
	}
	data, err := json.Marshal(review)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tool.Execute(context.Background(), data); err != nil {
		t.Fatal(err)
	}
	getReview := func(path string) domain.ReviewEntry {
		t.Helper()
		resp := request(server, "GET", path, "")
		var payload struct{ Review domain.ReviewEntry }
		if resp.Code != 200 || json.Unmarshal(resp.Body.Bytes(), &payload) != nil || len(payload.Review.Issues) != len(review.Issues) {
			t.Fatalf("invalid review response %d %s", resp.Code, resp.Body.String())
		}
		return payload.Review
	}
	for _, path := range []string{"/api/audit?chapter=1", "/api/chapters/1"} {
		got := getReview(path)
		for i, status := range []string{"verified", "unmatched", "ambiguous", "context"} {
			source := got.Issues[i].Source
			if source == nil || source.Status != status {
				t.Fatalf("%s issue %d: %+v", path, i, source)
			}
			if i == 0 {
				if source.ContentHash != domain.ChapterSourceSHA256(text) || source.Start == nil || *source.Start != 4 || source.End == nil || *source.End != 9 {
					t.Fatalf("wrong hash or UTF-16 interval: %+v", source)
				}
			} else if source.Start != nil || source.End != nil {
				t.Fatalf("unverified location: %+v", source)
			}
		}
	}
	// Change only the line endings. The chapter record's normalized identity
	// still agrees, but the exact selection base has changed.
	if err := st.Drafts.SaveFinalChapter(1, domain.ChapterTextareaText(text)); err != nil {
		t.Fatal(err)
	}
	if src := getReview("/api/audit?chapter=1").Issues[0].Source; src.Status != "stale" || src.Start != nil || src.End != nil {
		t.Fatalf("stale anchor still available: %+v", src)
	}
	review.Issues[0].Source.Chapter = 2
	bad, _ := json.Marshal(review)
	if _, err := tool.Execute(context.Background(), bad); err == nil || !strings.Contains(err.Error(), "source") {
		t.Fatalf("wrong source chapter accepted: %v", err)
	}
}

func TestLegacyReviewMatchesSingleChapterWithoutInventingVersionHistory(t *testing.T) {
	st := store.NewStore(t.TempDir())
	if err := st.Init(); err != nil {
		t.Fatal(err)
	}
	const text = "她找到了一封信。"
	if err := st.Drafts.SaveFinalChapter(1, text); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ChapterRecords.Accept(1, domain.ChapterOriginGenerated, text, domain.ChapterFacts{}, domain.StyleDelta{}); err != nil {
		t.Fatal(err)
	}
	review := domain.ReviewEntry{Chapter: 2, Scope: "global", Issues: []domain.ConsistencyIssue{
		{Evidence: text, Chapters: []int{1}},
		{Evidence: text, Chapters: []int{1, 2}},
		{Evidence: "台账统计", Chapters: []int{1}},
		{Evidence: text, Chapters: []int{2}},
	}}
	st.ResolveReviewSources(&review)
	if src := review.Issues[0].Source; src == nil || src.Status != "current_match" || src.Chapter != 1 {
		t.Fatalf("legacy quote: %+v", src)
	}
	for _, issue := range review.Issues[1:] {
		if issue.Source != nil {
			t.Fatalf("unexpected location: %+v", issue)
		}
	}
}
