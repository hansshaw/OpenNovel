package desktopui

import (
	"net/http"
	"strconv"

	"github.com/hansshaw/OpenNovel/internal/store"
	"github.com/hansshaw/OpenNovel/internal/tools"
)

// Keep the lookup usable while the author has an unsaved chapter open. Only
// return reference material; the audit trail and other chapters are unnecessary.
func (s *Server) chapterReferences(w http.ResponseWriter, r *http.Request) {
	chapter, err := strconv.Atoi(r.PathValue("chapter"))
	if err != nil {
		fail(w, http.StatusBadRequest, "无效章节")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.chapterDirectoryLocked(w, r.URL.Query().Get("directory"), chapter, false) {
		return
	}
	st := store.NewStore(s.dir)
	characters, err := st.Characters.Load()
	if err != nil {
		fail(w, http.StatusInternalServerError, "人物档案读取失败："+s.redactLocked(err.Error()))
		return
	}
	rules, err := st.World.LoadWorldRules()
	if err != nil {
		fail(w, http.StatusInternalServerError, "世界规则读取失败："+s.redactLocked(err.Error()))
		return
	}
	preview, err := tools.ChapterWorldRuleSelection(st, chapter, rules)
	if err != nil {
		fail(w, http.StatusInternalServerError, "章节设定读取失败："+s.redactLocked(err.Error()))
		return
	}
	reply(w, http.StatusOK, map[string]any{"directory": s.dir, "chapter": chapter, "characters": characters, "rules": preview.Included})
}
