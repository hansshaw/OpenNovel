package tools

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/hansshaw/OpenNovel/internal/domain"
	"github.com/hansshaw/OpenNovel/internal/store"
)

// Both arms use buildRelatedChapters' remote window. A packet contains the
// query (including payoff IDs), chapter numbers and whole evidence passages.
const remotePacketBudget = 250 // cl100k_base tokens for the complete text, including separators

type recallBook struct {
	Characters    []domain.Character
	Relationships []domain.RelationshipEntry
	Changes       []domain.StateChange
	FutureFacts   []struct {
		Chapter int
		Quote   string
	} `json:"future_facts"`
	Chapters []struct {
		Title, Text, ID, Clue string
		Characters            []string
	}
}

type recallQuestion struct {
	At, Target  int
	Text, Quote string
	Payoffs     []string
}

func loadRecallJSON(t *testing.T, file string, into any) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "evals", "fixtures", "harbor-recall", file))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, into); err != nil {
		t.Fatal(err)
	}
}

// Count distinct adjacent letters/digits within each word. This works on Han
// text without a dictionary and gives rare corpus terms a larger weight.
func recallBigrams(text string) map[string]bool {
	terms := map[string]bool{}
	var previous rune
	for _, r := range strings.ToLower(text) {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			previous = 0
			continue
		}
		if previous != 0 {
			terms[string([]rune{previous, r})] = true
		}
		previous = r
	}
	return terms
}

// This candidate exists only in a test. It receives no expected chapter,
// reference quote or later text. Disk reads and index construction are timed.
func termRecall(st *store.Store, characters []domain.Character, clues []domain.ForeshadowEntry, at int, question string, payoffs []string) ([]int, error) {
	for _, c := range characters {
		for _, name := range append([]string{c.Name}, c.Aliases...) {
			if strings.Contains(question, name) {
				question += " " + c.Name + " " + strings.Join(c.Aliases, " ")
				break
			}
		}
	}
	terms := recallBigrams(question)
	exact := map[int]bool{}
	for _, clue := range clues {
		if slices.Contains(payoffs, clue.ID) {
			exact[clue.PlantedAt] = true
		}
	}
	type match struct {
		chapter int
		terms   []string
		score   float64
	}
	var matches []match
	frequency := map[string]int{}
	last := at - 10
	for ch := 1; ch <= last; ch++ {
		text, err := st.Drafts.LoadChapterText(ch)
		if err != nil {
			return nil, err
		}
		m := match{chapter: ch}
		for term := range recallBigrams(text) {
			if terms[term] {
				frequency[term]++
				m.terms = append(m.terms, term)
			}
		}
		if len(m.terms) > 0 || exact[ch] {
			sort.Strings(m.terms) // Stable floating-point sums and ties.
			matches = append(matches, m)
		}
	}
	for i, m := range matches {
		for _, term := range m.terms {
			matches[i].score += math.Log(1 + float64(last)/float64(frequency[term]))
		}
	}
	sort.Slice(matches, func(i, j int) bool {
		a, b := matches[i], matches[j]
		if exact[a.chapter] != exact[b.chapter] {
			return exact[a.chapter]
		}
		if a.score != b.score {
			return a.score > b.score
		}
		return a.chapter < b.chapter
	})
	var ids []int
	for _, m := range matches[:min(5, len(matches))] {
		ids = append(ids, m.chapter)
	}
	return ids, nil
}

type recallPacket struct {
	Chapters []int
	Text     string
	Tokens   int
}

func packRemoteEvidence(st *store.Store, text string, payoffs []string, ids []int, counts map[[32]byte]int) (recallPacket, error) {
	packet := recallPacket{Text: text + "\n" + strings.Join(payoffs, " ") + "\n"}
	var ok bool
	packet.Tokens, ok = counts[sha256.Sum256([]byte(packet.Text))]
	if !ok || packet.Tokens > remotePacketBudget {
		return packet, fmt.Errorf("缺少冻结问题计数或超出证据输入预算")
	}
	for _, id := range ids {
		body, err := st.Drafts.LoadChapterText(id)
		if err != nil || body == "" {
			return packet, fmt.Errorf("第 %d 章正文未能读取：%v", id, err)
		}
		passage := fmt.Sprintf("第%d章\n%s\n", id, body)
		length, ok := counts[sha256.Sum256([]byte(passage))]
		if !ok {
			return packet, fmt.Errorf("第 %d 章原文与冻结分词计数不匹配", id)
		}
		if packet.Tokens+length <= remotePacketBudget {
			packet.Tokens += length
			packet.Text += passage
			packet.Chapters = append(packet.Chapters, id)
		}
	}
	return packet, nil
}

