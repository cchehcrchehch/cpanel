package agent

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"qdpanel/internal/execx"
)

var (
	imageRefPattern      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/:@-]{0,255}$`)
	networkNamePattern   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
	composeNamePattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
	composeMaxConfigSize = 128 << 10
)

func dockerRunTimeout(seconds int, args ...string) (string, error) {
	if !dockerAvailable() {
		return "", badRequest("docker is not available on this host")
	}
	if seconds <= 0 {
		seconds = 60
	}
	return execx.Run(time.Duration(seconds)*time.Second, "", "docker", args...)
}

func (a *Agent) pullImage(ref string) (map[string]any, error) {
	ref = strings.TrimSpace(ref)
	if !imageRefPattern.MatchString(ref) {
		return nil, badRequest("invalid image reference")
	}
	out, err := dockerRunTimeout(600, "pull", ref)
	if err != nil {
		return nil, err
	}
	return map[string]any{"image": ref, "output": out}, nil
}

func (a *Agent) removeImage(id string) (map[string]any, error) {
	id = strings.TrimSpace(id)
	if !containerIDPattern.MatchString(id) && !imageRefPattern.MatchString(id) {
		return nil, badRequest("invalid image id")
	}
	if _, err := dockerRun("rmi", id); err != nil {
		return nil, err
	}
	return map[string]any{"image": id}, nil
}

func (a *Agent) listNetworks() ([]map[string]any, error) {
	out, err := dockerRun("network", "ls", "--format", "{{json .}}")
	if err != nil {
		return nil, err
	}
	return parseJSONLines(out), nil
}

func (a *Agent) createNetwork(name, driver string) (map[string]any, error) {
	name = strings.TrimSpace(name)
	driver = strings.TrimSpace(driver)
	if !networkNamePattern.MatchString(name) {
		return nil, badRequest("invalid network name")
	}
	if driver == "" {
		driver = "bridge"
	}
	switch driver {
	case "bridge", "overlay", "host", "macvlan", "ipvlan", "none":
	default:
		return nil, badRequest("unsupported network driver")
	}
	out, err := dockerRun("network", "create", "--driver", driver, name)
	if err != nil {
		return nil, err
	}
	return map[string]any{"name": name, "driver": driver, "output": strings.TrimSpace(out)}, nil
}

func (a *Agent) removeNetwork(id string) (map[string]any, error) {
	id = strings.TrimSpace(id)
	if !networkNamePattern.MatchString(id) && !containerIDPattern.MatchString(id) {
		return nil, badRequest("invalid network id")
	}
	if _, err := dockerRun("network", "rm", id); err != nil {
		return nil, err
	}
	return map[string]any{"network": id}, nil
}

func (a *Agent) listVolumes() ([]map[string]any, error) {
	out, err := dockerRun("volume", "ls", "--format", "{{json .}}")
	if err != nil {
		return nil, err
	}
	return parseJSONLines(out), nil
}

func (a *Agent) createVolume(name string) (map[string]any, error) {
	name = strings.TrimSpace(name)
	if !networkNamePattern.MatchString(name) {
		return nil, badRequest("invalid volume name")
	}
	out, err := dockerRun("volume", "create", name)
	if err != nil {
		return nil, err
	}
	return map[string]any{"name": name, "output": strings.TrimSpace(out)}, nil
}

func (a *Agent) removeVolume(name string) (map[string]any, error) {
	name = strings.TrimSpace(name)
	if !networkNamePattern.MatchString(name) {
		return nil, badRequest("invalid volume name")
	}
	if _, err := dockerRun("volume", "rm", name); err != nil {
		return nil, err
	}
	return map[string]any{"volume": name}, nil
}

type composeProject struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	UpdatedAt int64  `json:"updatedAt"`
}

func (a *Agent) composeRoot() string {
	return filepath.Join(a.cfg.DataDir, "compose")
}

func (a *Agent) composeProjectPath(name string) (string, error) {
	if !composeNamePattern.MatchString(name) {
		return "", badRequest("project name must match [a-z0-9][a-z0-9_-]{0,31}")
	}
	root := filepath.Clean(a.composeRoot())
	p := filepath.Join(root, name)
	rel, err := filepath.Rel(root, p)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || strings.Contains(rel, string(filepath.Separator)) {
		return "", badRequest("invalid project path")
	}
	return p, nil
}

func (a *Agent) listCompose() (map[string]any, error) {
	root := a.composeRoot()
	entries, err := os.ReadDir(root)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	items := make([]composeProject, 0, len(entries))
	for _, ent := range entries {
		if !ent.IsDir() || !composeNamePattern.MatchString(ent.Name()) {
			continue
		}
		p := filepath.Join(root, ent.Name(), "docker-compose.yml")
		info, err := os.Stat(p)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		items = append(items, composeProject{Name: ent.Name(), Path: p, Size: info.Size(), UpdatedAt: info.ModTime().Unix()})
	}
	return map[string]any{"items": items, "dockerAvailable": dockerAvailable()}, nil
}

func (a *Agent) composeDetail(name string) (map[string]any, error) {
	dir, err := a.composeProjectPath(name)
	if err != nil {
		return nil, err
	}
	p := filepath.Join(dir, "docker-compose.yml")
	data, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, notFound("compose project %q not found", name)
		}
		return nil, err
	}
	return map[string]any{"name": name, "path": p, "content": string(data)}, nil
}

func (a *Agent) composeSave(name, content string) (map[string]any, error) {
	name = strings.TrimSpace(name)
	dir, err := a.composeProjectPath(name)
	if err != nil {
		return nil, err
	}
	if strings.ContainsRune(content, 0) {
		return nil, badRequest("compose file cannot contain NUL bytes")
	}
	if len(strings.TrimSpace(content)) == 0 || len(content) > composeMaxConfigSize {
		return nil, badRequest("compose file must be between 1 byte and 128 KiB")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	target := filepath.Join(dir, "docker-compose.yml")
	tmp, err := os.CreateTemp(dir, ".compose-*")
	if err != nil {
		return nil, err
	}
	tmpName := tmp.Name()
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}()
	if _, err := tmp.WriteString(content); err != nil {
		return nil, err
	}
	if err := tmp.Sync(); err != nil {
		return nil, err
	}
	if err := tmp.Chmod(0644); err != nil {
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}
	if err := os.Rename(tmpName, target); err != nil {
		return nil, err
	}
	return map[string]any{"name": name, "path": target}, nil
}

func (a *Agent) composeDelete(name string) (map[string]any, error) {
	dir, err := a.composeProjectPath(name)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(dir); err != nil {
		if os.IsNotExist(err) {
			return nil, notFound("compose project %q not found", name)
		}
		return nil, err
	}
	if err := os.RemoveAll(dir); err != nil {
		return nil, err
	}
	return map[string]any{"name": name}, nil
}

func (a *Agent) composeAction(name, action string) (map[string]any, error) {
	dir, err := a.composeProjectPath(name)
	if err != nil {
		return nil, err
	}
	p := filepath.Join(dir, "docker-compose.yml")
	if info, err := os.Stat(p); err != nil || !info.Mode().IsRegular() {
		return nil, notFound("compose project %q not found", name)
	}
	action = strings.ToLower(strings.TrimSpace(action))
	args := []string{"compose", "-p", name, "-f", p}
	timeout := 120
	switch action {
	case "up":
		args = append(args, "up", "-d")
		timeout = 600
	case "down":
		args = append(args, "down")
	case "restart":
		args = append(args, "restart")
	case "pull":
		args = append(args, "pull")
		timeout = 600
	case "ps":
		args = append(args, "ps")
	default:
		return nil, badRequest("unsupported compose action %q (up/down/restart/pull/ps)", action)
	}
	out, err := dockerRunTimeout(timeout, args...)
	if err != nil {
		return nil, err
	}
	return map[string]any{"name": name, "action": action, "output": out}, nil
}
