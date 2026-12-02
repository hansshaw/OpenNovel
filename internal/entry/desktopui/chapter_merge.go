package desktopui

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/hansshaw/OpenNovel/internal/domain"
	"github.com/hansshaw/OpenNovel/internal/store"
)

type chapterMergeRequest struct {
	VersionID     string `json:"versionId"`
	BaseHash      string `json:"baseHash"`
	CandidateHash string `json:"candidateHash"`
	Selected      []int  `json:"selected"`
	PreviewHash   string `json:"previewHash"`
}

type chapterMergeView struct {
	VersionNumber int                    `json:"versionNumber"`
	VersionID     string                 `json:"versionId"`
	Revision      string                 `json:"revision"`
	BaseHash      string                 `json:"baseHash"`
	CandidateHash string                 `json:"candidateHash"`
	Changes       []domain.ChapterChange `json:"changes,omitempty"`
	Content       string                 `json:"content"`
	PreviewHash   string                 `json:"previewHash,omitempty"`
}

var errChapterMergeInvalid = errors.New("无效的章节合并")

func prepareChapterMerge(st *store.Store, current chapterEditView, req chapterMergeRequest, compare bool) (chapterMergeView, error) {
	var out chapterMergeView
	candidate, err := st.ChapterVersions.Get(current.Chapter, req.VersionID)
	if err != nil {
		return out, err
	}
	if !utf8.ValidString(current.Content) || !utf8.ValidString(candidate.Content) {
		return out, fmt.Errorf("%w：正文不是有效 UTF-8 文本", errChapterMergeInvalid)
	}
	if err := candidate.CheckSelectionBase(current.Content); err != nil {
		return out, fmt.Errorf("%w：%v", errChapterEditChanged, err)
	}
	out.VersionID, out.Revision = candidate.ID, current.Revision
	out.VersionNumber = candidate.Number
	out.BaseHash, out.CandidateHash = domain.ChapterSourceSHA256(current.Content), domain.ChapterSourceSHA256(candidate.Content)
	if !compare && (req.BaseHash != out.BaseHash || req.CandidateHash != out.CandidateHash) {
		return out, fmt.Errorf("%w：原稿或候选已变化，请重新对照勾选", errChapterEditChanged)
	}
	changes := domain.CompareChapterBytes(current.Content, candidate.Content)
	if compare {
		out.Changes = changes
		return out, nil
	}
	out.Content, err = domain.MergeChapterChanges(current.Content, changes, req.Selected)
	if err != nil {
		return out, fmt.Errorf("%w：%v", errChapterMergeInvalid, err)
	}
	if out.Content == current.Content || len(out.Content) > maxWorkbenchBodyBytes || (!current.Manual && strings.TrimSpace(out.Content) == "") {
		return out, fmt.Errorf("%w：合并结果须有改动、符合章节长度与正文要求", errChapterMergeInvalid)
	}
	// Bind the confirmation to this version and this selection even if another
	// version or a different set of changes happens to yield identical prose.
	proof := fmt.Sprintf("%s\n%s\n%s\n%s\n%v\n%s", current.Revision, candidate.ID,
		out.BaseHash, out.CandidateHash, req.Selected, domain.ChapterSourceSHA256(out.Content))
	out.PreviewHash = domain.ChapterSourceSHA256(proof)
	return out, nil
}

// Both reading the change list and previewing a selection take a consistent
// project snapshot. The edit endpoint recomputes the same selection under the
// write lease. Client-supplied text or byte positions never modify a manuscript.
func (s *Server) chapterMergePreview(w http.ResponseWriter, r *http.Request) {
	chapter, err := strconv.Atoi(r.PathValue("chapter"))
	if err != nil || chapter < 1 {
		fail(w, 400, "无效章节")
		return
	}
	var req struct {
		Directory string
		Action    string
		chapterMergeRequest
	}
	if !readJSONLimit(w, r, &req, 1<<20) {
		return
	}
	if req.Action != "compare" && req.Action != "preview" {
		fail(w, 400, "无效的对照操作")
		return
	}
	req.VersionID = r.PathValue("version")
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.versionDirectoryLocked(w, req.Directory) {
		return
	}
	var result chapterMergeView
	err = s.withVersionSnapshotLocked(func() error {
		st := store.NewStore(s.dir)
		current, err := readChapterEdit(st, chapter)
		if err != nil {
			return err
		}
		result, err = prepareChapterMerge(st, current, req.chapterMergeRequest, req.Action == "compare")
		return err
	})
	if err != nil {
		s.chapterEditErrorLocked(w, err)
		return
	}
	reply(w, 200, result)
}
