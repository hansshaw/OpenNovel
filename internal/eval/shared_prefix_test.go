package eval

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hansshaw/OpenNovel/assets"
	"github.com/hansshaw/OpenNovel/internal/bootstrap"
	"github.com/hansshaw/OpenNovel/internal/host"
	"github.com/hansshaw/OpenNovel/internal/store"
)

// Materialize one shared prefix with the actual Host, stop it, and continue
// only copies. Repeats share the same setup as well as the same manuscript.
func runSharedPrefixExperiment(t *testing.T, out string, cfg bootstrap.Config, c Case, prompts map[string]string, count int) {
	t.Helper()
	if count < 1 || count >= c.MaxChapters || len(prompts) == 0 || *qualityRepeat < 1 {
		t.Fatal("共享前文 A/B 须提供 variant、正数 repeat，且前文章数介于 1 与目标章数之间")
	}
	style := c.Style
	if style == "" {
		style = cfg.Style
	}
	cfg.Style = style
	base := assets.Load(style, assets.LoadOptions{})
	variant := assets.Load(style, assets.LoadOptions{})
	if err := applyVariant(&variant, prompts); err != nil {
		t.Fatal(err)
	}
	start := c
	start.MaxChapters = count
	prefix := filepath.Join(out, "prefix", c.ID)
	if err := RunCase(cfg, base, start, RunOptions{OutputDir: prefix, Timeout: *qualityTimeout}); err != nil {
		t.Fatal(err)
	}
	prior := Collect(prefix, nil)
	if len(prior.LoadErrors) > 0 || prior.Progress == nil || len(prior.Progress.CompletedChapters) != count || prior.Pending["pending_commit"] {
		t.Fatalf("未得到可续写的 %d 章前缀：errors=%v，pending=%v", count, prior.LoadErrors, prior.Pending)
	}
	var signatures [][32]byte
	for ch := 1; ch <= count; ch++ {
		ok, err := prior.HasCheckpoint(fmt.Sprintf("chapter:%d:commit", ch))
		if err != nil || !ok {
			t.Fatalf("前文章节 %d 缺少提交检查点：%v", ch, err)
		}
		body, err := store.NewStore(prefix).Drafts.LoadChapterText(ch)
		if err != nil || body == "" {
			t.Fatalf("前文章节 %d 不可用", ch)
		}
		signatures = append(signatures, sha256.Sum256([]byte(body)))
	}
	var runs []RunResult
	var deltas []Delta
	for i := 1; i <= *qualityRepeat; i++ {
		var pair [2]Result
		for j := 0; j < 2; j++ {
			index := (i - 1 + j) % 2
			arm, bundle := ArmBaseline, base
			if index == 1 {
				arm, bundle = ArmVariant, variant
			}
			dir := runDir(out, c.ID, arm, i, *qualityRepeat)
			err := resumePrefix(cfg, bundle, c, prefix, dir, *qualityTimeout)
			for ch, digest := range signatures {
				body, readErr := store.NewStore(dir).Drafts.LoadChapterText(ch + 1)
				if readErr != nil || sha256.Sum256([]byte(body)) != digest {
					err = fmt.Errorf("续写改变了冻结的第 %d 章：%v", ch+1, readErr)
					break
				}
			}
			col := Collect(dir, err)
			// Host reloads the book's cumulative usage. A prefix was paid for once;
			// the downstream report counts only work performed by each arm.
			col.ToolCalls -= prior.ToolCalls
			col.Usage.Input -= prior.Usage.Input
			col.Usage.Output -= prior.Usage.Output
			col.Usage.CacheRead -= prior.Usage.CacheRead
			col.Usage.CacheWrite -= prior.Usage.CacheWrite
			col.Usage.CostUSD -= prior.Usage.CostUSD
			col.Usage.MissingUsage -= prior.Usage.MissingUsage
			if col.Usage.Input < 0 || col.Usage.Output < 0 || col.Usage.CostUSD < -1e-8 || col.ToolCalls < 0 {
				col.LoadErrors = append(col.LoadErrors, "续写期间累计用量回退，无法核算增量")
			}
			res := Grade(c, col)
			res.Arm, res.Repeat = arm, i
			pair[index] = res
			runs = append(runs, RunResult{Arm: arm, Repeat: i, Result: res})
		}
		deltas = append(deltas, GradeDelta(c, pair[0], pair[1]))
	}
	suite := Aggregate(time.Now().Format("20060102-150405"), "ab", filepath.Base(*qualityVariant), *qualityRepeat, []CaseResult{NewABCaseResult(c, runs, deltas)})
	suite.SharedPrefixChapters = count
	suite.SharedPrefixUsage = &prior.Usage
	if err := WriteReport(suite, out); err != nil {
		t.Fatal(err)
	}
	if suite.Gate == Fail {
		t.Fatalf("共享前文 A/B 未通过，详见 %s", filepath.Join(out, "report.md"))
	}
}

func resumePrefix(cfg bootstrap.Config, bundle assets.Bundle, c Case, prefix, dir string, timeout time.Duration) error {
	if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
		return err
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	if err := os.CopyFS(dir, os.DirFS(prefix)); err != nil {
		return err
	}
	cfg.OutputDir = dir
	eng, err := host.New(cfg, bundle, host.WithFileLog("headless.log", false))
	if err != nil {
		return err
	}
	defer eng.Close()
	if err := eng.FileLogError(); err != nil {
		return err
	}
	label, err := eng.Resume()
	if err != nil {
		return err
	}
	if label == "" {
		return fmt.Errorf("前文缺少可恢复的运行状态")
	}
	return drive(eng, c.MaxChapters, RunOptions{Timeout: timeout})
}

// Exercise the real clone, Host setup, and resume refusal without a provider.
// A complete source cannot be resumed, and a failed arm must leave it intact.
func TestSharedPrefixCloneIsIndependent(t *testing.T) {
	prefix := t.TempDir()
	st := store.NewStore(prefix)
	if err := st.Init(); err != nil {
		t.Fatal(err)
	}
	if err := st.Progress.Init(1); err != nil {
		t.Fatal(err)
	}
	const body = "封存的第一章。"
	if err := st.Drafts.SaveFinalChapter(1, body); err != nil {
		t.Fatal(err)
	}
	if err := st.Progress.MarkChapterComplete(1, 7, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := st.Progress.MarkComplete(); err != nil {
		t.Fatal(err)
	}
	cfg := bootstrap.Config{Provider: "local", ModelName: "fixture", Providers: map[string]bootstrap.ProviderConfig{"local": {Type: "openai", BaseURL: "http://127.0.0.1:1", Models: []bootstrap.ModelConfig{{Name: "fixture"}}}}}
	cfg.FillDefaults()
	dir := filepath.Join(t.TempDir(), "copy")
	err := resumePrefix(cfg, assets.Load(cfg.Style, assets.LoadOptions{}), Case{MaxChapters: 2}, prefix, dir, time.Second)
	if err == nil || err.Error() != "前文缺少可恢复的运行状态" {
		t.Fatalf("expected a complete-book refusal, got %v", err)
	}
	copy := store.NewStore(dir)
	original, err := copy.Drafts.LoadChapterText(1)
	if err != nil || original != body {
		t.Fatalf("copy=%q error=%v", original, err)
	}
	if err := copy.Drafts.SaveFinalChapter(1, "分支改动"); err != nil {
		t.Fatal(err)
	}
	original, err = st.Drafts.LoadChapterText(1)
	if err != nil || original != body {
		t.Fatalf("source changed: %q error=%v", original, err)
	}
}
