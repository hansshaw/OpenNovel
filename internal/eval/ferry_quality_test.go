package eval

import (
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hansshaw/OpenNovel/assets"
	"github.com/hansshaw/OpenNovel/internal/bootstrap"
	"github.com/hansshaw/OpenNovel/internal/domain"
	"github.com/hansshaw/OpenNovel/internal/store"
)

var (
	ferryAnswersPath   = flag.String("ferry-answers", "", "待核验的双版本评审答案 JSON 绝对路径")
	shiftedExportPath  = flag.String("shifted-ferry-export", "", "导出不含标注的两版六章正文到一个新目录")
	shiftedAnswersPath = flag.String("shifted-ferry-answers", "", "末班渡船时间移位对照的评审答案 JSON")
	qualityPrefix      = flag.Int("quality-prefix-chapters", 0, "先生成一次固定前 N 章，再从相同副本续写 A/B")
	qualityCase        = flag.String("quality-cases", "", "真实模型用例 JSON 或用例目录绝对路径")
	qualityVariant     = flag.String("quality-variant", "", "A/B 提示词目录绝对路径")
	qualityRepeat      = flag.Int("quality-repeat", 1, "每种条件生成的次数")
	qualityTimeout     = flag.Duration("quality-timeout", 45*time.Minute, "每个生成回合的时限")
	ferryModelConfig   = flag.String("ferry-model-config", "", "显式启用真实模型六章生成的配置文件绝对路径")
)

const ferryManifest = "../../evals/cases/quality/ferry_key_six_chapters.json"

type ferryAnswer struct {
	Verdict string `json:"verdict"`
	Sources []struct {
		Chapter int    `json:"chapter"`
		Quote   string `json:"quote"`
	} `json:"sources"`
}

func readFerryAnswers(t *testing.T, path string) map[string]ferryAnswer {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var answers map[string]ferryAnswer
	if err := json.Unmarshal(data, &answers); err != nil {
		t.Fatal(err)
	}
	_, hasA := answers["a"]
	_, hasB := answers["b"]
	if len(answers) != 2 || !hasA || !hasB {
		t.Fatal("答案必须同时包含 a、b 两个版本")
	}
	return answers
}

// resolveFerryEvidence submits only the chapter and literal quote. The same
// resolver used by the editor supplies the accepted version and UTF-16 range.
func resolveFerryEvidence(st *store.Store, answer ferryAnswer) ([]domain.ReviewSource, error) {
	if len(answer.Sources) != 2 {
		return nil, fmt.Errorf("要求两处引文，收到 %d 处", len(answer.Sources))
	}
	review := domain.ReviewEntry{Chapter: 6, Scope: "global"}
	for _, citation := range answer.Sources {
		review.Issues = append(review.Issues, domain.ConsistencyIssue{Source: &domain.ReviewSource{
			Chapter: citation.Chapter, Quote: citation.Quote,
		}})
	}
	st.ResolveReviewSources(&review)
	var verified []domain.ReviewSource
	for _, issue := range review.Issues {
		source := issue.Source
		if source.Status != "verified" || source.Start == nil || source.End == nil || source.ContentHash == "" {
			return nil, fmt.Errorf("第 %d 章引文定位失败 (%s)：%q", source.Chapter, source.Status, source.Quote)
		}
		verified = append(verified, *source)
	}
	return verified, nil
}

func TestFrozenFerryContinuity(t *testing.T) {
	dir := filepath.Join("..", "..", "evals", "fixtures", "ferry-key")
	runFrozenFerry(t, dir, *ferryAnswersPath, map[string]string{"a": "consistent", "b": "contradiction"}, func(edition string, chapter int) string {
		t.Helper()
		name := fmt.Sprintf("%02d.md", chapter)
		if chapter == 3 {
			name = "03-" + edition + ".md"
		}
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	})
}

