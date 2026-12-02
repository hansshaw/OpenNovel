package projecttransfer

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func wireFile(name, text string) File {
	sum := sha256.Sum256([]byte(text))
	return File{Path: name, Size: int64(len(text)), SHA256: hex.EncodeToString(sum[:])}
}

func TestExtractChecksPathsAndManifestAsAWhole(t *testing.T) {
	project := wireFile("meta/web-project.json", "{}")
	chapter := wireFile("chapters/01.md", "铜铃")
	for _, tc := range []struct {
		name    string
		files   []File
		extra   bool
		badHash bool
		link    bool
	}{
		{name: "wrong digest", files: []File{project, chapter}, badHash: true},
		{name: "undeclared payload", files: []File{project}, extra: true},
		{name: "declared twice", files: []File{project, project}},
		{name: "path outside project", files: []File{project, wireFile("../outside", "")}},
		{name: "windows path", files: []File{project, wireFile("C:\\Users\\secrets", "")}},
		{name: "global configuration", files: []File{project, wireFile("config.json", "")}},
		{name: "named snapshot", files: []File{project, wireFile("meta/versions/01.json", "")}},
		{name: "link as chapter", files: []File{project, chapter}, link: true},
		{name: "case alias", files: []File{project, wireFile("style/voice.MD", "")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var b bytes.Buffer
			w := zip.NewWriter(&b)
			m := Manifest{Format: formatName, Version: 1, Files: tc.files}
			for _, f := range tc.files {
				h := &zip.FileHeader{Name: "project/" + f.Path}
				if tc.link && f.Path == chapter.Path {
					h.SetMode(os.ModeSymlink | 0777)
				}
				out, err := w.CreateHeader(h)
				if err != nil {
					t.Fatal(err)
				}
				switch f.Path {
				case project.Path:
					out.Write([]byte("{}"))
				case chapter.Path:
					out.Write([]byte("铜铃"))
				}
			}
			if tc.badHash {
				m.Files[1].SHA256 = project.SHA256
			}
			if tc.extra {
				a, _ := w.Create("project/chapters/01.md")
				a.Write([]byte("铜铃"))
			}
			manifest, _ := w.Create("manifest.json")
			json.NewEncoder(manifest).Encode(m)
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}
			parent := t.TempDir()
			dest := filepath.Join(parent, "stage")
			if err := os.Mkdir(dest, 0700); err != nil {
				t.Fatal(err)
			}
			root, err := os.OpenRoot(dest)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			if err := Extract(context.Background(), bytes.NewReader(b.Bytes()), int64(b.Len()), root); !errors.Is(err, ErrInvalid) {
				t.Fatalf("expected invalid, got %v", err)
			}
			if _, err := os.Stat(filepath.Join(parent, "outside")); !os.IsNotExist(err) {
				t.Fatal("write outside unpublished staging area")
			}
		})
	}
}

func TestPortableScope(t *testing.T) {
	for _, p := range []string{"timeline.json", "meta/cast_ledger.json", "meta/reader-progress.json", "meta/chapter_versions/000002.json", "style/anti-ai-tone.md", ".ainovel/rules/作者偏好.md", "media/chapters/000001/generated/00000000000000000000000000000001.wav", "media/chapters/000001/generated/00000000000000000000000000000001.mp4"} {
		if !StoryFile(p) {
			t.Errorf("lost durable file: %s", p)
		}
	}
	for _, p := range []string{"config.json", "book/chapters/01.md", "logs/web.log", "meta/runtime/queue.jsonl", "meta/pending_commit.json", ".ainovel.lock", ".ainovel/config.json", "meta/versions/manifest.json", ".ainovel/rules/.secret.md", "style/credentials.md"} {
		if StoryFile(p) {
			t.Errorf("unexpectedly exported: %s", p)
		}
	}
}