func TestFrozenRemoteChapterRecall(t *testing.T) {
	var book recallBook
	var questions []recallQuestion
	var frozen map[string]int
	loadRecallJSON(t, "cl100k_counts.json", &frozen)
	counts := map[[32]byte]int{}
	for digest, length := range frozen {
		raw, err := hex.DecodeString(digest)
		if err != nil || len(raw) != sha256.Size || length <= 0 {
			t.Fatalf("无效的分词计数 %q", digest)
		}
		counts[[32]byte(raw)] = length
	}
	loadRecallJSON(t, "book.json", &book)
	loadRecallJSON(t, "questions.json", &questions)
	if len(questions) != 30 || len(book.Chapters) != 40 {
		t.Fatalf("expected 30 questions and 40 chapters, got %d and %d", len(questions), len(book.Chapters))
	}
	st := store.NewStore(t.TempDir())
	if err := st.Init(); err != nil {
		t.Fatal(err)
	}
	if err := st.Characters.Save(book.Characters); err != nil {
		t.Fatal(err)
	}
	var ledger []domain.ForeshadowEntry
	for i, c := range book.Chapters {
		ch := i + 1
		if err := st.Drafts.SaveFinalChapter(ch, c.Text); err != nil {
			t.Fatal(err)
		}
		if err := st.Summaries.SaveSummary(domain.ChapterSummary{Chapter: ch, Title: c.Title, Characters: c.Characters}); err != nil {
			t.Fatal(err)
		}
		if c.ID != "" {
			ledger = append(ledger, domain.ForeshadowEntry{ID: c.ID, Description: c.Clue, PlantedAt: ch, Status: "planted"})
		}
	}
	for _, f := range book.FutureFacts {
		if f.Chapter <= 0 || f.Chapter > len(book.Chapters) || f.Quote == "" || !strings.Contains(book.Chapters[f.Chapter-1].Text, f.Quote) {
			t.Fatalf("未来事实标注无效: %+v", f)
		}
		for _, ch := range book.Chapters[:f.Chapter-1] {
			if strings.Contains(ch.Text, f.Quote) {
				t.Fatalf("标注事实在此前已出现: %q", f.Quote)
			}
		}
	}
	tool := NewContextTool(st, References{}, "default", NewStyleStatsIndex(st))
	type totals struct {
		hits, future, leaked, tokens, passages int
		times                                  []time.Duration
	}
	var stats [2]totals
	for n, q := range questions {
		if q.At > len(book.Chapters) || q.Target <= 0 || q.Target > q.At-10 || q.Quote == "" || !strings.Contains(book.Chapters[q.Target-1].Text, q.Quote) {
			t.Fatalf("Q%02d 的原文或时间边界无效", n+1)
		}
		// Only facts available at the query's time are passed to either arm.
		// The store contains the suffix as well, so a bad read remains detectable.
		clues := slices.DeleteFunc(slices.Clone(ledger), func(f domain.ForeshadowEntry) bool { return f.PlantedAt >= q.At })
		relations := slices.DeleteFunc(slices.Clone(book.Relationships), func(r domain.RelationshipEntry) bool { return r.Chapter >= q.At })
		changes := slices.DeleteFunc(slices.Clone(book.Changes), func(c domain.StateChange) bool { return c.Chapter >= q.At })
		var first [2]recallPacket
		for rep := 0; rep < 5; rep++ {
			for pos := 0; pos < 2; pos++ {
				arm := (n + rep + pos) % 2
				start := time.Now()
				var ids []int
				if arm == 0 {
					reads := &contextReads{}
					entry := domain.OutlineEntry{CoreEvent: q.Text, Payoffs: q.Payoffs}
					for _, item := range tool.buildRelatedChapters(q.At, &entry, clues, relations, changes, reads) {
						ids = append(ids, item.Chapter)
					}
					if len(reads.warnings) > 0 {
						t.Fatal(reads.warnings)
					}
				} else {
					var err error
					ids, err = termRecall(st, book.Characters, clues, q.At, q.Text, q.Payoffs)
					if err != nil {
						t.Fatal(err)
					}
				}
				packet, err := packRemoteEvidence(st, q.Text, q.Payoffs, ids, counts)
				if err != nil {
					t.Fatal(err)
				}
				stat := &stats[arm]
				stat.times = append(stat.times, time.Since(start))
				if rep > 0 {
					if packet.Text != first[arm].Text {
						t.Fatalf("Q%d 重放结果不一致", n+1)
					}
					continue
				}
				first[arm] = packet
				stat.tokens += packet.Tokens
				stat.passages += len(packet.Chapters)
				if slices.Contains(packet.Chapters, q.Target) && strings.Contains(packet.Text, q.Quote) {
					stat.hits++
				}
				for _, fact := range book.FutureFacts {
					if fact.Chapter >= q.At && strings.Contains(packet.Text, fact.Quote) {
						stat.leaked++
					}
				}
				for _, ch := range packet.Chapters {
					if ch >= q.At {
						stat.future++
					}
					if ch > q.At-10 {
						t.Errorf("Q%d 取到非远章 %d", n+1, ch)
					}
				}
				if len(packet.Chapters) > 5 || packet.Tokens > remotePacketBudget {
					t.Fatal("超出共同预算")
				}
			}
		}
		t.Logf("Q%02d 章前=%d 证据章=%d 基线=%v 试验=%v", n+1, q.At, q.Target, first[0].Chapters, first[1].Chapters)
	}
	for arm, label := range []string{"现有远章回读", "显式伏笔＋别名与双字词项"} {
		v := stats[arm]
		slices.Sort(v.times)
		t.Logf("%s：原句 Hit@5=%d/%d，未来章节=%d，提前出现的标注事实=%d，共返回 %d 段，平均 cl100k_base token=%.1f，上限=%d，单问耗时 p50=%s p95=%s（%d 次）", label, v.hits, len(questions), v.future, v.leaked, v.passages, float64(v.tokens)/float64(len(questions)), remotePacketBudget, v.times[len(v.times)/2], v.times[(len(v.times)*95+99)/100-1], len(v.times))
		if v.future != 0 || v.leaked != 0 {
			t.Error("选材出现未来事实")
		}
	}
}
