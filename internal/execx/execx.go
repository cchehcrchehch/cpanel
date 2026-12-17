package execx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Run executes name with args and returns combined stdout/stderr. A timeout
// kills the process; callers never build a shell string for untrusted input.
func Run(timeout time.Duration, dir string, name string, args ...string) (string, error) {
	return RunEnv(timeout, dir, nil, name, args...)
}

// RunEnv is like Run but appends env entries (KEY=VALUE) to the process
// environment, so secrets such as database passwords never appear in argv.
func RunEnv(timeout time.Duration, dir string, env []string, name string, args ...string) (string, error) {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	out := strings.TrimRight(buf.String(), "\n")
	if ctx.Err() == context.DeadlineExceeded {
		return out, fmt.Errorf("command %s timed out after %s", name, timeout)
	}
	if err != nil {
		if out != "" {
			return out, fmt.Errorf("%s: %v: %s", name, err, truncate(out, 500))
		}
		return out, fmt.Errorf("%s: %v", name, err)
	}
	return out, nil
}

func RunShell(timeout time.Duration, command string) (string, error) {
	return Run(timeout, "", "/bin/sh", "-c", command)
}

func Available(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

var ErrNotFound = errors.New("command not found")
