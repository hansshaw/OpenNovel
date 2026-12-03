package utils

import "strings"

// ThinkingSep 是思考文本与正文之间的分隔标记。
// observer 在思考文本段前插入此标记，TUI 据此切换渲染样式。
const ThinkingSep = "\x02"

// TruncateRunes 按 rune 截断并补省略号；n 以内原样返回。
func TruncateRunes(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n]) + "…"
}

// SplitProse prefers a paragraph boundary, then a sentence or word boundary. The slices
// concatenate to the exact input, including whitespace and unterminated lines.
func SplitProse(source string, limit int) []string {
	if limit <= 0 {
		return []string{source}
	}
	runes := []rune(source)
	var parts []string
	for len(runes) > limit {
		end := limit
		for _, breaks := range []string{"\n", "。！？.!? \t"} {
			found := false
			for i := limit; i > limit/2; i-- {
				if strings.ContainsRune(breaks, runes[i-1]) {
					end, found = i, true
					break
				}
			}
			if found {
				break
			}
		}
		parts = append(parts, string(runes[:end]))
		runes = runes[end:]
	}
	return append(parts, string(runes))
}
