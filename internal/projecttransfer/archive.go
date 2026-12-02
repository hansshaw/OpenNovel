// Package projecttransfer implements the portable, offline OpenNovel project archive.
package projecttransfer

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const MaxArchiveBytes int64 = 512 << 20
const maxTotalBytes int64 = 1 << 30
const maxFileBytes int64 = 128 << 20
const maxManifestBytes = 8 << 20
const maxFiles = 20000
const formatName = "opennovel-project"

var ErrInvalid = errors.New("作品迁移包格式或文件校验无效")
var ErrLimit = errors.New("作品迁移包超过文件数量或容量上限")

type File struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type Manifest struct {
	Format  string `json:"format"`
	Version int    `json:"version"`
	Files   []File `json:"files"`
}

// List durable data from the book explicitly: a copied application directory
// may also contain credentials, other projects, process logs or named snapshots.
var storyNames = map[string]bool{
	"book.md": true, "premise.md": true, "characters.md": true, "characters.json": true,
	"world_rules.md": true, "world_rules.json": true, "outline.md": true, "outline.json": true,
	"layered_outline.md": true, "layered_outline.json": true, "relationship_state.md": true,
	"relationship_state.json": true, "foreshadow_ledger.md": true, "foreshadow_ledger.json": true,
	"timeline.md": true, "timeline.json": true, "timeline.jsonl": true,
	"meta/format.json": true, "meta/book.json": true, "meta/web-project.json": true, "meta/web-cocreate.json": true,
	"meta/run.json": true, "meta/progress.json": true, "meta/compass.json": true, "meta/foundation_audit.json": true,
	"meta/last_commit.json": true, "meta/last_review.json": true, "meta/simulation_profile.json": true,
	"meta/style_rules.json": true, "meta/user_rules.json": true, "meta/author_revision_style.json": true,
	"meta/outline_feedback_resolution.json": true, "meta/outline_feedback.jsonl": true, "meta/checkpoints.jsonl": true,
	"meta/reader-progress.json": true, "meta/reader-source.json": true, "meta/cast_ledger.json": true,
	"meta/state_changes.json": true, "meta/state_changes.jsonl": true, "imports/reader-original.pdf": true,
	"style/voice.md": true, "style/anti-ai-tone.md": true,
}

var storyPaths = []*regexp.Regexp{
	regexp.MustCompile(`^chapters/[0-9]+\.md$`),
	regexp.MustCompile(`^drafts/[0-9]+\.(?:draft\.md|plan\.json)$`),
	regexp.MustCompile(`^summaries/(?:[0-9]+|arc-v[0-9]+a[0-9]+|vol-v[0-9]+)\.json$`),
	regexp.MustCompile(`^reviews/[0-9]+(?:-global)?\.json$`),
	regexp.MustCompile(`^meta/(?:chapter_records|chapter_versions)/[0-9]+\.json$`),
	regexp.MustCompile(`^meta/snapshots/v[0-9]+a[0-9]+\.json$`),
	regexp.MustCompile(`^media/chapters/[0-9]+/(?:manifest\.json|[a-f0-9]{32}\.(?:png|jpg|gif|webp))$`),
	regexp.MustCompile(`^media/chapters/[0-9]+/generated/[a-f0-9]{32}\.(?:json|mp3|wav|mp4)$`),
	regexp.MustCompile(`^style/styles/[a-z0-9-]+\.md$`),
	regexp.MustCompile(`^\.ainovel/rules/[^/.][^/]*\.md$`),
}

var stylePath = regexp.MustCompile(`^meta/portable-styles/entries/[a-f0-9]{32}/(?:entry\.json|meta/simulation_profile\.json|simulate/(?:[^/]+/)*[^/]+(?i:\.(?:txt|md|markdown)))$`)

func regularPath(p string) bool {
	if !utf8.ValidString(p) || !fs.ValidPath(p) || p == "." || len(p) > 768 || !filepath.IsLocal(filepath.FromSlash(p)) || strings.ContainsAny(p, "\\:<>|\"?*") || strings.IndexFunc(p, unicode.IsControl) >= 0 {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if len(part) > 240 || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return false
		}
		base, _, _ := strings.Cut(strings.ToUpper(part), ".")
		switch base {
		case "CON", "NUL", "AUX", "PRN", "CONIN$", "CONOUT$":
			return false
		}
		if len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && base[3] >= '0' && base[3] <= '9' {
			return false
		}
	}
	return true
}

func StoryFile(p string) bool {
	if !regularPath(p) {
		return false
	}
	if storyNames[p] {
		return true
	}
	for _, pattern := range storyPaths {
		if pattern.MatchString(p) {
			return true
		}
	}
	return false
}
func allowed(p string) bool { return StoryFile(p) || (regularPath(p) && stylePath.MatchString(p)) }

type contextReader struct {
	context.Context
	io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}

// Writer streams files into a private temporary archive. Close appends the
// manifest; callers publish or serve the archive only after Close succeeds.
type Writer struct {
	z        *zip.Writer
	manifest Manifest
	seen     map[string]bool
	total    int64
}

