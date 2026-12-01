package domain

import "testing"

func TestChapterSelectionMapsTextareaBoundariesToExactBytes(t *testing.T) {
	const text = "\ufeff甲\r\n😀乙\r尾\n"
	for _, test := range []struct {
		start, end int
		want       string
	}{
		{0, 1, "\ufeff"},
		{2, 3, "\r\n"},
		{3, 5, "😀"},
		{6, 7, "\r"},
		{8, 9, "\n"},
		{0, 9, text},
		{4, 5, ""}, // start splits the emoji
		{3, 4, ""}, // end splits the emoji
		{9, 10, ""},
		{4, 4, ""},
	} {
		selection := ChapterSelection{Chapter: 1, BaseHash: ChapterSourceSHA256(text), Start: test.start, End: test.end}
		start, end, err := selection.ByteRange(text)
		if test.want == "" {
			if err == nil {
				t.Errorf("invalid offsets %d:%d accepted", test.start, test.end)
			}
		} else if err != nil || text[start:end] != test.want {
			t.Errorf("offsets %d:%d yielded %q, %v", test.start, test.end, text[start:end], err)
		}
	}
}
