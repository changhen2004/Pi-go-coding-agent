//go:build linux

package cli

import (
	"os"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

// duplicateInputFile 复制终端 fd，使 REPL 可以关闭自己的副本以唤醒阻塞读，
// 同时不影响调用方的 os.Stdin。
func duplicateInputFile(file *os.File) *os.File {
	fd, err := unix.Dup(int(file.Fd()))
	if err != nil {
		return nil
	}
	unix.CloseOnExec(fd)
	return os.NewFile(uintptr(fd), file.Name()+"-repl")
}

// flushTerminalInput 丢弃终端内核输入队列中的未读字节，包括未完成的行。
// 非终端文件返回 nil。
func flushTerminalInput(file *os.File) error {
	if file == nil {
		return nil
	}
	fd := int(file.Fd())
	if !term.IsTerminal(fd) {
		return nil
	}
	return unix.IoctlSetInt(fd, unix.TCFLSH, unix.TCIFLUSH)
}
