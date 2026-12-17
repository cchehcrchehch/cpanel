//go:build linux

package ptyx

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"unsafe"
)

const (
	tioCSptlck = 0x40045431
	tioCGptn   = 0x80045430
	tioCWSz    = 0x5414
)

type PTY struct {
	master *os.File
	cmd    *exec.Cmd
}

type winsize struct {
	Rows, Cols, Xpixel, Ypixel uint16
}

func ioctl(fd uintptr, req uintptr, arg unsafe.Pointer) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(arg))
	if errno != 0 {
		return errno
	}
	return nil
}

// Start launches argv attached to a new pseudo-terminal.
func Start(argv []string, env []string, cwd string) (*PTY, error) {
	if len(argv) == 0 {
		return nil, fmt.Errorf("empty command")
	}
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, err
	}
	var unlock int32
	if err := ioctl(master.Fd(), tioCSptlck, unsafe.Pointer(&unlock)); err != nil {
		master.Close()
		return nil, err
	}
	var ptn uint32
	if err := ioctl(master.Fd(), tioCGptn, unsafe.Pointer(&ptn)); err != nil {
		master.Close()
		return nil, err
	}
	slave, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", ptn), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		master.Close()
		return nil, err
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.Env = env
	if cwd != "" {
		cmd.Dir = cwd
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := cmd.Start(); err != nil {
		slave.Close()
		master.Close()
		return nil, err
	}
	slave.Close()
	return &PTY{master: master, cmd: cmd}, nil
}

func (p *PTY) Read(b []byte) (int, error)  { return p.master.Read(b) }
func (p *PTY) Write(b []byte) (int, error) { return p.master.Write(b) }

func (p *PTY) Resize(cols, rows uint16) error {
	if cols == 0 || rows == 0 {
		return nil
	}
	ws := winsize{Rows: rows, Cols: cols}
	return ioctl(p.master.Fd(), tioCWSz, unsafe.Pointer(&ws))
}

func (p *PTY) Wait() error { return p.cmd.Wait() }

func (p *PTY) Close() error {
	if p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
	}
	return p.master.Close()
}
