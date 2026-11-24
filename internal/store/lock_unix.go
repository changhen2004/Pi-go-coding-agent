//go:build linux || darwin || freebsd || openbsd || netbsd || dragonfly

package store

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// Lock 取得数据库对应的进程独占执行权。
//
// 使用操作系统文件锁，进程退出（包括崩溃）后自动释放；不以遗留标志文件或
// 运行时长判断旧进程是否存活。
func Lock(dbPath string) (io.Closer, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		return nil, fmt.Errorf("创建数据库目录: %w", err)
	}
	f, err := os.OpenFile(dbPath+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("打开进程锁: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("数据库 %s 已被另一个执行进程占用", dbPath)
	}
	return &fileLock{file: f}, nil
}

type fileLock struct {
	file *os.File
}

func (l *fileLock) Close() error {
	_ = syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN)
	return l.file.Close()
}
