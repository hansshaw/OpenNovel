package store

import (
	"slices"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/hansshaw/OpenNovel/internal/domain"
)

type reviewManuscript struct {
	text   string
	hash   string
	status string
}

func (s *Store) reviewManuscript(chapter int) reviewManuscript {
	record, err := s.ChapterRecords.Load(chapter)
	if err != nil || record == nil {
		return reviewManuscript{status: "unavailable"}
	}
	return s.acceptedManuscript(record)
}

func (s *Store) acceptedManuscript(record *domain.ChapterRecord) reviewManuscript {
	text, err := s.Drafts.LoadChapterText(record.Chapter)
	if err != nil || text == "" || !utf8.ValidString(text) {
		return reviewManuscript{status: "unavailable"}
	}
	if record.ContentSHA256 != domain.ChapterContentSHA256(text) {
		return reviewManuscript{status: "stale"}
	}
	return reviewManuscript{text: domain.ChapterTextareaText(text), hash: domain.ChapterSourceSHA256(text)}
}

// ResolveReviewSources binds newly submitted literal quotes to the accepted
// manuscript. On display it rechecks saved bindings. A historical review with
// no binding can only claim that its evidence matches today's manuscript.
func (s *Store) ResolveReviewSources(review *domain.ReviewEntry) {
	if review == nil {
		return
	}
	chapters := make(map[int]reviewManuscript)
	for i := range review.Issues {
		issue := &review.Issues[i]
		source := issue.Source
		legacy := source == nil
		if legacy {
			var chapter int
			switch {
			case len(issue.Chapters) == 1:
				chapter = issue.Chapters[0]
			case len(issue.Chapters) == 0 && review.Scope == "chapter":
				chapter = review.Chapter
			default:
				continue
			}
			source = &domain.ReviewSource{Chapter: chapter, Quote: strings.TrimSpace(issue.Evidence)}
		}
		if source.Status == "context" || strings.TrimSpace(source.Quote) == "" {
			continue
		}
		chapter := source.Chapter
		if chapter <= 0 || chapter > review.Chapter || review.Scope == "chapter" && chapter != review.Chapter ||
			(len(issue.Chapters) > 0 && !slices.Contains(issue.Chapters, chapter)) {
			issue.Source = &domain.ReviewSource{Chapter: chapter, Quote: source.Quote, Status: "unavailable"}
			continue
		}
		manuscript, ok := chapters[chapter]
		if !ok {
			manuscript = s.reviewManuscript(chapter)
			chapters[chapter] = manuscript
		}
		resolved := locateReviewQuote(*source, manuscript)
		if legacy && resolved.Status != "verified" {
			// Old evidence was free text and often describes a ledger or statistic.
			continue
		}
		if resolved.Status == "verified" && (legacy || source.Status == "current_match") {
			resolved.Status = "current_match"
		}
		issue.Source = &resolved
	}
}

func locateReviewQuote(source domain.ReviewSource, manuscript reviewManuscript) domain.ReviewSource {
	source.Start, source.End = nil, nil
	if manuscript.status != "" {
		source.Status = manuscript.status
		return source
	}
	if source.ContentHash != "" && source.ContentHash != manuscript.hash {
		source.Status = "stale"
		return source
	}
	// A failed check at review time is historical information. Do not attach
	// such a review to a newly appearing quotation after an edit or recovery.
	if source.Status != "" && source.Status != "verified" && source.Status != "current_match" {
		return source
	}
	source.ContentHash = manuscript.hash
	source.Quote = domain.ChapterTextareaText(source.Quote)
	index := strings.Index(manuscript.text, source.Quote)
	if index < 0 {
		source.Status = "unmatched"
		return source
	}
	// Starting at the next byte also finds overlapping occurrences.
	if strings.Contains(manuscript.text[index+1:], source.Quote) {
		source.Status = "ambiguous"
		return source
	}
	start := utf16Units(manuscript.text[:index])
	end := start + utf16Units(source.Quote)
	source.Start, source.End, source.Status = &start, &end, "verified"
	return source
}

func utf16Units(text string) int {
	n := 0
	for _, r := range text {
		n += utf16.RuneLen(r)
	}
	return n
}
