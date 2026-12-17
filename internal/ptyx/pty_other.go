//go:build !linux

package ptyx

import (
	"errors"
	"os"
	"os/exec"
)

var ErrUnsupported = errors.New("pty is only supported on linux")

type PTY struct{}

func Start(argv []string, env []string, cwd string) (*PTY, error) {
	return nil, ErrUnsupported
}

func (p *PTY) Read(b []byte) (int, error)  { return 0, ErrUnsupported }
func (p *PTY) Write(b []byte) (int, error) { return 0, ErrUnsupported }
func (p *PTY) Resize(cols, rows uint16) error {
	return ErrUnsupported
}
func (p *PTY) Wait() error { return nil }
func (p *PTY) Close() error {
	return nil
}

var _ = os.DevNull
var _ = exec.ErrNotFound
