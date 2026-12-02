package desktopui

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hansshaw/OpenNovel/internal/chaptermedia"
	"github.com/hansshaw/OpenNovel/internal/domain"
	"github.com/hansshaw/OpenNovel/internal/store"
)

const transferTestTitle = "TransferQA 离线迁移"
const transferBody = "船灯亮起，阿岚在码头发现一只蓝铜铃。"
const transferOldBody = "码头曾挂着一只铜铃。"
const transferVoice = "写水面时先写浪尖"
const transferAudioID = "000000000000000000000000000000ab"

func seedTransferProject(t *testing.T, s *Server) {
	t.Helper()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	dir := s.dir
	st := store.NewStore(dir)
	check(st.Init())
	check(st.Outline.SaveOutline([]domain.OutlineEntry{{Chapter: 1, Title: "铜铃"}}))
	check(st.Progress.Init(1))
	check(st.Progress.MarkChapterComplete(1, len([]rune(transferBody)), "", ""))
	check(st.Drafts.SaveFinalChapter(1, transferBody))
	_, err := st.ChapterRecords.Accept(1, domain.ChapterOriginGenerated, transferBody, domain.ChapterFacts{Title: "铜铃", Summary: "码头发现了铜铃", ForeshadowUpdates: []domain.ForeshadowUpdate{{ID: "铜铃", Action: "plant", Description: "蓝铜铃", Quote: "一只蓝铜铃"}}}, domain.StyleDelta{})
	check(err)
	_, err = st.ChapterVersions.EnsureCurrent(1, "铜铃", transferBody)
	check(err)
	_, err = st.ChapterVersions.Append(1, "旧稿", transferOldBody, "试写", "candidate")
	check(err)
	progress := defaultReaderProgress()
	progress.Offset = .61
	progress.Bookmarks = []readerBookmark{{Chapter: 1, Offset: .47, Label: "码头上的铜铃"}}
	b, err := json.Marshal(progress)
	check(err)
	check(os.WriteFile(filepath.Join(dir, "meta", "reader-progress.json"), b, 0600))
	img := chapterMediaPNG(t)
	upload, err := chaptermedia.Prepare(img, "铜铃.png")
	check(err)
	_, err = chaptermedia.Add(dir, 1, upload, "一枚蓝铜铃", "chapter-end")
	check(err)
	mp3 := generationMP3()
	sum := sha256.Sum256(mp3)
	check(chaptermedia.SaveGeneration(dir, chaptermedia.Generation{ID: transferAudioID, Chapter: 1, Kind: "audio", Source: "final", SourceSHA256: domain.ChapterSourceSHA256(transferBody), Model: "test-audio", Status: "completed", Progress: 100, MIME: "audio/mpeg", Bytes: len(mp3), SHA256: hex.EncodeToString(sum[:])}, mp3))
	lib := referenceTestLibrary(t, s)
	style := referenceTestEntry(t, lib, "港口笔记", transferVoice)
	refdir, err := lib.Directory(style.ID)
	check(err)
	check(os.WriteFile(filepath.Join(refdir, "simulate", "港口.md"), []byte("灯塔外有一道潮线。"), 0600))
	_ = referenceTestEntry(t, lib, "无关书的共享风格", "unrelated-secret-style")
	check(saveProject(dir, projectInfo{Name: transferTestTitle, Mode: "manual", StylePreset: "default", StyleReferences: []string{style.ID}}))
	check(os.WriteFile(filepath.Join(dir, "config.json"), []byte("local-secret-key"), 0600))
	check(os.MkdirAll(filepath.Join(dir, "meta", "versions"), 0700))
	check(os.WriteFile(filepath.Join(dir, "meta", "versions", "hidden.txt"), []byte("snapshot-private"), 0600))
}
func transferExportForTest(t *testing.T, s *Server, dir string) []byte {
	t.Helper()
	w := request(s, "GET", "/api/workspaces/transfer/export?directory="+url.QueryEscape(dir), "")
	if w.Code != 200 {
		t.Fatalf("export: %d %s", w.Code, w.Body.String())
	}
	return w.Body.Bytes()
}
func postTransferForTest(s *Server, data []byte) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "http://127.0.0.1:8080/api/workspaces/transfer/import", bytes.NewReader(data))
	r.Header.Set("Content-Type", "application/octet-stream")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w
}
func importTransferForTest(t *testing.T, s *Server, data []byte) string {
	t.Helper()
	w := postTransferForTest(s, data)
	var out struct {
		Directory string
		Project   projectInfo
	}
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Project.Name != transferTestTitle || out.Directory == "" {
		t.Fatalf("import: %d %s", w.Code, w.Body.String())
	}
	return out.Directory
}

