package agent

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	fileExtMaxFiles = 20000
	fileExtMaxBytes = int64(2 << 30)
)

func (fm *FileManager) Chmod(raw, modeRaw string) (map[string]any, error) {
	path, err := fm.Resolve(raw)
	if err != nil {
		return nil, err
	}
	mode, err := parseOctalMode(modeRaw)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, os.FileMode(mode)); err != nil {
		return nil, err
	}
	return map[string]any{"path": path, "mode": mode}, nil
}

func parseOctalMode(raw string) (uint32, error) {
	raw = strings.TrimSpace(raw)
	if len(raw) == 0 || len(raw) > 4 {
		return 0, badRequest("mode must be octal like 644 or 0755")
	}
	var out uint32
	for _, c := range raw {
		if c < '0' || c > '7' {
			return 0, badRequest("mode must be octal like 644 or 0755")
		}
		out = out*8 + uint32(c-'0')
	}
	if out > 0777 {
		return 0, badRequest("mode must be between 0000 and 0777")
	}
	return out, nil
}

func (fm *FileManager) CreateFile(raw string, content []byte) (map[string]any, error) {
	path, err := fm.Resolve(raw)
	if err != nil {
		return nil, err
	}
	if fm.isRoot(path) {
		return nil, badRequest("refusing to create a file at a root path")
	}
	parent := filepath.Dir(path)
	info, err := os.Stat(parent)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, badRequest("parent is not a directory")
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		if os.IsExist(err) {
			return nil, badRequest("destination already exists")
		}
		return nil, err
	}
	if _, err := f.Write(content); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return nil, err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	return map[string]any{"path": path, "size": len(content)}, nil
}

func (fm *FileManager) Copy(rawSrc, rawDst string) (map[string]any, error) {
	src, err := fm.Resolve(rawSrc)
	if err != nil {
		return nil, err
	}
	dst, err := fm.Resolve(rawDst)
	if err != nil {
		return nil, err
	}
	if fm.isRoot(src) || fm.isRoot(dst) {
		return nil, badRequest("cannot copy a root path")
	}
	if src == dst {
		return nil, badRequest("source and destination are the same")
	}
	if _, err := os.Lstat(src); err != nil {
		return nil, err
	}
	if _, err := os.Lstat(dst); err == nil {
		return nil, badRequest("destination already exists")
	}
	files, bytes := 0, int64(0)
	if err := fm.copyPath(src, dst, 0, &files, &bytes); err != nil {
		return nil, err
	}
	return map[string]any{"path": dst, "files": files, "bytes": bytes}, nil
}

func (fm *FileManager) copyPath(src, dst string, depth int, files *int, bytes *int64) error {
	if depth > 32 {
		return badRequest("directory nesting is too deep")
	}
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return badRequest("copying symlinks is not allowed")
	}
	if info.IsDir() {
		if err := os.Mkdir(dst, info.Mode().Perm()); err != nil {
			return err
		}
		entries, err := os.ReadDir(src)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if err := fm.copyPath(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name()), depth+1, files, bytes); err != nil {
				return err
			}
		}
		return nil
	}
	if !info.Mode().IsRegular() {
		return badRequest("copying special files is not allowed")
	}
	*files++
	*bytes += info.Size()
	if *files > fileExtMaxFiles || *bytes > fileExtMaxBytes {
		return badRequest("copy exceeds size or file count limit")
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, io.LimitReader(in, fileExtMaxBytes+1)); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func (fm *FileManager) Compress(rawPath, rawTarget, format string) (map[string]any, error) {
	src, err := fm.Resolve(rawPath)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(src)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, badRequest("cannot compress a symlink")
	}
	format = strings.ToLower(strings.TrimSpace(format))
	if format == "" {
		format = "tar.gz"
	}
	var ext string
	switch format {
	case "tar.gz", "tgz":
		format, ext = "tar.gz", ".tar.gz"
	case "zip":
		ext = ".zip"
	default:
		return nil, badRequest("format must be tar.gz or zip")
	}
	if strings.TrimSpace(rawTarget) == "" {
		rawTarget = src + ext
	}
	dst, err := fm.Resolve(rawTarget)
	if err != nil {
		return nil, err
	}
	if fm.isRoot(dst) {
		return nil, badRequest("invalid archive target")
	}
	if info.IsDir() && (dst == src || strings.HasPrefix(dst, src+string(filepath.Separator))) {
		return nil, badRequest("archive target cannot be inside the source directory")
	}
	if dst == src {
		return nil, badRequest("archive target cannot be the source")
	}
	if _, err := os.Lstat(dst); err == nil {
		return nil, badRequest("archive target already exists")
	}
	files, bytes := 0, int64(0)
	var writeErr error
	if format == "zip" {
		writeErr = compressZip(src, dst, &files, &bytes)
	} else {
		writeErr = compressTarGz(src, dst, &files, &bytes)
	}
	if writeErr != nil {
		_ = os.Remove(dst)
		return nil, writeErr
	}
	return map[string]any{"path": dst, "format": format, "files": files, "bytes": bytes}, nil
}

