package domain

import (
	"encoding/hex"
	"fmt"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

// ChapterVersion is an immutable chapter manuscript. Only explicit application
// changes the project's accepted chapter; creating a candidate is read-only to it.
type ChapterVersion struct {
	ID          string            `json:"id"`
	Number      int               `json:"number"`
	Chapter     int               `json:"chapter"`
	Title       string            `json:"title"`
	Content     string            `json:"content"`
	ContentHash string            `json:"contentHash"`
	CreatedAt   time.Time         `json:"createdAt"`
	Instruction string            `json:"instruction,omitempty"`
	Kind        string            `json:"kind"`
	Selection   *ChapterSelection `json:"selection,omitempty"`
	Active      bool              `json:"active"`
}

// ChapterSelection binds the browser's half-open selection to exact manuscript bytes.
// HTML textareas count UTF-16 units and expose both CRLF and lone CR as a single LF.
type ChapterSelection struct {
	Chapter  int    `json:"chapter"`
	BaseHash string `json:"baseHash"`
	Start    int    `json:"start"`
	End      int    `json:"end"`
}

func (s ChapterSelection) Validate(chapter int) error {
	digest, err := hex.DecodeString(s.BaseHash)
	if s.Chapter <= 0 || s.Chapter != chapter || err != nil || len(digest) != 32 || s.Start < 0 || s.End <= s.Start {
		return fmt.Errorf("请选择当前章节的有效正文范围")
	}
	return nil
}

// ByteRange maps the two selection boundaries back to the unmodified file.
// Intersecting a surrogate pair, or selecting beyond the original, is invalid.
func (s ChapterSelection) ByteRange(content string) (int, int, error) {
	if err := s.Validate(s.Chapter); err != nil {
		return 0, 0, err
	}
	if ChapterSourceSHA256(content) != s.BaseHash {
		return 0, 0, fmt.Errorf("选区对应的正文已变化，请刷新后重新选择")
	}
	if !utf8.ValidString(content) {
		return 0, 0, fmt.Errorf("正文含无效 UTF-8 字符")
	}
	start := -1
	for pos, offset := 0, 0; ; {
		if offset == s.Start {
			start = pos
		}
		if offset == s.End && start >= 0 {
			return start, pos, nil
		}
		if offset >= s.End || pos == len(content) {
			break
		}
		r, width := utf8.DecodeRuneInString(content[pos:])
		pos += width
		if r == '\r' && pos < len(content) && content[pos] == '\n' {
			pos++
		}
		offset += utf16.RuneLen(r)
	}
	return 0, 0, fmt.Errorf("选区超出正文或截断了一个字符，请重新选择")
}

// Whole-chapter versions remain restorable snapshots. A selection candidate
// may replace only the exact manuscript whose untouched bytes it carries.
func (v ChapterVersion) CheckSelectionBase(current string) error {
	if v.Selection != nil && v.Content != current && ChapterSourceSHA256(current) != v.Selection.BaseHash {
		return fmt.Errorf("选区候选生成后正式正文已变化，请重新选区改写")
	}
	return nil
}
