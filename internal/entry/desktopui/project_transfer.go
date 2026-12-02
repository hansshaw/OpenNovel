package desktopui

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hansshaw/OpenNovel/assets"
	"github.com/hansshaw/OpenNovel/internal/chaptermedia"
	"github.com/hansshaw/OpenNovel/internal/host"
	"github.com/hansshaw/OpenNovel/internal/projecttransfer"
	"github.com/hansshaw/OpenNovel/internal/projectversion"
	"github.com/hansshaw/OpenNovel/internal/stylelibrary"
)

func transferID() string {
	var id [16]byte
	rand.Read(id[:])
	return hex.EncodeToString(id[:])
}

func (s *Server) exportProjectTransfer(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	books := s.booksDir
	s.mu.Unlock()
	stage, err := openTransferStage(r.Context(), books, true)
	if err != nil {
		fail(w, 500, "无法创建作品包暂存目录")
		return
	}
	defer stage.close()
	file, err := os.OpenFile(filepath.Join(stage.dir, "archive.zip"), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		fail(w, 500, "无法创建作品包临时文件")
		return
	}
	defer file.Close()
	s.mu.Lock()
	directory, err := s.readerDirectoryLocked(r.URL.Query().Get("directory"))
	if err != nil || r.URL.Query().Get("directory") == "" {
		s.mu.Unlock()
		fail(w, 400, "请选择书架中的作品")
		return
	}
	if s.closed || s.stopping || s.styleBusy || s.backgroundProjectBusyLocked(directory) || s.projectRunningLocked(directory) {
		s.mu.Unlock()
		fail(w, 409, "请等待作品写入或风格分析结束，再导出迁移包")
		return
	}
	for _, generation := range s.mediaGenerations {
		if generation.directory == directory && generation.cancel != nil {
			s.mu.Unlock()
			fail(w, 409, "请等待本书媒体生成结束后导出")
			return
		}
	}
	var name string
	snapshot := func() error {
		var err error
		name, err = s.writeProjectTransferLocked(r.Context(), directory, file)
		return err
	}
	if directory == s.dir && s.rt != nil {
		err = s.rt.WithProjectSnapshot(snapshot)
	} else if view := s.projectRuntimes[projectKey(directory)]; view != nil && view.rt != nil {
		err = view.rt.WithProjectSnapshot(snapshot)
	} else {
		err = withWorkspaceLease(directory, snapshot)
	}
	if err != nil {
		status := 400
		if errors.Is(err, host.ErrProjectSnapshotBusy) || errors.Is(err, projectversion.ErrRecoveryPending) {
			status = 409
		}
		if errors.Is(err, projecttransfer.ErrLimit) {
			status = 413
		}
		message := s.redactLocked(err.Error())
		s.mu.Unlock()
		fail(w, status, "作品包导出失败："+message)
		return
	}
	s.mu.Unlock()
	info, err := file.Stat()
	if err != nil {
		fail(w, 500, "无法读取作品迁移包")
		return
	}
	if info.Size() > projecttransfer.MaxArchiveBytes {
		fail(w, 413, projecttransfer.ErrLimit.Error())
		return
	}
	if _, err = file.Seek(0, io.SeekStart); err != nil {
		fail(w, 500, "无法读取作品迁移包")
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Length", fmt.Sprint(info.Size()))
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": "OpenNovel-" + name + ".ainovel"}))
	io.Copy(w, file)
}

func (s *Server) writeProjectTransferLocked(ctx context.Context, dir string, out io.Writer) (string, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	pending, err := projectversion.HasPendingRecovery(dir)
	if err != nil {
		return "", err
	}
	if pending {
		return "", projectversion.ErrRecoveryPending
	}
	for _, file := range []string{"meta/pending_commit.json", "meta/pending_revision.json"} {
		if _, err := root.Lstat(file); err == nil {
			return "", projectversion.ErrRecoveryPending
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	var p projectInfo
	raw, err := transferRead(root, "meta/web-project.json", 2<<20)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if raw != nil && json.Unmarshal(raw, &p) != nil {
		return "", projecttransfer.ErrInvalid
	}
	if !validProjectName(p.Name) {
		p.Name = filepath.Base(dir)
		if !validProjectName(p.Name) {
			p.Name = "迁移作品"
		}
	}
	writer := projecttransfer.NewWriter(out)
	// Use the stable typed project record, leaving any old machine path or
	// accidental unknown configuration fields off the wire.
	p.CopiedFrom = ""
	if p.StylePreset == "" && p.Mode != "manual" {
		p.StylePreset = s.baseCfg.Style
	}
	if p.StylePreset != "" {
		name := p.StylePreset
		if !portablePresetName(name) {
			return "", fmt.Errorf("项目风格预设名称无效")
		}
		active, err := s.transferPreset(root, name)
		if err != nil {
			return "", err
		}
		if err := writer.Add(ctx, "style/styles/"+name+".md", bytes.NewReader(active)); err != nil {
			return "", err
		}
	}
	generations := map[int]map[string]chaptermedia.Generation{}
	err = walkStoryFiles(ctx, root, func(rel string, f *os.File) error {
		if strings.HasPrefix(rel, "style/styles/") || rel == "meta/web-project.json" {
			return nil
		}
		if strings.HasPrefix(rel, "media/chapters/") && strings.Contains(rel, "/generated/") {
			ch, err := strconv.Atoi(strings.Split(rel, "/")[2])
			if err != nil {
				return err
			}
			byID := generations[ch]
			if byID == nil {
				jobs, err := chaptermedia.ListGenerations(dir, ch)
				if err != nil {
					return err
				}
				byID = make(map[string]chaptermedia.Generation)
				for _, job := range jobs {
					if job.Status == "completed" {
						byID[job.ID] = job
					}
				}
				generations[ch] = byID
			}
			job, ok := byID[strings.TrimSuffix(path.Base(rel), path.Ext(rel))]
			if !ok {
				return nil
			}
			if path.Ext(rel) == ".json" {
				job.Error = ""
				b, err := json.Marshal(job)
				if err != nil {
					return err
				}
				return writer.Add(ctx, rel, bytes.NewReader(b))
			}
		}
		return writer.Add(ctx, rel, f)
	})
	if err != nil {
		return "", err
	}
	library, err := s.sharedStyleLibraryLocked()
	if err != nil {
		return "", err
	}
	ids, err := selectedStyleIDs(library, dir, p)
	if err != nil {
		return "", err
	}
	if len(ids) > 20 {
		return "", projecttransfer.ErrLimit
	}
	p.StyleReferences = []string{}
	for _, id := range ids {
		source, entryID, err := referenceLibrary(library, dir, id)
		if err != nil {
			return "", err
		}
		entry, err := source.Get(entryID)
		if err != nil {
			return "", err
		}
		styleDir, err := source.Directory(entryID)
		if err != nil {
			return "", err
		}
		localID := transferID()
		if err := packStyle(ctx, writer, localID, entry, styleDir); err != nil {
			return "", err
		}
		p.StyleReferences = append(p.StyleReferences, portableStylePrefix+localID)
	}
	b, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	if err = writer.Add(ctx, "meta/web-project.json", bytes.NewReader(b)); err != nil {
		return "", err
	}
	return p.Name, writer.Close()
}

// Resolve exactly one selected preset through the same project/home/builtin
// precedence used by assets. File reads also check links and exact identity.
func (s *Server) transferPreset(root *os.Root, name string) ([]byte, error) {
	rel := "styles/" + name + ".md"
	if b, err := transferRead(root, "style/"+rel, 4<<20); !errors.Is(err, os.ErrNotExist) {
		return b, err
	}
	home := s.assetLoadOptions(root.Name()).HomeStyleDir
	if home != "" {
		info, err := os.Lstat(home)
		if err == nil {
			if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
				return nil, errCopyUnsafeFile
			}
			dir, err := os.OpenRoot(home)
			if err != nil {
				return nil, err
			}
			defer dir.Close()
			if b, err := transferRead(dir, rel, 4<<20); !errors.Is(err, os.ErrNotExist) {
				return b, err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	if text, ok := assets.Load(name, assets.LoadOptions{}).Styles[name]; ok {
		return []byte(text), nil
	}
	return nil, fmt.Errorf("项目风格预设不可用：%s", name)
}

func transferRead(root *os.Root, rel string, limit int64) ([]byte, error) {
	var b []byte
	err := withTransferFile(root, rel, func(_ string, f *os.File) error {
		var err error
		b, err = io.ReadAll(io.LimitReader(f, limit+1))
		if int64(len(b)) > limit {
			return projecttransfer.ErrLimit
		}
		return err
	})
	return b, err
}

func portablePresetName(name string) bool {
	if name == "" || len(name) > 120 {
		return false
	}
	for _, c := range name {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

// Skip non-story trees before traversal, including nested novels in legacy
// book roots, named project snapshots, and previously embedded style copies.
func walkStoryFiles(ctx context.Context, root *os.Root, visit func(string, *os.File) error) error {
	walk := func(rel string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		knownDir := slices.Contains([]string{".", "chapters", "drafts", "summaries", "reviews", "meta", "meta/chapter_records", "meta/chapter_versions", "meta/snapshots", "media", "media/chapters", "imports", "style", "style/styles", ".ainovel", ".ainovel/rules"}, rel) ||
			strings.HasPrefix(rel, "media/chapters/") && (strings.Count(rel, "/") == 2 || path.Base(rel) == "generated")
		if knownDir && !d.IsDir() {
			return errCopyUnsafeFile
		}
		if d.IsDir() {
			if knownDir {
				return nil
			}
			return fs.SkipDir
		}
		if !projecttransfer.StoryFile(rel) {
			return nil
		}
		return withTransferFile(root, rel, visit)
	}
	if runtime.GOOS == "windows" {
		return filepath.WalkDir(root.Name(), func(name string, d fs.DirEntry, err error) error {
			rel, e := filepath.Rel(root.Name(), name)
			if e != nil {
				return e
			}
			return walk(filepath.ToSlash(rel), d, err)
		})
	}
	return fs.WalkDir(root.FS(), ".", walk)
}

func withTransferFile(root *os.Root, rel string, visit func(string, *os.File) error) error {
	parts := strings.Split(rel, "/")
	for i := range parts {
		info, err := lstatProjectCopyPath(root, root.Name(), strings.Join(parts[:i+1], "/"))
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 || (i < len(parts)-1 && !info.IsDir()) || (i == len(parts)-1 && !info.Mode().IsRegular()) {
			return errCopyUnsafeFile
		}
	}
	f, err := openProjectCopyFile(root, root.Name(), rel)
	if err != nil {
		return err
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil {
		return err
	}
	if !before.Mode().IsRegular() {
		return errCopyUnsafeFile
	}
	if err := visit(rel, f); err != nil {
		return err
	}
	after, err := lstatProjectCopyPath(root, root.Name(), rel)
	if err != nil {
		return err
	}
	if !os.SameFile(before, after) || before.Size() != after.Size() || before.ModTime() != after.ModTime() {
		return fmt.Errorf("导出期间文件已变化：%s", rel)
	}
	return nil
}

func packStyle(ctx context.Context, w *projecttransfer.Writer, id string, entry stylelibrary.Entry, dir string) error {
	if !entry.Ready {
		return fmt.Errorf("作品引用的风格画像无法解析：%s", entry.Name)
	}
	prefix := "meta/portable-styles/entries/" + id + "/"
	entry.ID = id
	b, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	if err = w.Add(ctx, prefix+"entry.json", bytes.NewReader(b)); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	add := func(rel string, f *os.File) error { return w.Add(ctx, prefix+rel, f) }
	if err = withTransferFile(root, "meta/simulation_profile.json", add); err != nil {
		return err
	}
	if _, err = root.Lstat("simulate"); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	return fs.WalkDir(root.FS(), "simulate", func(rel string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return errCopyUnsafeFile
		}
		if d.IsDir() {
			return nil
		}
		switch strings.ToLower(path.Ext(rel)) {
		case ".txt", ".md", ".markdown":
			return withTransferFile(root, rel, add)
		}
		return nil
	})
}

func (s *Server) importProjectTransfer(w http.ResponseWriter, r *http.Request) {
	if r.ContentLength > projecttransfer.MaxArchiveBytes {
		fail(w, 413, projecttransfer.ErrLimit.Error())
		return
	}
	s.mu.Lock()
	books := s.booksDir
	closed := s.closed
	s.mu.Unlock()
	if closed {
		fail(w, 409, "工作台正在关闭")
		return
	}
	stage, err := openTransferStage(r.Context(), books, true)
	if err != nil {
		fail(w, 500, "无法创建迁移暂存目录")
		return
	}
	defer stage.close()
	tmp, err := os.OpenFile(filepath.Join(stage.dir, "archive.zip"), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		fail(w, 500, "无法暂存迁移包")
		return
	}
	defer tmp.Close()
	input := http.MaxBytesReader(w, r.Body, projecttransfer.MaxArchiveBytes)
	size, err := io.Copy(tmp, copyContextReader{r.Context(), input})
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			fail(w, 413, projecttransfer.ErrLimit.Error())
		} else {
			fail(w, 400, "迁移包读取中断")
		}
		return
	}
	if err = os.MkdirAll(books, 0700); err != nil {
		fail(w, 500, "无法创建作品目录")
		return
	}
	info, err := os.Lstat(books)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		fail(w, 400, "作品目录无效")
		return
	}
	staging := filepath.Join(stage.dir, "project")
	if err := os.Mkdir(staging, 0700); err != nil {
		fail(w, 500, "无法创建临时作品")
		return
	}
	root, err := os.OpenRoot(staging)
	if err != nil {
		fail(w, 500, "临时作品无法打开")
		return
	}
	err = projecttransfer.Extract(r.Context(), tmp, size, root)
	root.Close()
	if err != nil {
		if errors.Is(err, projecttransfer.ErrLimit) {
			fail(w, 413, projecttransfer.ErrLimit.Error())
		} else {
			fail(w, 400, "迁移包格式、路径或文件指纹校验失败")
		}
		return
	}
	p, err := prepareTransferredProject(staging)
	if err != nil {
		fail(w, 400, "迁移包作品资料无效："+err.Error())
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.booksDir != books || r.Context().Err() != nil {
		fail(w, 409, "导入已取消")
		return
	}
	target := filepath.Join(books, "import-"+p.ID)
	if _, err = os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		fail(w, 409, "新作品目录已存在")
		return
	}
	if err = os.Rename(staging, target); err != nil {
		fail(w, 500, "新作品发布失败")
		return
	}
	s.broadcastLocked("workspace", nil)
	reply(w, 201, map[string]any{"ok": true, "directory": target, "project": p})
}

func prepareTransferredProject(dir string) (projectInfo, error) {
	p, err := readProject(dir)
	if err != nil {
		return p, err
	}
	if !validProjectName(p.Name) || len(p.StyleReferences) > 20 || (p.Mode != "" && p.Mode != "manual" && p.Mode != "ai") {
		return p, projecttransfer.ErrInvalid
	}
	if p.StylePreset != "" {
		if !portablePresetName(p.StylePreset) {
			return p, projecttransfer.ErrInvalid
		}
		if _, err := os.Stat(filepath.Join(dir, "style", "styles", p.StylePreset+".md")); err != nil {
			return p, fmt.Errorf("迁移包缺少项目风格预设")
		}
	}
	local, err := stylelibrary.OpenSnapshot(filepath.Join(dir, "meta", "portable-styles"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return p, err
	}
	var included []stylelibrary.Entry
	if err == nil {
		included, err = local.List()
		if err != nil {
			return p, err
		}
	}
	if len(included) != len(p.StyleReferences) {
		return p, fmt.Errorf("风格引用数量不符")
	}
	for _, item := range included {
		if !item.Ready || !slices.Contains(p.StyleReferences, portableStylePrefix+item.ID) {
			return p, fmt.Errorf("作品引用的风格资料不完整")
		}
	}
	if _, err := readReaderBook(dir); err != nil {
		return p, err
	}
	// Clear source-machine provider choices. The destination supplies its own
	// configured models and credentials, while per-role writing guidance stays.
	p.RoleModels = nil
	p.CopiedFrom = ""
	p.ID = transferID()
	p.CreatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	p.UpdatedAt = p.CreatedAt
	p.Archived = false
	if err := resetCopiedRun(dir, p.CreatedAt); err != nil {
		return p, err
	}
	return p, saveProject(dir, p)
}