type archiveEntry struct {
	path string
	rel  string
	info os.FileInfo
}

func collectArchiveEntries(root string, files *int, bytes *int64) ([]archiveEntry, error) {
	info, err := os.Lstat(root)
	if err != nil {
		return nil, err
	}
	var out []archiveEntry
	add := func(path, rel string) error {
		st, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if st.Mode()&os.ModeSymlink != 0 {
			return nil
		}
		if st.IsDir() {
			*files++
			out = append(out, archiveEntry{path: path, rel: filepath.ToSlash(rel), info: st})
			return nil
		}
		if !st.Mode().IsRegular() {
			return nil
		}
		*files++
		*bytes += st.Size()
		if *files > fileExtMaxFiles || *bytes > fileExtMaxBytes {
			return badRequest("archive exceeds size or file count limit")
		}
		out = append(out, archiveEntry{path: path, rel: filepath.ToSlash(rel), info: st})
		return nil
	}
	if !info.IsDir() {
		if err := add(root, filepath.Base(root)); err != nil {
			return nil, err
		}
		return out, nil
	}
	base := filepath.Base(root)
	err = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == root {
			return add(path, base)
		}
		rel, err := filepath.Rel(filepath.Dir(root), path)
		if err != nil {
			return err
		}
		return add(path, rel)
	})
	return out, err
}

func compressTarGz(src, dst string, files *int, bytes *int64) error {
	entries, err := collectArchiveEntries(src, files, bytes)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	fail := func(err error) error {
		_ = tw.Close()
		_ = gz.Close()
		_ = f.Close()
		return err
	}
	for _, e := range entries {
		hdr, err := tar.FileInfoHeader(e.info, "")
		if err != nil {
			return fail(err)
		}
		hdr.Name = e.rel
		if e.info.IsDir() && !strings.HasSuffix(hdr.Name, "/") {
			hdr.Name += "/"
		}
		hdr.Uid, hdr.Gid, hdr.Uname, hdr.Gname = 0, 0, "", ""
		if err := tw.WriteHeader(hdr); err != nil {
			return fail(err)
		}
		if e.info.IsDir() {
			continue
		}
		in, err := os.Open(e.path)
		if err != nil {
			return fail(err)
		}
		_, err = io.Copy(tw, io.LimitReader(in, e.info.Size()+1))
		_ = in.Close()
		if err != nil {
			return fail(err)
		}
	}
	if err := tw.Close(); err != nil {
		_ = gz.Close()
		_ = f.Close()
		return err
	}
	if err := gz.Close(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func compressZip(src, dst string, files *int, bytes *int64) error {
	entries, err := collectArchiveEntries(src, files, bytes)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(f)
	fail := func(err error) error {
		_ = zw.Close()
		_ = f.Close()
		return err
	}
	for _, e := range entries {
		hdr, err := zip.FileInfoHeader(e.info)
		if err != nil {
			return fail(err)
		}
		hdr.Name = e.rel
		hdr.Method = zip.Deflate
		if e.info.IsDir() && !strings.HasSuffix(hdr.Name, "/") {
			hdr.Name += "/"
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			return fail(err)
		}
		if e.info.IsDir() {
			continue
		}
		in, err := os.Open(e.path)
		if err != nil {
			return fail(err)
		}
		_, err = io.Copy(w, io.LimitReader(in, e.info.Size()+1))
		_ = in.Close()
		if err != nil {
			return fail(err)
		}
	}
	if err := zw.Close(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func (fm *FileManager) Extract(rawArchive, rawTarget string) (map[string]any, error) {
	archive, err := fm.Resolve(rawArchive)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(archive)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, badRequest("archive is not a regular file")
	}
	lower := strings.ToLower(archive)
	isZip := strings.HasSuffix(lower, ".zip")
	isTarGz := strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz")
	if !isZip && !isTarGz {
		return nil, badRequest("only .tar.gz/.tgz and .zip archives can be extracted")
	}
	if strings.TrimSpace(rawTarget) == "" {
		name := filepath.Base(archive)
		name = strings.TrimSuffix(name, ".zip")
		name = strings.TrimSuffix(name, ".tar.gz")
		name = strings.TrimSuffix(name, ".tgz")
		rawTarget = filepath.Join(filepath.Dir(archive), name)
	}
	target, err := fm.Resolve(rawTarget)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(target, 0755); err != nil {
		return nil, err
	}
	var files int
	var bytes int64
	if isZip {
		err = extractFileZip(archive, target, &files, &bytes)
	} else {
		err = extractFileTarGz(archive, target, &files, &bytes)
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"path": target, "files": files, "bytes": bytes}, nil
}

func safeExtractPath(target, name string) (string, error) {
	name = filepath.ToSlash(strings.TrimSpace(name))
	if name == "" || strings.HasPrefix(name, "/") || strings.ContainsRune(name, 0) {
		return "", badRequest("archive contains an unsafe path")
	}
	clean := filepath.Clean(filepath.FromSlash(name))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", badRequest("archive contains a path traversal entry")
	}
	dest := filepath.Join(target, clean)
	rel, err := filepath.Rel(target, dest)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", badRequest("archive entry escapes target directory")
	}
	if err := checkNoSymlinkComponents(target, rel); err != nil {
		return "", err
	}
	return dest, nil
}

func checkNoSymlinkComponents(target, rel string) error {
	cur := target
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		st, err := os.Lstat(cur)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if st.Mode()&os.ModeSymlink != 0 {
			return badRequest("target directory contains a symlink")
		}
	}
	return nil
}

