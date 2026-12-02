package desktopui

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hansshaw/OpenNovel/internal/domain"
	"github.com/hansshaw/OpenNovel/internal/store"
)

func TestChapterMergeOfficialSelectionAndImmutableSources(t *testing.T) {
	const original = "\ufeff茶凉了。\r\n\r\n门外😀有人。\r\n\r\n灯灭了。\r\n"
	const candidate = "\ufeff茶沸了。\r\n\r\n门外😀无人。\r\n\r\n灯亮了。\r\n"
	const wanted = "\ufeff茶沸了。\r\n\r\n门外😀有人。\r\n\r\n灯亮了。\r\n"
	for _, mode := range []string{"manual", "ai"} {
		t.Run(mode, func(t *testing.T) {
			s := newTestServer(t, false)
			var st *store.Store
			if mode == "manual" {
				st = store.NewStore(openManualProject(t, s, manualChapterInput{Title: "夜航", Content: original}))
			} else {
				st = seedChapterEditor(t, s)
				if err := st.Drafts.SaveFinalChapter(1, original); err != nil {
					t.Fatal(err)
				}
				if _, err := st.ChapterRecords.Accept(1, domain.ChapterOriginGenerated, original, domain.ChapterFacts{Title: "夜航", Summary: "保留夜航现场"}, domain.StyleDelta{}); err != nil {
					t.Fatal(err)
				}
			}
			v, err := st.ChapterVersions.Append(1, "夜航", candidate, "", "rewrite")
			if err != nil {
				t.Fatal(err)
			}
			route := "/api/chapters/1/versions/" + v.ID + "/merge"
			compare := func(action string, req chapterMergeRequest, code int) chapterMergeView {
				t.Helper()
				body := struct {
					Directory, Action string
					chapterMergeRequest
				}{s.dir, action, req}
				w := request(s, "POST", route, mustJSON(t, body))
				if w.Code != code {
					t.Fatalf("%s: %d %s", action, w.Code, w.Body.String())
				}
				var response chapterMergeView
				if code == 200 {
					if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
						t.Fatal(err)
					}
				}
				return response
			}
			get := func() string {
				t.Helper()
				b, err := st.Drafts.LoadChapterText(1)
				if err != nil {
					t.Fatal(err)
				}
				return b
			}
			versionsBefore, _ := st.ChapterVersions.List(1, original)
			diff := compare("compare", chapterMergeRequest{}, 200)
			if len(diff.Changes) != 3 {
				t.Fatalf("%+v", diff.Changes)
			}
			sel := chapterMergeRequest{VersionID: v.ID, BaseHash: diff.BaseHash, CandidateHash: diff.CandidateHash, Selected: []int{0, 2}}
			preview := compare("preview", sel, 200)
			if preview.Content != wanted || get() != original {
				t.Fatalf("preview=%q current=%q", preview.Content, get())
			}
			versionsAfter, _ := st.ChapterVersions.List(1, original)
			if len(versionsBefore) != len(versionsAfter) {
				t.Fatal("preview created a version")
			}
			for _, ids := range [][]int{nil, {2, 0}, {1, 1}, {-1}, {9}} {
				bad := sel
				bad.Selected = ids
				compare("preview", bad, 400)
			}
			bad := sel
			bad.CandidateHash = strings.Repeat("0", 64)
			compare("preview", bad, 409)
			sel.PreviewHash = preview.PreviewHash
			commit := func(sel chapterMergeRequest) (int, string) {
				return saveChapterEditor(s, "1", map[string]any{"directory": s.dir, "expectedRevision": diff.Revision, "saveContent": true, "merge": sel})
			}
			bad = sel
			bad.Selected = []int{1}
			if code, _ := commit(bad); code != 409 {
				t.Fatalf("wrong selection %d", code)
			}
			bad = sel
			bad.PreviewHash = ""
			if code, _ := commit(bad); code != 400 {
				t.Fatalf("missing proof %d", code)
			}
			if code, _ := saveChapterEditor(s, "1", map[string]any{"directory": s.dir, "expectedRevision": diff.Revision, "saveContent": true, "merge": sel, "content": "unreviewed client text"}); code != 400 {
				t.Fatalf("client overrode server-composed manuscript: %d", code)
			}
			// An external version-file edit that only changes candidate line
			// endings still passes the legacy canonical hash. It must invalidate
			// both preview and confirmation under the exact-source policy.
			path := filepath.Join(st.Dir(), "meta", "chapter_versions", "000001.json")
			archive, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			oldText, _ := json.Marshal(candidate)
			newText, _ := json.Marshal(strings.ReplaceAll(candidate, "\r\n", "\n"))
			altered := bytes.Replace(archive, oldText, newText, 1)
			if bytes.Equal(archive, altered) {
				t.Fatal("missing candidate fixture")
			}
			if err := os.WriteFile(path, altered, 0o644); err != nil {
				t.Fatal(err)
			}
			compare("preview", sel, 409)
			if code, _ := commit(sel); code != 409 {
				t.Fatalf("stale candidate: %d", code)
			}
			if err := os.WriteFile(path, archive, 0o644); err != nil {
				t.Fatal(err)
			}
			// The legacy content hash normalizes BOM and CRLF; this exact change must still invalidate the preview.
			if err := st.Drafts.SaveFinalChapter(1, strings.TrimPrefix(original, "\ufeff")); err != nil {
				t.Fatal(err)
			}
			compare("preview", sel, 409)
			if code, _ := commit(sel); code != 409 {
				t.Fatalf("stale %d", code)
			}
			if err := st.Drafts.SaveFinalChapter(1, original); err != nil {
				t.Fatal(err)
			}
			codes := make(chan int, 2)
			var wg sync.WaitGroup
			for range 2 {
				wg.Add(1)
				go func() { defer wg.Done(); code, _ := commit(sel); codes <- code }()
			}
			wg.Wait()
			close(codes)
			ok, conflict := 0, 0
			for code := range codes {
				switch code {
				case 200:
					ok++
				case 409:
					conflict++
				default:
					t.Fatalf("unexpected commit status %d", code)
				}
			}
			if ok != 1 || conflict != 1 || get() != wanted {
				t.Fatalf("accepted=%d conflict=%d manuscript=%q", ok, conflict, get())
			}
			history, err := st.ChapterVersions.List(1, get())
			if err != nil {
				t.Fatal(err)
			}
			var archived domain.ChapterVersion
			mergedCount := 0
			for _, entry := range history {
				if entry.Content == original {
					archived = entry
				}
				if entry.Kind == "merge" {
					mergedCount++
					if !entry.Active || entry.Content != wanted {
						t.Fatal(entry)
					}
				}
			}
			if mergedCount != 1 || archived.ID == "" {
				t.Fatal(history)
			}
			if full, err := st.ChapterVersions.Get(1, v.ID); err != nil || full.Content != candidate {
				t.Fatal("lost candidate", err)
			}
			state := getChapterEditor(t, s, "1")
			if state.SyncRequired != (mode == "ai") {
				t.Fatal("facts gate", state.SyncRequired)
			}
			if mode == "ai" {
				record, err := st.ChapterRecords.Load(1)
				if err != nil || record.Content != domain.NormalizeChapterContent(original) {
					t.Fatal("facts changed during merge", err)
				}
			}
			// Restore the original through the unchanged whole-version route.
			w := request(s, "POST", "/api/chapters/1/versions/"+archived.ID+"/apply", mustJSON(t, map[string]any{"directory": s.dir, "expectedContentHash": domain.ChapterContentSHA256(wanted)}))
			if w.Code != 202 {
				t.Fatal(w.Code, w.Body.String())
			}
			s.mu.Lock()
			done := s.jobDone
			s.mu.Unlock()
			if done != nil {
				select {
				case <-done:
				case <-time.After(3 * time.Second):
					t.Fatal("restoring version did not finish")
				}
			}
			if get() != original {
				t.Fatalf("restored %q", get())
			}
		})
	}
}
