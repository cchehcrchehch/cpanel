package agent

import (
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type FileManager struct {
	roots     []string
	protected []string
}

type FileEntry struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	IsDir     bool   `json:"isDir"`
	IsSymlink bool   `json:"isSymlink"`
	Size      int64  `json:"size"`
	Mode      string `json:"mode"`
	ModTime   int64  `json:"modTime"`
}

func splitList(s string, sep string) []string {
	var out []string
	for _, p := range strings.Split(s, sep) {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func NewFileManager(roots []string, protected []string) *FileManager {
	fm := &FileManager{}
	for _, r := range roots {
		if r == "" {
			continue
		}
		abs, err := filepath.Abs(r)
		if err != nil {
			continue
		}
		fm.roots = append(fm.roots, filepath.Clean(abs))
	}
	if len(fm.roots) == 0 {
		fm.roots = []string{"/"}
	}
	for _, p := range protected {
		if p == "" {
			continue
		}
		abs, err := filepath.Abs(p)
		if err != nil {
			continue
		}
		fm.protected = append(fm.protected, filepath.Clean(abs))
	}
	return fm
}

func (fm *FileManager) Roots() []string { return append([]string(nil), fm.roots...) }

// Resolve validates a caller-supplied path: it must be absolute, inside one
// of the configured roots, and outside the protected prefixes even after
// following symlinks of the existing part of the path.
func (fm *FileManager) Resolve(raw string) (string, error) {
	if raw == "" {
		return "", badRequest("path is required")
	}
	if strings.ContainsRune(raw, 0) {
		return "", badRequest("path contains NUL")
	}
	p := filepath.Clean(raw)
	if !filepath.IsAbs(p) {
		p = filepath.Join("/", p)
	}
	real, err := evalExistingPrefix(p)
	if err != nil {
		return "", badRequest("cannot resolve path: %v", err)
	}
	if !fm.withinRoots(real) {
		return "", badRequest("path is outside the allowed roots")
	}
	if fm.isProtected(real) {
		return "", badRequest("path is protected")
	}
	return real, nil
}

func (fm *FileManager) withinRoots(p string) bool {
	for _, root := range fm.roots {
		if root == "/" {
			return true
		}
		if p == root || strings.HasPrefix(p, root+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func (fm *FileManager) isProtected(p string) bool {
	for _, prot := range fm.protected {
		if p == prot || strings.HasPrefix(p, prot+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// evalExistingPrefix resolves symlinks for the longest existing ancestor and
// re-appends the remaining (not yet existing) path elements.
func evalExistingPrefix(p string) (string, error) {
	cur := p
	var tail []string
	for {
		if _, err := os.Lstat(cur); err == nil {
			resolved, err := filepath.EvalSymlinks(cur)
			if err != nil {
				return "", err
			}
			for i := len(tail) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, tail[i])
			}
			return filepath.Clean(resolved), nil
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return filepath.Clean(p), nil
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

func (fm *FileManager) List(raw string) (map[string]any, error) {
	path := "/"
	if raw != "" {
		var err error
		path, err = fm.Resolve(raw)
		if err != nil {
			return nil, err
		}
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, err
	}
	out := make([]FileEntry, 0, len(entries))
	for _, ent := range entries {
		full := filepath.Join(path, ent.Name())
		info, err := os.Lstat(full)
		if err != nil {
			continue
		}
		out = append(out, FileEntry{
			Name:      ent.Name(),
			Path:      full,
			IsDir:     info.IsDir(),
			IsSymlink: info.Mode()&os.ModeSymlink != 0,
			Size:      info.Size(),
			Mode:      info.Mode().String(),
			ModTime:   info.ModTime().Unix(),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	parent := filepath.Dir(path)
	if parent == path {
		parent = ""
	}
	return map[string]any{"path": path, "parent": parent, "entries": out}, nil
}

const maxReadFile = 2 << 20
const maxWriteFile = 5 << 20

func (fm *FileManager) Read(raw string) (map[string]any, error) {
	path, err := fm.Resolve(raw)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return nil, badRequest("path is a directory")
	}
	if info.Size() > maxReadFile {
		return nil, badRequest("file is too large to edit (%d bytes, max %d)", info.Size(), maxReadFile)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return map[string]any{"path": path, "size": len(b), "content": string(b), "mode": info.Mode().String(), "modTime": info.ModTime().Unix()}, nil
}

// WriteFile writes atomically (temp file in the same directory, fsync, rename)
// and keeps the existing file's permissions when overwriting.
func (fm *FileManager) WriteFile(raw string, content []byte) (map[string]any, error) {
	if len(content) > maxWriteFile {
		return nil, badRequest("content too large (max %d bytes)", maxWriteFile)
	}
	path, err := fm.Resolve(raw)
	if err != nil {
		return nil, err
	}
	mode := os.FileMode(0644)
	if info, err := os.Stat(path); err == nil {
		if info.IsDir() {
			return nil, badRequest("path is a directory")
		}
		mode = info.Mode().Perm()
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".cpanel-write-*")
	if err != nil {
		return nil, err
	}
	tmpName := tmp.Name()
	defer func() {
		if tmp != nil {
			tmp.Close()
		}
		_ = os.Remove(tmpName)
	}()
	if _, err := tmp.Write(content); err != nil {
		return nil, err
	}
	if err := tmp.Chmod(mode); err != nil {
		return nil, err
	}
	if err := tmp.Sync(); err != nil {
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}
	tmp = nil
	if err := os.Rename(tmpName, path); err != nil {
		return nil, err
	}
	return map[string]any{"path": path, "size": len(content)}, nil
}

func (fm *FileManager) Mkdir(raw string) (map[string]any, error) {
	path, err := fm.Resolve(raw)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(path, 0755); err != nil {
		return nil, err
	}
	return map[string]any{"path": path}, nil
}

func (fm *FileManager) Rename(raw, newRaw string) (map[string]any, error) {
	src, err := fm.Resolve(raw)
	if err != nil {
		return nil, err
	}
	dst, err := fm.Resolve(newRaw)
	if err != nil {
		return nil, err
	}
	if fm.isRoot(src) || fm.isRoot(dst) {
		return nil, badRequest("cannot rename a root path")
	}
	if src == dst {
		return map[string]any{"path": dst}, nil
	}
	if _, err := os.Lstat(dst); err == nil {
		return nil, badRequest("destination already exists")
	}
	if err := os.Rename(src, dst); err != nil {
		return nil, err
	}
	return map[string]any{"path": dst}, nil
}

func (fm *FileManager) Delete(raw string) (map[string]any, error) {
	path, err := fm.Resolve(raw)
	if err != nil {
		return nil, err
	}
	if fm.isRoot(path) {
		return nil, badRequest("refusing to delete a root path")
	}
	if err := os.RemoveAll(path); err != nil {
		return nil, err
	}
	return map[string]any{"path": path}, nil
}

func (fm *FileManager) isRoot(p string) bool {
	if p == "/" {
		return true
	}
	for _, r := range fm.roots {
		if p == r {
			return true
		}
	}
	return false
}

func (fm *FileManager) SaveUpload(dirRaw string, filename string, r io.Reader) (map[string]any, error) {
	if filename == "" || filename == "." || filename == ".." || strings.ContainsAny(filename, "/\\\r\n\x00") {
		return nil, badRequest("invalid file name")
	}
	filename = filepath.Base(filename)
	dir, err := fm.Resolve(dirRaw)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, badRequest("target is not a directory")
	}
	target, err := fm.Resolve(filepath.Join(dir, filename))
	if err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(dir, ".cpanel-upload-*")
	if err != nil {
		return nil, err
	}
	tmpName := tmp.Name()
	defer func() {
		if tmp != nil {
			tmp.Close()
		}
		_ = os.Remove(tmpName)
	}()
	n, err := io.Copy(tmp, io.LimitReader(r, 1<<30))
	if err != nil {
		return nil, err
	}
	if err := tmp.Sync(); err != nil {
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}
	tmp = nil
	if err := os.Chmod(tmpName, 0644); err != nil {
		return nil, err
	}
	if err := os.Rename(tmpName, target); err != nil {
		return nil, err
	}
	return map[string]any{"path": target, "size": n}, nil
}

func (fm *FileManager) OpenDownload(raw string) (*os.File, os.FileInfo, error) {
	path, err := fm.Resolve(raw)
	if err != nil {
		return nil, nil, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, nil, err
	}
	if info.IsDir() {
		return nil, nil, badRequest("cannot download a directory")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	return f, info, nil
}
