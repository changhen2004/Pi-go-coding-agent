//go:build !linux && !darwin && !freebsd && !openbsd && !netbsd && !dragonfly

package store

import (
	"errors"
	"io"
)

// Lock 在当前平台缺少独占锁时拒绝启动 HTTP 服务。
func Lock(_ string) (io.Closer, error) {
	return nil, errors.New("当前平台不支持 HTTP 会话库的进程锁，请在 Linux/WSL 中运行")
}