func extractFileTarGz(archive, target string, files *int, bytes *int64) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			dest, err := safeExtractPath(target, hdr.Name)
			if err != nil {
				return err
			}
			*files++
			if *files > fileExtMaxFiles {
				return badRequest("archive exceeds file count limit")
			}
			if err := os.MkdirAll(dest, 0755); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if hdr.Size < 0 {
				return badRequest("archive contains an invalid file size")
			}
			*bytes += hdr.Size
			if *bytes > fileExtMaxBytes {
				return badRequest("archive exceeds size limit")
			}
			dest, err := safeExtractPath(target, hdr.Name)
			if err != nil {
				return err
			}
			*files++
			if *files > fileExtMaxFiles {
				return badRequest("archive exceeds file count limit")
			}
			if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
				return err
			}
			mode := os.FileMode(hdr.Mode) & 0777
			if mode == 0 {
				mode = 0644
			}
			out, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
			if err != nil {
				return err
			}
			if _, err := io.Copy(out, io.LimitReader(tr, hdr.Size)); err != nil {
				_ = out.Close()
				return err
			}
			if err := out.Close(); err != nil {
				return err
			}
		case tar.TypeXGlobalHeader, tar.TypeXHeader, tar.TypeGNULongName, tar.TypeGNULongLink:
			continue
		default:
			return badRequest("archive contains unsupported entry type (links are not allowed)")
		}
	}
}

func extractFileZip(archive, target string, files *int, bytes *int64) error {
	zr, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer zr.Close()
	for _, zf := range zr.File {
		if zf.FileInfo().Mode()&os.ModeSymlink != 0 {
			return badRequest("archive contains a symlink entry")
		}
		dest, err := safeExtractPath(target, zf.Name)
		if err != nil {
			return err
		}
		if zf.FileInfo().IsDir() {
			*files++
			if *files > fileExtMaxFiles {
				return badRequest("archive exceeds file count limit")
			}
			if err := os.MkdirAll(dest, 0755); err != nil {
				return err
			}
			continue
		}
		*bytes += int64(zf.UncompressedSize64)
		if *bytes > fileExtMaxBytes {
			return badRequest("archive exceeds size limit")
		}
		*files++
		if *files > fileExtMaxFiles {
			return badRequest("archive exceeds file count limit")
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
			return err
		}
		rc, err := zf.Open()
		if err != nil {
			return err
		}
		mode := zf.Mode() & 0777
		if mode == 0 {
			mode = 0644
		}
		out, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if err != nil {
			_ = rc.Close()
			return err
		}
		_, copyErr := io.Copy(out, io.LimitReader(rc, fileExtMaxBytes+1))
		_ = rc.Close()
		closeErr := out.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}

func (fm *FileManager) Search(rawBase, query string, limit int) (map[string]any, error) {
	base, err := fm.Resolve(rawBase)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(base)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, badRequest("search base is not a directory")
	}
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return nil, badRequest("query is required")
	}
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	items := make([]FileEntry, 0, limit)
	visited := 0
	walkErr := filepath.WalkDir(base, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		visited++
		if visited > 20000 {
			return filepath.SkipAll
		}
		if fm.isProtected(path) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if path == base {
			return nil
		}
		if !strings.Contains(strings.ToLower(d.Name()), query) {
			return nil
		}
		st, err := os.Lstat(path)
		if err != nil {
			return nil
		}
		items = append(items, FileEntry{
			Name:      d.Name(),
			Path:      path,
			IsDir:     st.IsDir(),
			IsSymlink: st.Mode()&os.ModeSymlink != 0,
			Size:      st.Size(),
			Mode:      st.Mode().String(),
			ModTime:   st.ModTime().Unix(),
		})
		if len(items) >= limit {
			return filepath.SkipAll
		}
		return nil
	})
	if walkErr != nil && !errors.Is(walkErr, filepath.SkipAll) {
		return nil, walkErr
	}
	return map[string]any{"base": base, "query": query, "items": items, "limit": limit, "truncated": len(items) >= limit}, nil
}