func verifyTransferProject(t *testing.T, s *Server, dir string) {
	t.Helper()
	st := store.NewStore(dir)
	body, err := st.Drafts.LoadChapterText(1)
	if err != nil || body != transferBody {
		t.Fatalf("chapter %q, %v", body, err)
	}
	evidence, err := st.ChapterForeshadowEvidence(1)
	if err != nil || len(evidence) != 1 || evidence[0].Source.Status != "verified" {
		t.Fatalf("clue %+v %v", evidence, err)
	}
	book, err := readReaderBook(dir)
	if err != nil || book.Progress.Offset != .61 || len(book.Progress.Bookmarks) != 1 || book.Progress.Bookmarks[0].Label != "码头上的铜铃" || book.Progress.Bookmarks[0].Offset != .47 {
		t.Fatalf("bookmarks %+v %v", book.Progress, err)
	}
	imgs, err := chaptermedia.List(dir, 1)
	if err != nil || len(imgs) != 1 {
		t.Fatalf("image list %+v %v", imgs, err)
	}
	_, data, err := chaptermedia.Read(dir, 1, imgs[0].ID)
	if err != nil || !bytes.Equal(data, chapterMediaPNG(t)) {
		t.Fatalf("image unreadable: %v", err)
	}
	_, audio, err := chaptermedia.ReadGeneration(dir, 1, transferAudioID)
	if err != nil || !bytes.Equal(audio, generationMP3()) {
		t.Fatalf("audio unreadable: %v", err)
	}
	refs, err := s.styleReferenceProvider(dir)()
	if err != nil || len(refs) != 1 || refs[0].Name != "港口笔记" {
		t.Fatalf("style %+v %v", refs, err)
	}
	styleJSON, _ := json.Marshal(refs)
	if !bytes.Contains(styleJSON, []byte(transferVoice)) {
		t.Fatalf("missing style profile: %s", styleJSON)
	}
	p, err := readProject(dir)
	if err != nil {
		t.Fatal(err)
	}
	source, id, err := referenceLibrary(nil, dir, p.StyleReferences[0])
	if err != nil {
		t.Fatal(err)
	}
	sourceDir, err := source.Directory(id)
	if err != nil {
		t.Fatal(err)
	}
	sample, err := os.ReadFile(filepath.Join(sourceDir, "simulate", "港口.md"))
	if err != nil || string(sample) != "灯塔外有一道潮线。" {
		t.Fatal("missing style source", err)
	}
	versions, err := st.ChapterVersions.List(1, body)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range versions {
		if v.Content == transferOldBody {
			_, err = st.ChapterVersions.Apply(1, v.ID, domain.ChapterContentSHA256(body))
			if err != nil {
				t.Fatal(err)
			}
			got, err := st.Drafts.LoadChapterText(1)
			if err != nil || got != transferOldBody {
				t.Fatal("failed to restore old version", err)
			}
			return
		}
	}
	t.Fatalf("old chapter version missing: %+v", versions)
}

