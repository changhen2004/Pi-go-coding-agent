//go:build !linux

package workspace

import (
	"errors"
	"os/exec"
)

func configureCommand(*exec.Cmd) error {
	return errors.New("命令工具目前只支持 Linux / WSL，请在 WSL 中运行")
}
func cleanupCommand(*exec.Cmd) {}
