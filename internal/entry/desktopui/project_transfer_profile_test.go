package desktopui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/hansshaw/OpenNovel/internal/bootstrap"
)

func TestImportedCustomPresetRemainsEditableAndSelectable(t *testing.T) {
	const preset = "harbor-noir"
	source := newTestServer(t, true)
	source.dataDir = t.TempDir()
	seedChapterEditor(t, source)
	sourceStyles := filepath.Join(source.dataDir, "style", "styles")
	if err := os.MkdirAll(sourceStyles, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sourceStyles, preset+".md"), []byte("写潮线，不解释。"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := saveProject(source.dir, projectInfo{Name: transferTestTitle, StylePreset: preset, StyleReferences: []string{},
		RoleModels: map[string]bootstrap.ModelRef{"writer": {Provider: "other-device", Model: "old-model"}}}); err != nil {
		t.Fatal(err)
	}
	archive := transferExportForTest(t, source, source.dir)
	dest := newTestServer(t, true)
	target := importTransferForTest(t, dest, archive)
	w := request(dest, "POST", "/api/workspaces", mustJSON(t, map[string]string{"path": target}))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	getStyles := func() []string {
		t.Helper()
		w := request(dest, "GET", "/api/config", "")
		var config struct{ Styles []string }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &config) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		return config.Styles
	}
	if !slices.Contains(getStyles(), preset) {
		t.Fatal("project-private preset missing from options")
	}
	for _, style := range []string{preset, "default", preset} {
		w := request(dest, "PATCH", "/api/workspaces", mustJSON(t, map[string]string{"directory": target, "name": "回港", "writingRules": "每场景只跟随一个视角", "stylePreset": style}))
		if w.Code != 200 {
			t.Fatalf("save profile with %s: %d %s", style, w.Code, w.Body.String())
		}
		p, err := readProject(target)
		if err != nil || p.Name != "回港" || p.WritingRules != "每场景只跟随一个视角" || p.StylePreset != style || len(p.RoleModels) != 0 {
			t.Fatalf("stored imported profile %+v, %v", p, err)
		}
		if dest.rt == nil || dest.hostError != "" || dest.cfg.Style != style || dest.cfg.Provider != dest.baseCfg.Provider {
			t.Fatalf("destination host after save: ready=%v style=%s provider=%s error=%s", dest.rt != nil, dest.cfg.Style, dest.cfg.Provider, dest.hostError)
		}
		if !slices.Contains(getStyles(), preset) {
			t.Fatal("could not reselect the book's preset")
		}
	}
	edit := getChapterEditor(t, dest, "1")
	if code, body := saveChapterEditor(dest, "1", map[string]any{"directory": target, "expectedRevision": edit.Revision, "saveContent": true, "content": edit.Content + " 作者在新设备上继续写。"}); code != 200 {
		t.Fatalf("imported manuscript cannot be edited: %d %s", code, body)
	}
}
