//go:build !windows

package node

import (
	"os"
	"os/exec"
	"syscall"
)

func openBinary(p string, noFollow bool) (*os.File, error) {
	flags := os.O_RDONLY | syscall.O_NONBLOCK
	if noFollow {
		flags |= syscall.O_NOFOLLOW
	}
	return os.OpenFile(p, flags, 0) //nolint:gosec // execution env opens tool-requested path
}
func openDirectory(p string, _ bool) (*os.File, error) {
	return os.OpenFile(p, os.O_RDONLY|syscall.O_DIRECTORY, 0) //nolint:gosec // execution env opens tool-requested directory
}
func configureProcess(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
func killTree(p *os.Process) error   { return syscall.Kill(-p.Pid, syscall.SIGKILL) }
func exitCode(p *os.ProcessState) int {
	if p.ExitCode() >= 0 {
		return p.ExitCode()
	}
	if status, ok := p.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return 128 + int(status.Signal())
	}
	return 1
}