func NewWriter(out io.Writer) *Writer {
	return &Writer{z: zip.NewWriter(out), manifest: Manifest{Format: formatName, Version: 1}, seen: map[string]bool{}}
}
func (w *Writer) Add(ctx context.Context, p string, src io.Reader) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !allowed(p) || w.seen[strings.ToLower(p)] {
		return fmt.Errorf("%w: %s", ErrInvalid, p)
	}
	if len(w.seen) >= maxFiles {
		return ErrLimit
	}
	dest, err := w.z.Create("project/" + p)
	if err != nil {
		return err
	}
	h := sha256.New()
	max := min(maxFileBytes, maxTotalBytes-w.total)
	n, err := io.Copy(io.MultiWriter(dest, h), io.LimitReader(contextReader{ctx, src}, max+1))
	if err != nil {
		return err
	}
	if n > max {
		return ErrLimit
	}
	w.seen[strings.ToLower(p)] = true
	w.total += n
	w.manifest.Files = append(w.manifest.Files, File{Path: p, Size: n, SHA256: hex.EncodeToString(h.Sum(nil))})
	return nil
}
func (w *Writer) Close() error {
	dest, err := w.z.Create("manifest.json")
	if err != nil {
		return err
	}
	data, err := json.Marshal(w.manifest)
	if err != nil {
		return err
	}
	if len(data) > maxManifestBytes {
		return ErrLimit
	}
	if _, err = dest.Write(data); err != nil {
		return err
	}
	return w.z.Close()
}

// Bound central-directory parsing before archive/zip allocates its file list.
// Version 1 archives fit ordinary single-disk ZIP and need no ZIP64 directory.
func checkDirectory(src io.ReaderAt, size int64) error {
	if size < 22 {
		return ErrInvalid
	}
	if size > MaxArchiveBytes {
		return ErrLimit
	}
	tail := make([]byte, min(size, 65557))
	if _, err := src.ReadAt(tail, size-int64(len(tail))); err != nil {
		return err
	}
	for i := len(tail) - 22; i >= 0; i-- {
		p := tail[i:]
		if binary.LittleEndian.Uint32(p) != 0x06054b50 || int(binary.LittleEndian.Uint16(p[20:]))+22 != len(p) {
			continue
		}
		count := int(binary.LittleEndian.Uint16(p[10:]))
		directoryBytes := int64(binary.LittleEndian.Uint32(p[12:]))
		offset := int64(binary.LittleEndian.Uint32(p[16:]))
		if count > maxFiles+1 || directoryBytes > 12<<20 {
			return ErrLimit
		}
		if binary.LittleEndian.Uint32(p[4:]) != 0 || int(binary.LittleEndian.Uint16(p[8:])) != count || offset+directoryBytes != size-int64(len(p)) {
			return ErrInvalid
		}
		return nil
	}
	return ErrInvalid
}

// Extract verifies the complete manifest and writes only within an unpublished,
// empty staging directory. The caller owns cleanup and the final atomic rename.
func Extract(ctx context.Context, src io.ReaderAt, size int64, target *os.Root) error {
	if err := checkDirectory(src, size); err != nil {
		return err
	}
	z, err := zip.NewReader(src, size)
	if err != nil {
		return ErrInvalid
	}
	if len(z.File) > maxFiles+1 {
		return ErrLimit
	}
	files := map[string]*zip.File{}
	var manifestFile *zip.File
	for _, f := range z.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !f.Mode().IsRegular() || (f.Method != zip.Store && f.Method != zip.Deflate) || f.Flags&1 != 0 {
			return ErrInvalid
		}
		if f.Name == "manifest.json" {
			if manifestFile != nil {
				return ErrInvalid
			}
			manifestFile = f
			continue
		}
		p, ok := strings.CutPrefix(f.Name, "project/")
		if !ok || !allowed(p) || files[p] != nil {
			return ErrInvalid
		}
		if f.UncompressedSize64 > uint64(maxFileBytes) {
			return ErrLimit
		}
		files[p] = f
	}
	if manifestFile == nil || manifestFile.UncompressedSize64 > maxManifestBytes {
		return ErrInvalid
	}
	r, err := manifestFile.Open()
	if err != nil {
		return ErrInvalid
	}
	data, err := io.ReadAll(io.LimitReader(contextReader{ctx, r}, maxManifestBytes+1))
	r.Close()
	if err != nil || len(data) > maxManifestBytes {
		return ErrInvalid
	}
	var m Manifest
	if json.Unmarshal(data, &m) != nil || m.Format != formatName || m.Version != 1 || len(m.Files) != len(files) || files["meta/web-project.json"] == nil {
		return ErrInvalid
	}
	seen := map[string]bool{}
	var total int64
	for _, item := range m.Files {
		f := files[item.Path]
		folded := strings.ToLower(item.Path)
		sum, err := hex.DecodeString(item.SHA256)
		if f == nil || seen[folded] || err != nil || len(sum) != sha256.Size || item.Size < 0 || uint64(item.Size) != f.UncompressedSize64 {
			return ErrInvalid
		}
		total += item.Size
		if total > maxTotalBytes {
			return ErrLimit
		}
		seen[folded] = true
	}
	for _, item := range m.Files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := extractFile(ctx, target, item, files[item.Path]); err != nil {
			return err
		}
	}
	return ctx.Err()
}
func extractFile(ctx context.Context, target *os.Root, item File, f *zip.File) error {
	if err := target.MkdirAll(path.Dir(item.Path), 0700); err != nil {
		return err
	}
	out, err := target.OpenFile(item.Path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer out.Close()
	r, err := f.Open()
	if err != nil {
		return ErrInvalid
	}
	defer r.Close()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), io.LimitReader(contextReader{ctx, r}, item.Size+1))
	if err != nil || n != item.Size || hex.EncodeToString(h.Sum(nil)) != item.SHA256 {
		return fmt.Errorf("%w: %s", ErrInvalid, item.Path)
	}
	if err := out.Sync(); err != nil {
		return err
	}
	return out.Close()
}
