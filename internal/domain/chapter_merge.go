package domain

import (
	"errors"
	"sort"
	"strings"
	"unicode/utf8"
)

// ChapterChange refers to half-open byte ranges in the exact original and candidate.
type ChapterChange struct {
	BeforeStart int    `json:"beforeStart"`
	BeforeEnd   int    `json:"beforeEnd"`
	AfterStart  int    `json:"afterStart"`
	AfterEnd    int    `json:"afterEnd"`
	Before      string `json:"before"`
	After       string `json:"after"`
}

// Group long manuscripts into bounded runs, preserving all bytes. For ordinary
// chapters, a run is one sentence, newline or initial BOM. Nothing is trimmed.
func chapterBoundaries(text string, minBytes int) []int {
	bounds := []int{0}
	add := func(offset int) {
		if offset > bounds[len(bounds)-1] && offset-bounds[len(bounds)-1] >= minBytes {
			bounds = append(bounds, offset)
		}
	}
	for i := 0; i < len(text); {
		start := i
		r, width := utf8.DecodeRuneInString(text[i:])
		i += width
		switch r {
		case '\r', '\n':
			if r == '\r' && i < len(text) && text[i] == '\n' {
				i++
			}
			add(start)
			add(i)
		case '\ufeff':
			if start == 0 {
				add(i)
			}
		case '。', '！', '？', '!', '?', '；':
			add(i)
		case '.':
			if i == len(text) || strings.ContainsRune(" \t\r\n", rune(text[i])) {
				add(i)
			}
		}
	}
	if bounds[len(bounds)-1] != len(text) {
		bounds = append(bounds, len(text))
	}
	return bounds
}

type chapterAnchor struct{ a, b int }

// Unique shared sentences provide stable anchors even when earlier paragraphs
// are inserted or moved. The longest ordered subsequence requires O(n log n).
func chapterAnchors(a, b string, aa, bb []int) []chapterAnchor {
	pos := make(map[string]int, len(bb))
	for j := 0; j+1 < len(bb); j++ {
		token := b[bb[j]:bb[j+1]]
		if _, seen := pos[token]; seen {
			pos[token] = -1
		} else {
			pos[token] = j
		}
	}
	seen := make(map[string]int)
	for i := 0; i+1 < len(aa); i++ {
		seen[a[aa[i]:aa[i+1]]]++
	}
	var matches []chapterAnchor
	var prev, tails []int
	for i := 0; i+1 < len(aa); i++ {
		token := a[aa[i]:aa[i+1]]
		j, ok := pos[token]
		if !ok || j < 0 || seen[token] != 1 {
			continue
		}
		k := sort.Search(len(tails), func(k int) bool { return matches[tails[k]].b >= j })
		parent := -1
		if k > 0 {
			parent = tails[k-1]
		}
		idx := len(matches)
		matches = append(matches, chapterAnchor{i, j})
		prev = append(prev, parent)
		if k == len(tails) {
			tails = append(tails, idx)
		} else {
			tails[k] = idx
		}
	}
	out := make([]chapterAnchor, len(tails), len(tails)+1)
	if len(tails) > 0 {
		idx := tails[len(tails)-1]
		for k := len(out) - 1; k >= 0; k-- {
			out[k], idx = matches[idx], prev[idx]
		}
	}
	return append(out, chapterAnchor{len(aa) - 1, len(bb) - 1})
}

func CompareChapterBytes(base, candidate string) []ChapterChange {
	changes := []ChapterChange{}
	if base == candidate {
		return changes
	}
	minBytes := max(len(base), len(candidate)) / 32768
	aa, bb := chapterBoundaries(base, minBytes), chapterBoundaries(candidate, minBytes)
	a, b := 0, 0
	emit := func(a0, a1, b0, b1 int) {
		old, next := base[aa[a0]:aa[a1]], candidate[bb[b0]:bb[b1]]
		if old != next {
			changes = append(changes, ChapterChange{aa[a0], aa[a1], bb[b0], bb[b1], old, next})
		}
	}
	for _, anchor := range chapterAnchors(base, candidate, aa, bb) {
		endA, endB := anchor.a, anchor.b
		// Match repeated separators and repeated prose at the edges of a gap too.
		for a < endA && b < endB && base[aa[a]:aa[a+1]] == candidate[bb[b]:bb[b+1]] {
			a++
			b++
		}
		for a < endA && b < endB && base[aa[endA-1]:aa[endA]] == candidate[bb[endB-1]:bb[endB]] {
			endA--
			endB--
		}
		if endA-a == endB-b {
			for a < endA {
				emit(a, a+1, b, b+1)
				a++
				b++
			}
		} else {
			emit(a, endA, b, endB)
		}
		a, b = anchor.a+1, anchor.b+1
	}
	return changes
}

func MergeChapterChanges(base string, changes []ChapterChange, selected []int) (string, error) {
	if len(selected) == 0 {
		return "", errors.New("请至少勾选一处改动")
	}
	previous, end := -1, 0
	var result strings.Builder
	for _, id := range selected {
		if id <= previous || id >= len(changes) {
			return "", errors.New("所选改动无效，请重新对照")
		}
		part := changes[id]
		if part.BeforeStart < end || part.BeforeEnd < part.BeforeStart || part.BeforeEnd > len(base) ||
			base[part.BeforeStart:part.BeforeEnd] != part.Before {
			return "", errors.New("改动位置与底稿不匹配，请重新对照")
		}
		result.WriteString(base[end:part.BeforeStart])
		result.WriteString(part.After)
		end, previous = part.BeforeEnd, id
	}
	result.WriteString(base[end:])
	return result.String(), nil
}