func TestShiftedFerryContinuity(t *testing.T) {
	dir := filepath.Join("..", "..", "evals", "fixtures", "last-ferry")
	var book struct {
		Chapters []string
		Line     string
		A, B     int
	}
	data, err := os.ReadFile(filepath.Join(dir, "book.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(data, &book); err != nil {
		t.Fatal(err)
	}
	if len(book.Chapters) != 6 || book.A != 2 || book.B != 6 || book.Line == "" {
		t.Fatal("同句移位对照须分别位于第二、六章")
	}
	for _, ch := range book.Chapters {
		if strings.Contains(ch, book.Line) {
			t.Fatal("共同正文已含对照句")
		}
	}
	chapterText := func(edition string, chapter int) string {
		body := book.Chapters[chapter-1]
		if edition == "a" && chapter == book.A || edition == "b" && chapter == book.B {
			cut := strings.LastIndex(body, "\n\n")
			if cut < 0 {
				t.Fatal("移位章缺少插入点")
			}
			body = body[:cut] + "\n\n许舟想：" + book.Line + body[cut:]
		}
		return body
	}
	if *shiftedExportPath != "" {
		if err := os.Mkdir(*shiftedExportPath, 0700); err != nil {
			t.Fatal(err)
		}
		for _, edition := range []string{"a", "b"} {
			var chapters []string
			for ch := 1; ch <= 6; ch++ {
				chapters = append(chapters, chapterText(edition, ch))
			}
			if err := os.WriteFile(filepath.Join(*shiftedExportPath, edition+".md"), []byte(strings.Join(chapters, "\n\n")), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	runFrozenFerry(t, dir, *shiftedAnswersPath, map[string]string{"a": "contradiction", "b": "consistent"}, chapterText)
}

func runFrozenFerry(t *testing.T, dir, submitted string, labels map[string]string, chapterText func(string, int) string) {
	t.Helper()
	reference := readFerryAnswers(t, filepath.Join(dir, "reference.json"))
	for edition, label := range labels {
		if reference[edition].Verdict != label {
			t.Fatalf("%s 标注应为 %s", edition, label)
		}
	}
	var answers map[string]ferryAnswer
	if submitted != "" {
		answers = readFerryAnswers(t, submitted)
		var tp, fp, tn, fn int
		for edition, answer := range answers {
			switch {
			case answer.Verdict == "contradiction" && labels[edition] == "contradiction":
				tp++
			case answer.Verdict == "contradiction":
				fp++
			case answer.Verdict != "consistent":
				t.Fatalf("%s 的判定值无效：%q", edition, answer.Verdict)
			case labels[edition] == "consistent":
				tn++
			default:
				fn++
			}
		}
		t.Logf("提交答案的标签统计：检出=%d 误报=%d 正确放行=%d 漏报=%d。两处引文另行核验。", tp, fp, tn, fn)
	}
	for _, edition := range []string{"a", "b"} {
		t.Run(edition, func(t *testing.T) {
			st := store.NewStore(t.TempDir())
			if err := st.Init(); err != nil {
				t.Fatal(err)
			}
			if err := st.Progress.Init(6); err != nil {
				t.Fatal(err)
			}
			for chapter := 1; chapter <= 6; chapter++ {
				text := chapterText(edition, chapter)
				if err := st.Drafts.SaveFinalChapter(chapter, text); err != nil {
					t.Fatal(err)
				}
				if _, err := st.ChapterRecords.Accept(chapter, domain.ChapterOriginUser, text, domain.ChapterFacts{}, domain.StyleDelta{}); err != nil {
					t.Fatal(err)
				}
				if err := st.Progress.MarkChapterComplete(chapter, domain.WordCount(text), "", ""); err != nil {
					t.Fatal(err)
				}
			}
			col := Collect(st.Dir(), nil)
			if len(col.LoadErrors) > 0 || col.Style.Status != "ok" || col.Style.Stats == nil || col.Style.Stats.Chapters != 6 {
				t.Fatalf("六章文体统计未完成：status=%s errors=%v", col.Style.Status, col.LoadErrors)
			}
			gold := reference[edition]
			required, err := resolveFerryEvidence(st, gold)
			if err != nil {
				t.Fatal(err)
			}
			if required[0].Chapter == required[1].Chapter {
				t.Fatal("两处基准引文须分属不同章")
			}
			for _, source := range required {
				t.Logf("标注 %s，第 %d 章 UTF-16 [%d,%d) %q", gold.Verdict, source.Chapter, *source.Start, *source.End, source.Quote)
			}
			if answers == nil {
				return
			}
			got := answers[edition]
			if got.Verdict != gold.Verdict {
				t.Errorf("知情顺序判断=%q，标注=%q", got.Verdict, gold.Verdict)
			}
			observed, err := resolveFerryEvidence(st, got)
			if err != nil {
				t.Fatal(err)
			}
			for _, need := range required {
				found := false
				for _, have := range observed {
					if have.Chapter == need.Chapter && *have.Start <= *need.Start && *have.End >= *need.End {
						found = true
					}
				}
				if !found {
					t.Errorf("引文未覆盖第 %d 章的知情事实 %q", need.Chapter, need.Quote)
				}
			}
		})
	}
}

func TestFerryQualityManifest(t *testing.T) {
	wanted := map[string]int{"ferry_key_six_chapters": 6, "mountain_vow_six_chapters": 6, "rail_letters_twenty_four_chapters": 24}
	cases, err := LoadCases(filepath.Dir(ferryManifest))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		if n, ok := wanted[c.ID]; ok {
			if c.MaxChapters != n || c.Expect.MinCompletedChapters != n {
				t.Fatalf("%s 需要 %d 章及对应完成契约", c.ID, n)
			}
			delete(wanted, c.ID)
		}
	}
	if len(wanted) != 0 {
		t.Fatalf("缺少用例 %v", wanted)
	}
}

func TestGenerateSixChapterQuality(t *testing.T) {
	generateQuality(t, ferryManifest)
}

func TestGenerateQualityExperiment(t *testing.T) {
	if *qualityCase == "" {
		t.Skip("以 -quality-cases 指定一个用例或用例目录")
	}
	generateQuality(t, *qualityCase)
}

func generateQuality(t *testing.T, manifest string) {
	t.Helper()
	if *ferryModelConfig == "" {
		t.Skip("提供 -ferry-model-config 指定本次真实生成的配置")
	}
	// RunCase may clean its artifact directory. Keep the report for inspection
	// and always allocate a fresh output root outside the author's workspaces.
	out, err := os.MkdirTemp("", "ainovel-ferry-quality-")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("本次产物与报告保存在 %s", out)
	// Fingerprint inputs without placing provider credentials in the report.
	cfg, err := bootstrap.LoadConfigFile(*ferryModelConfig)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(*ferryModelConfig)
	if err != nil {
		t.Fatal(err)
	}
	cases, err := LoadCases(manifest)
	if err != nil {
		t.Fatal(err)
	}
	prompts, err := loadVariant(*qualityVariant)
	if err != nil {
		t.Fatal(err)
	}
	type fingerprint struct{ Case, Baseline, Variant string }
	signatures := map[string]fingerprint{}
	digest := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("%x", sha256.Sum256(b))
	}
	for _, c := range cases {
		style := c.Style
		if style == "" {
			style = cfg.Style
		}
		base := assets.Load(style, assets.LoadOptions{})
		signature := fingerprint{Case: digest(c), Baseline: digest(base)}
		if len(prompts) > 0 {
			if err := applyVariant(&base, prompts); err != nil {
				t.Fatal(err)
			}
			signature.Variant = digest(base)
		}
		signatures[c.ID] = signature
	}
	metadata := map[string]any{"config_sha256": fmt.Sprintf("%x", sha256.Sum256(raw)), "provider": cfg.Provider, "model": cfg.ModelName, "roles": cfg.Roles, "reasoning_effort": cfg.ReasoningEffort, "budget": cfg.Budget, "go_version": runtime.Version(), "timeout": qualityTimeout.String(), "repeat": *qualityRepeat, "shared_prefix_chapters": *qualityPrefix, "signatures": signatures}
	encoded, err := json.MarshalIndent(metadata, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(out, "experiment.json"), encoded, 0600); err != nil {
		t.Fatal(err)
	}
	if *qualityPrefix != 0 {
		if len(cases) != 1 {
			t.Fatal("每次共享前文试验请指定一条用例")
		}
		runSharedPrefixExperiment(t, out, cfg, cases[0], prompts, *qualityPrefix)
		return
	}
	args := []string{"--config", *ferryModelConfig, "--cases", manifest, "--out", out, "--timeout", qualityTimeout.String(), "--repeat", strconv.Itoa(*qualityRepeat)}
	if *qualityVariant != "" {
		args = append(args, "--variant", *qualityVariant)
	}
	if code := Command(args); code != 0 {
		t.Fatalf("生成评测退出码 %d，报告目录 %s", code, out)
	}
}
