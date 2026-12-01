package desktopui

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/hansshaw/OpenNovel/internal/domain"
	"github.com/hansshaw/OpenNovel/internal/store"
	"github.com/hansshaw/OpenNovel/internal/tools"
)

func TestChapterReferencesUsesCurrentProjectAndChapterSelection(t *testing.T) {
	s := newTestServer(t, true)
	st := store.NewStore(s.dir)
	if err := st.Progress.Init(2); err != nil {
		t.Fatal(err)
	}
	if err := st.Progress.MarkChapterComplete(1, 10, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := st.Characters.Save([]domain.Character{{Name: "林舟", Aliases: []string{"阿舟"}}}); err != nil {
		t.Fatal(err)
	}
	if err := st.World.SaveWorldRules([]domain.WorldRule{
		{Rule: "闭港后熄灯", Boundary: "守灯人除外", Keywords: []string{"港口"}, AlwaysInclude: true},
		{Rule: "未来章的揭示", StartChapter: 2},
	}); err != nil {
		t.Fatal(err)
	}
	dir := "?directory=" + url.QueryEscape(s.dir)
	show := request(s, "GET", "/api/chapters/1/references"+dir, "")
	var got struct {
		Directory  string
		Chapter    int
		Characters []domain.Character
		Rules      []tools.WorldRuleDecision
	}
	if show.Code != 200 || json.Unmarshal(show.Body.Bytes(), &got) != nil || got.Directory != s.dir ||
		got.Chapter != 1 || len(got.Characters) != 1 || len(got.Characters[0].Aliases) != 1 ||
		len(got.Rules) != 1 || got.Rules[0].Boundary != "守灯人除外" || len(got.Rules[0].Keywords) != 1 ||
		strings.Contains(show.Body.String(), "未来章") {
		t.Fatalf("unexpected lookup: %d %s", show.Code, show.Body.String())
	}
	for path, expected := range map[string]int{
		"/api/chapters/1/references?directory=elsewhere": 409,
		"/api/chapters/0/references" + dir:               400,
		"/api/chapters/99/references" + dir:              404,
	} {
		if got := request(s, "GET", path, ""); got.Code != expected {
			t.Errorf("%s: status %d", path, got.Code)
		}
	}
}
