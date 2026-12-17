package agent

import (
	"encoding/json"
	"regexp"
	"strings"
	"time"

	"qdpanel/internal/execx"
)

var containerIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)

func dockerAvailable() bool { return execx.Available("docker") }

func dockerRun(args ...string) (string, error) {
	if !dockerAvailable() {
		return "", badRequest("docker is not available on this host")
	}
	return execx.Run(60*time.Second, "", "docker", args...)
}

func parseJSONLines(out string) []map[string]any {
	items := []map[string]any{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			continue
		}
		items = append(items, m)
	}
	return items
}

func (a *Agent) listContainers() ([]map[string]any, error) {
	out, err := dockerRun("ps", "-a", "--no-trunc", "--format", "{{json .}}")
	if err != nil {
		return nil, err
	}
	return parseJSONLines(out), nil
}

func (a *Agent) listImages() ([]map[string]any, error) {
	out, err := dockerRun("images", "--format", "{{json .}}")
	if err != nil {
		return nil, err
	}
	return parseJSONLines(out), nil
}

func (a *Agent) containerAction(id, action string) error {
	if !containerIDPattern.MatchString(id) {
		return badRequest("invalid container id")
	}
	var args []string
	switch action {
	case "start", "stop", "restart", "pause", "unpause":
		args = []string{action, id}
	case "remove":
		args = []string{"rm", "-f", id}
	case "kill":
		args = []string{"kill", id}
	default:
		return badRequest("unsupported action %q", action)
	}
	_, err := dockerRun(args...)
	return err
}

func (a *Agent) containerLogs(id string, tail int) (string, error) {
	if !containerIDPattern.MatchString(id) {
		return "", badRequest("invalid container id")
	}
	return dockerRun("logs", "--tail", intToString(tail), id)
}

func intToString(n int) string {
	if n <= 0 {
		return "200"
	}
	digits := []byte{}
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}
