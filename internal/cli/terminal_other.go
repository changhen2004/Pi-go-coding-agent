//go:build !linux

package cli

import "os"

// duplicateInputFile 在非 Linux 平台不复制 fd，由调用方保留原读取器。
func duplicateInputFile(*os.File) *os.File { return nil }

// flushTerminalInput 在非 Linux 平台没有可移植的终端队列刷新实现。
func flushTerminalInput(*os.File) error { return nil }