func TestProjectTransferRoundTrip(t *testing.T) {
	src := newTestServer(t, false)
	seedTransferProject(t, src)
	bundle := transferExportForTest(t, src, src.dir)
	if p := os.Getenv("OPENNOVEL_TRANSFER_EXPORT"); p != "" {
		if err := os.WriteFile(p, bundle, 0600); err != nil {
			t.Fatal(err)
		}
	}
	z, err := zip.NewReader(bytes.NewReader(bundle), int64(len(bundle)))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range z.File {
		if strings.Contains(f.Name, ".ainovel.lock") || strings.Contains(f.Name, "config.json") || strings.Contains(f.Name, "/versions/") {
			t.Fatalf("unexpected private file %s", f.Name)
		}
	}
	dst := newTestServer(t, false)
	initial := dst.dir
	first := importTransferForTest(t, dst, bundle)
	second := importTransferForTest(t, dst, bundle)
	if first == second || dst.dir != initial {
		t.Fatalf("import replaced existing book: %s %s", first, second)
	}
	returned := transferExportForTest(t, dst, first)
	if p := os.Getenv("OPENNOVEL_TRANSFER_RETURN"); p != "" {
		returned, err = os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
	}
	back := importTransferForTest(t, src, returned)
	verifyTransferProject(t, src, back)
	verifyTransferProject(t, dst, first)
	for _, dir := range []string{second, src.dir} {
		body, err := store.NewStore(dir).Drafts.LoadChapterText(1)
		if err != nil || body != transferBody {
			t.Fatal("a sibling's restore changed the source", err)
		}
	}
	if got, err := referenceTestLibrary(t, dst).List(); err != nil || len(got) != 0 {
		t.Fatalf("import modified the global style library: %+v %v", got, err)
	}
}

func TestTransferRejectsBusySourceAndDamagedUpload(t *testing.T) {
	s := newTestServer(t, false)
	seedTransferProject(t, s)
	lease, err := acquireWorkspaceLease(s.dir, false)
	if err != nil {
		t.Fatal(err)
	}
	w := request(s, http.MethodGet, "/api/workspaces/transfer/export?directory="+url.QueryEscape(s.dir), "")
	lease.Close()
	if w.Code != 409 {
		t.Fatalf("locked: %d %s", w.Code, w.Body.String())
	}
	before := s.projectDirectoriesLocked()
	if w = postTransferForTest(s, []byte("incomplete upload")); w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	if len(s.projectDirectoriesLocked()) != len(before) {
		t.Fatal("published incomplete book")
	}
}

func TestTransferCleansInterruptedStagingAndKeepsLiveOperation(t *testing.T) {
	books := filepath.Join(t.TempDir(), "books")
	ctx := context.Background()
	stale, err := openTransferStage(ctx, books, true)
	if err != nil {
		t.Fatal(err)
	}
	live, err := openTransferStage(ctx, books, true)
	if err != nil {
		t.Fatal(err)
	}
	defer live.close()
	if err := os.WriteFile(filepath.Join(stale.dir, "archive.zip"), []byte("truncated transfer"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := stale.lease.Close(); err != nil {
		t.Fatal(err)
	} // Abrupt process termination releases only the OS lock.
	if _, err := openTransferStage(ctx, books, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale.dir); !os.IsNotExist(err) {
		t.Fatalf("crash residue remained: %v", err)
	}
	if _, err := os.Stat(live.dir); err != nil {
		t.Fatalf("live concurrent transfer was removed: %v", err)
	}
}

func TestTransferMissingReferenceCannotProducePartialBook(t *testing.T) {
	s := newTestServer(t, false)
	if err := saveProject(s.dir, projectInfo{Name: "引用失效", Mode: "manual", StyleReferences: []string{"00000000000000000000000000000000"}}); err != nil {
		t.Fatal(err)
	}
	w := request(s, "GET", "/api/workspaces/transfer/export?directory="+url.QueryEscape(s.dir), "")
	if w.Code != 400 || w.Header().Get("Content-Type") == "application/zip" {
		t.Fatalf("missing style silently exported: %d %s", w.Code, w.Body.String())
	}
	files, err := os.ReadDir(transferSessionsDir(s.booksDir))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if f.IsDir() {
			t.Fatalf("partial archive still visible: %s", f.Name())
		}
	}
}

func TestTransferRejectsLinksUnderAcceptedStoryPaths(t *testing.T) {
	s := newTestServer(t, false)
	private := filepath.Join(t.TempDir(), "source.txt")
	if err := os.WriteFile(private, []byte("private-contents"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(s.dir, "chapters"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(private, filepath.Join(s.dir, "chapters", "01.md")); err != nil {
		t.Skip(err)
	}
	w := request(s, "GET", "/api/workspaces/transfer/export?directory="+url.QueryEscape(s.dir), "")
	if w.Code == 200 || strings.Contains(w.Body.String(), "private-contents") {
		t.Fatalf("accepted linked chapter: %d", w.Code)
	}
}
