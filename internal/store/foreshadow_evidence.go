package store

import (
	"slices"
	"strings"

	"github.com/hansshaw/OpenNovel/internal/domain"
)

// BindForeshadowQuotes associates explicitly submitted quotations with this
// accepted manuscript. For an existing action with no fresh quote, retain its
// original binding so a later revision cannot silently endorse an old source.
func BindForeshadowQuotes(updates, previous []domain.ForeshadowUpdate, digest string) []domain.ForeshadowUpdate {
	type action struct{ id, kind string }
	byAction := make(map[action][]domain.ForeshadowUpdate)
	for _, old := range previous {
		key := action{old.ID, old.Action}
		byAction[key] = append(byAction[key], old)
	}
	bound := slices.Clone(updates)
	for i := range bound {
		update := &bound[i]
		key := action{update.ID, update.Action}
		history := byAction[key]
		if len(history) > 0 {
			byAction[key] = history[1:]
		}
		update.QuoteContentSHA256 = "" // A caller cannot supply its own binding.
		if strings.TrimSpace(update.Quote) != "" {
			update.QuoteContentSHA256 = digest
		} else if len(history) > 0 {
			update.Quote, update.QuoteContentSHA256 = history[0].Quote, history[0].QuoteContentSHA256
		} else {
			update.Quote = ""
		}
	}
	return bound
}

// ChapterForeshadowEvidence resolves chapter actions in commit order. A book
// created before chapter records were introduced can have no record here.
func (s *Store) ChapterForeshadowEvidence(chapter int) ([]domain.ForeshadowEvidence, error) {
	record, err := s.ChapterRecords.Load(chapter)
	if err != nil {
		return nil, err
	}
	rows := []domain.ForeshadowEvidence{}
	if record == nil {
		return rows, nil
	}
	var manuscript *reviewManuscript
	for _, update := range record.Facts.ForeshadowUpdates {
		source := domain.ReviewSource{Chapter: chapter, Quote: update.Quote}
		switch {
		case strings.TrimSpace(update.Quote) == "":
			source.Status = "missing"
		case update.QuoteContentSHA256 == "":
			source.Status = "unavailable"
		case update.QuoteContentSHA256 != record.ContentSHA256:
			source.Status = "stale"
		default:
			if manuscript == nil {
				m := s.acceptedManuscript(record)
				manuscript = &m
			}
			source = locateReviewQuote(source, *manuscript)
		}
		rows = append(rows, domain.ForeshadowEvidence{
			ID: update.ID, Action: update.Action, Description: update.Description, Source: source,
		})
	}
	return rows, nil
}
