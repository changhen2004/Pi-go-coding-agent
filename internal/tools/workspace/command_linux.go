package workspace

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

func configureCommand(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	return nil
}

func cleanupCommand(cmd *exec.Cmd) {
	// 清理同组后台进程；主动 setsid 脱离进程组的程序不在此保证范围内。
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}
