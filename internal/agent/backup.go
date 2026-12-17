package agent

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type BackupFile struct {
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	ModTime int64  `json:"modTime"`
}

func (a *Agent) backupsDir() string {
	return filepath.Join(a.cfg.DataDir, "backups")
}

func (a *Agent) listBackups() (map[string]any, error) {
	dir := a.backupsDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]any{"items": []BackupFile{}}, nil
		}
		return nil, err
	}
	items := make([]BackupFile, 0, len(entries))
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".tar.gz") {
			continue
		}
		info, err := ent.Info()
		if err != nil {
			continue
		}
		items = append(items, BackupFile{Name: ent.Name(), Size: info.Size(), ModTime: info.ModTime().Unix()})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ModTime > items[j].ModTime })
	return map[string]any{"items": items}, nil
}

func (a *Agent) createBackup(srcRaw string) (map[string]any, error) {
	src, err := a.files.Resolve(srcRaw)
	if err != nil {
		return nil, err
	}
	if _, err := os.Lstat(src); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(a.backupsDir(), 0700); err != nil {
		return nil, err
	}
	name := "backup-" + time.Now().Format("20060102-150405") + ".tar.gz"
	dst := filepath.Join(a.backupsDir(), name)
	task, err := a.tasks.RunSync("Backup "+src, "Backup", []Step{
		{Name: "create archive " + name, Action: func() error { return tarGz(src, dst) }, Rollback: func() error { return os.Remove(dst) }},
	})
	if err != nil {
		return nil, err
	}
	info, _ := os.Stat(dst)
	var size int64
	if info != nil {
		size = info.Size()
	}
	return map[string]any{"name": name, "taskId": task.ID, "size": size}, nil
}

func (a *Agent) restoreBackup(name, targetRaw string) (map[string]any, error) {
	if name == "" || filepath.Base(name) != name || !strings.HasSuffix(name, ".tar.gz") {
		return nil, badRequest("invalid backup name")
	}
	archive := filepath.Join(a.backupsDir(), name)
	if _, err := os.Stat(archive); err != nil {
		return nil, notFound("backup %q not found", name)
	}
	targetRaw = strings.TrimSpace(targetRaw)
	if targetRaw == "" {
		targetRaw = "/"
	}
	target, err := a.files.Resolve(targetRaw)
	if err != nil {
		return nil, err
	}
	if info, err := os.Stat(target); err != nil || !info.IsDir() {
		return nil, badRequest("restore target must be an existing directory")
	}
	count, err := extractTarGz(archive, target)
	if err != nil {
		return nil, err
	}
	return map[string]any{"name": name, "target": target, "files": count}, nil
}

func (a *Agent) deleteBackup(name string) error {
	if name == "" || filepath.Base(name) != name || !strings.HasSuffix(name, ".tar.gz") {
		return badRequest("invalid backup name")
	}
	path := filepath.Join(a.backupsDir(), name)
	if _, err := os.Stat(path); err != nil {
		return notFound("backup %q not found", name)
	}
	return os.Remove(path)
}

func tarGz(src, dst string) error {
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(out)
	tw := tar.NewWriter(gz)
	base := filepath.Dir(src)
	walkErr := filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() && !info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
			return nil
		}
		rel, err := filepath.Rel(base, path)
		if err != nil {
			return err
		}
		link := ""
		if info.Mode()&os.ModeSymlink != 0 {
			link, _ = os.Readlink(path)
		}
		hdr, err := tar.FileInfoHeader(info, link)
		if err != nil {
			return err
		}
		hdr.Name = filepath.ToSlash(rel)
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(tw, f)
			f.Close()
			if copyErr != nil {
				return copyErr
			}
		}
		return nil
	})
	closeErr := tw.Close()
	gzErr := gz.Close()
	outErr := out.Close()
	if walkErr != nil {
		_ = os.Remove(dst)
		return walkErr
	}
	if closeErr != nil {
		_ = os.Remove(dst)
		return closeErr
	}
	if gzErr != nil {
		_ = os.Remove(dst)
		return gzErr
	}
	if outErr != nil {
		_ = os.Remove(dst)
		return outErr
	}
	return nil
}

func extractTarGz(archive, target string) (int, error) {
	f, err := os.Open(archive)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return 0, err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	count := 0
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return count, err
		}
		name := filepath.Clean(filepath.FromSlash(hdr.Name))
		if name == "." || filepath.IsAbs(name) || strings.HasPrefix(name, "..") {
			return count, fmt.Errorf("unsafe archive entry %q", hdr.Name)
		}
		dest := filepath.Join(target, name)
		rel, err := filepath.Rel(target, dest)
		if err != nil || strings.HasPrefix(rel, "..") {
			return count, fmt.Errorf("archive entry escapes target: %q", hdr.Name)
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(dest, 0755); err != nil {
				return count, err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
				return count, err
			}
			out, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(hdr.Mode)&0777)
			if err != nil {
				return count, err
			}
			_, copyErr := io.Copy(out, tr)
			closeErr := out.Close()
			if copyErr != nil {
				return count, copyErr
			}
			if closeErr != nil {
				return count, closeErr
			}
			count++
		case tar.TypeSymlink:
			// Symlinks are skipped: an archive could otherwise point outside target.
			continue
		}
	}
	return count, nil
}
