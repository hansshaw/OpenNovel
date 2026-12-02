package domain

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func verifyMergeRoundTrip(t *testing.T, base, next string) {
	t.Helper()
	diff := CompareChapterBytes(base, next)
	if base == next {
		if len(diff) != 0 {
			t.Fatal("identical sources produced changes")
		}
		return
	}
	ids := make([]int, len(diff))
	a, b := 0, 0
	for i, change := range diff {
		ids[i] = i
		if change.BeforeStart < a || change.AfterStart < b || change.BeforeEnd < change.BeforeStart ||
			change.AfterEnd < change.AfterStart || change.BeforeEnd > len(base) || change.AfterEnd > len(next) {
			t.Fatalf("invalid ranges %+v", change)
		}
		if base[a:change.BeforeStart] != next[b:change.AfterStart] ||
			base[change.BeforeStart:change.BeforeEnd] != change.Before || next[change.AfterStart:change.AfterEnd] != change.After ||
			!utf8.ValidString(change.Before) || !utf8.ValidString(change.After) {
			t.Fatalf("mismatched source spans %+v", change)
		}
		a, b = change.BeforeEnd, change.AfterEnd
	}
	if base[a:] != next[b:] {
		t.Fatal("last shared range differs")
	}
	merged, err := MergeChapterChanges(base, diff, ids)
	if err != nil || merged != next {
		t.Fatalf("all selections did not reconstruct the candidate: %v", err)
	}
}

func FuzzExactChapterMerge(f *testing.F) {
	for _, pair := range [][2]string{
		{"", ""}, {"", "\n\n"}, {"\ufeff😀\r\n", ""}, {"\ufeffa\r\nb\r", "a\nb\r\n"},
		{"A。\r\n重复。\nB。\r重复。", "重复。\nA！\r\n重复。\nB？"},
		{"门开了。灯亮了！", "门关了。灯灭了！"},
	} {
		f.Add(pair[0], pair[1])
	}
	f.Fuzz(func(t *testing.T, a, b string) {
		if !utf8.ValidString(a) || !utf8.ValidString(b) {
			t.Skip()
		}
		verifyMergeRoundTrip(t, a, b)
	})
}

func TestChapterMergeLongManuscript(t *testing.T) {
	var src strings.Builder
	for i := range 10000 {
		fmt.Fprintf(&src, "第%d夜，灯在亮。\r\n", i)
	}
	base := src.String()
	next := strings.ReplaceAll(base, "，灯在亮。", "，钟声停了。")
	verifyMergeRoundTrip(t, base, next+"\r\n完")
	verifyMergeRoundTrip(t, base, strings.Replace(base, "第856夜", "第八百五十六夜", 1))
}
