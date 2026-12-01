package runtime

import (
	"context"
	"sync"
	"time"
)

// runBudget 是可暂停的整轮执行预算。等待审批期间暂停扣减，父 context 仍可取消。
type runBudget struct {
	mu        sync.Mutex
	remaining time.Duration
	since     time.Time
	running   bool
}

func newRunBudget(total time.Duration) *runBudget {
	return &runBudget{remaining: total, since: time.Now(), running: true}
}

func (b *runBudget) pause() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.running {
		return
	}
	b.remaining -= time.Since(b.since)
	if b.remaining < 0 {
		b.remaining = 0
	}
	b.running = false
}

func (b *runBudget) resume() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.running {
		return
	}
	b.since = time.Now()
	b.running = true
}

func (b *runBudget) left() time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.running {
		return b.remaining
	}
	left := b.remaining - time.Since(b.since)
	if left < 0 {
		return 0
	}
	return left
}

func (b *runBudget) expired() bool { return b.left() <= 0 }

func (b *runBudget) context(parent context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(parent, b.left())
}
