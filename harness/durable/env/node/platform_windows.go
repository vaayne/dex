package node

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
)

func openBinary(p string, noFollow bool) (*os.File, error) {
	if noFollow {
		info, err := os.Lstat(p)
		if err != nil {
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, syscall.ELOOP
		}
	}
	return os.Open(p)
}
func openDirectory(p string, flush bool) (*os.File, error) {
	info, err := os.Stat(p)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, syscall.ENOTDIR
	}
	if flush {
		return os.OpenFile(p, os.O_RDWR, 0)
	}
	return os.Open(p)
}
func configureProcess(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true} }
func killTree(p *os.Process) error {
	tool := filepath.Join(os.Getenv("SystemRoot"), "System32", "taskkill.exe")
	if err := exec.CommandContext(context.Background(), tool, "/pid", strconv.Itoa(p.Pid), "/t", "/f").Run(); err != nil {
		return p.Kill()
	}
	return nil
}
func exitCode(p *os.ProcessState) int { return p.ExitCode() }
