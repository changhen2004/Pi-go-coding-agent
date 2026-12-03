package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"time"

	"Pigo-agent/internal/agentcore"
	"Pigo-agent/internal/clisession"
)

// terminalInput 是 REPL 的唯一终端读取方。
//
// 读取方逐字节组装整行，不做跨行预读，因此审批开始前可以明确丢弃尚未
// 完成的输入。审批边界同时刷新终端内核输入队列，并用递增的 epoch 标记
// 行的“到达代次”；审批只接受边界之后完成的行，旧的已排队行和跨边界行
// 都不会被当成本次授权。Close 负责停止读取并回收 goroutine。
type terminalInput struct {
	reader io.Reader
	file   *os.File  // 自己持有的终端句柄（通常是 stdin 的副本）
	closer io.Closer // 关闭后应能唤醒阻塞读取
	lines  chan lineResult
	stop   chan struct{}
	done   chan struct{}
	once   sync.Once

	mu      sync.Mutex
	epoch   uint64
	partial []byte
	readErr error
}

type lineResult struct {
	text  string
	epoch uint64
}

func newTerminalInput(reader io.Reader) *terminalInput {
	input := &terminalInput{
		reader: reader,
		lines:  make(chan lineResult, 64),
		stop:   make(chan struct{}),
		done:   make(chan struct{}),
	}
	// 复制 stdin 的 fd：退出时关闭副本即可唤醒阻塞读取，不影响调用方的
	// os.Stdin。普通文件/管道读取器若可关闭，也在 Close 时一并释放。
	if file, ok := reader.(*os.File); ok {
		if duplicate := duplicateInputFile(file); duplicate != nil {
			input.reader = duplicate
			input.file = duplicate
			input.closer = duplicate
		} else {
			input.file = file
		}
	} else if closer, ok := reader.(io.Closer); ok {
		input.closer = closer
	}
	go input.readLoop()
	return input
}

func (t *terminalInput) readLoop() {
	defer func() {
		close(t.lines)
		close(t.done)
	}()
	buf := make([]byte, 1)
	for {
		select {
		case <-t.stop:
			return
		default:
		}
		// 每次只读一个字节，避免 bufio 把下一行读入 Go 缓冲区而无法丢弃。
		if _, err := io.ReadFull(t.reader, buf); err != nil {
			if text, epoch, ok := t.flushPartial(); ok {
				if !t.deliver(lineResult{text: text, epoch: epoch}) {
					return
				}
			}
			t.mu.Lock()
			t.readErr = err
			t.mu.Unlock()
			return
		}
		text, epoch, complete := t.appendByte(buf[0])
		if complete && !t.deliver(lineResult{text: text, epoch: epoch}) {
			return
		}
	}
}

// appendByte 把字节追加到当前行；审批边界负责清空旧的部分行。
func (t *terminalInput) appendByte(b byte) (string, uint64, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if b == '\n' {
		line := strings.TrimRight(string(t.partial), "\r")
		t.partial = t.partial[:0]
		return line, t.epoch, true
	}
	t.partial = append(t.partial, b)
	return "", 0, false
}

// flushPartial 在输入结束时交付没有换行符的最后一行。
func (t *terminalInput) flushPartial() (string, uint64, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.partial) == 0 {
		return "", 0, false
	}
	line := strings.TrimRight(string(t.partial), "\r")
	t.partial = t.partial[:0]
	return line, t.epoch, true
}

func (t *terminalInput) deliver(result lineResult) bool {
	select {
	case t.lines <- result:
		return true
	case <-t.stop:
		return false
	}
}

// ReadLine 在 ctx 结束时可中断，未消费完的行仍留在队列中。
func (t *terminalInput) ReadLine(ctx context.Context) (string, error) {
	return t.readLine(ctx, 0)
}

// ReadApprovalLine 只接受 epoch 及之后完成的行，旧输入不会被当作授权。
func (t *terminalInput) ReadApprovalLine(ctx context.Context, epoch uint64) (string, error) {
	return t.readLine(ctx, epoch)
}

func (t *terminalInput) readLine(ctx context.Context, minEpoch uint64) (string, error) {
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case result, ok := <-t.lines:
			if !ok {
				t.mu.Lock()
				err := t.readErr
				t.mu.Unlock()
				if err != nil {
					return "", err
				}
				return "", io.EOF
			}
			if result.epoch < minEpoch {
				// 边界前已排队的旧行直接跳过，继续等待本次授权。
				continue
			}
			return result.text, nil
		}
	}
}

// BeginApproval 建立审批输入边界并返回新的代次。
//
// 先刷新终端内核输入队列，再提升代次并清空已组装的部分行；队列中的旧行
// 由 ReadApprovalLine 按代次跳过。调用方应在打印审批提示前调用一次，
// 打印后不得再次清队列，否则可能丢掉刚输入的有效回答。
func (t *terminalInput) BeginApproval() uint64 {
	if t.file != nil {
		_ = flushTerminalInput(t.file)
	}
	t.mu.Lock()
	t.epoch++
	t.partial = t.partial[:0]
	epoch := t.epoch
	t.mu.Unlock()
	t.dropQueued()
	return epoch
}

// partialLen 返回当前尚未结束的行长度，供测试确认审批边界已清空部分行。
func (t *terminalInput) partialLen() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.partial)
}

func (t *terminalInput) dropQueued() {
	for {
		select {
		case _, ok := <-t.lines:
			if !ok {
				return
			}
		default:
			return
		}
	}
}

// Close 停止读取并等待 goroutine 结束；可关闭的输入源会先被关闭以唤醒阻塞读。
func (t *terminalInput) Close() error {
	t.once.Do(func() {
		close(t.stop)
		if t.closer != nil {
			_ = t.closer.Close()
		}
	})
	select {
	case <-t.done:
		return nil
	case <-time.After(2 * time.Second):
		return errors.New("终端读取未能停止")
	}
}

type replConfig struct {
	runner  turnRunner
	store   *clisession.Store
	history []agentcore.Turn
	version int64

	workdir string
	write   bool
	verbose bool

	stdin  io.Reader
	stdout io.Writer
	stderr io.Writer
}

// runREPL 串行处理一行一问的交互会话。
//
// 环境与 SQLite 由调用方在进程级打开一次；每轮独立创建 context 与预算，
// 成功轮次提交后再显示下一个提示符。
func runREPL(ctx context.Context, cfg replConfig) int {
	input := newTerminalInput(cfg.stdin)
	defer input.Close()
	hooks := &cliHooks{
		source:     input,
		output:     cfg.stderr,
		allowWrite: cfg.write,
		verbose:    cfg.verbose || cfg.write,
		workdir:    cfg.workdir,
	}

	sessionCtx, cancelSession := context.WithCancel(ctx)
	defer cancelSession()

	// SIGINT 按活动状态路由：运行或审批中只取消当前任务，空闲时结束会话。
	var mu sync.Mutex
	var active context.CancelFunc

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt)
	stopWatch := make(chan struct{})
	go func() {
		for {
			select {
			case <-stopWatch:
				return
			case <-sessionCtx.Done():
				return
			case <-sigCh:
				mu.Lock()
				cancel := active
				mu.Unlock()
				if cancel != nil {
					cancel()
				} else {
					cancelSession()
				}
			}
		}
	}()
	defer func() {
		signal.Stop(sigCh)
		close(stopWatch)
	}()

	history := append([]agentcore.Turn(nil), cfg.history...)
	if len(history) > 20 {
		history = history[len(history)-20:]
	}
	version := cfg.version

	for {
		if _, err := fmt.Fprint(cfg.stderr, "pi> "); err != nil {
			fmt.Fprintln(cfg.stderr, "写入提示符:", err)
			return 1
		}
		line, err := input.ReadLine(sessionCtx)
		if err != nil {
			if sessionCtx.Err() != nil || errors.Is(err, io.EOF) {
				return 0
			}
			fmt.Fprintln(cfg.stderr, "读取输入:", err)
			return 1
		}

		task := strings.TrimSpace(line)
		if task == "" {
			continue
		}
		if task == "/exit" {
			return 0
		}

		hooks.inputClosed = false
		hooks.inputErr = nil
		display := &replDisplay{out: cfg.stdout}
		turnCtx, cancelTurn := context.WithCancel(sessionCtx)
		mu.Lock()
		active = cancelTurn
		mu.Unlock()

		result, runErr := cfg.runner.run(turnCtx, history, task, hooks.hooks(), display.emit)
		displayErr := display.finish()
		mu.Lock()
		active = nil
		cancelTurn()
		mu.Unlock()

		// 审批中 EOF 视为交互结束；不应继续显示假成功。
		if hooks.inputClosed {
			return 0
		}
		if runErr != nil || displayErr != nil || hooks.inputErr != nil {
			reason := result.Reason
			if reason == "" && runErr != nil {
				reason = runErr.Error()
			}
			if reason == "" && displayErr != nil {
				reason = displayErr.Error()
			}
			if reason == "" && hooks.inputErr != nil {
				reason = hooks.inputErr.Error()
			}
			if reason == "" {
				reason = "运行失败"
			}
			fmt.Fprintf(cfg.stderr, "运行结束（%s）: %s\n", result.Status, reason)
			return 1
		}
		if result.Status != agentcore.StatusCompleted {
			reason := result.Reason
			if reason == "" {
				reason = "运行未完成"
			}
			fmt.Fprintf(cfg.stderr, "运行结束（%s）: %s\n", result.Status, reason)
			if result.Status == agentcore.StatusUnknown {
				fmt.Fprintln(cfg.stderr, "工具结果未知，可能已产生外部影响；请人工核查，禁止自动重放。")
			}
			// 未完成的轮次不进入历史；可恢复的模型错误允许继续提问。
			continue
		}

		if cfg.store != nil {
			persistCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			inserted, err := cfg.store.Append(persistCtx, version, agentcore.Turn{Messages: result.Messages})
			cancel()
			if err != nil {
				fmt.Fprintln(cfg.stderr, "本轮未保存:", err)
				return 1
			}
			version = inserted
		}
		history = append(history, agentcore.Turn{Messages: result.Messages})
		if len(history) > 20 {
			history = history[len(history)-20:]
		}
	}
}

// replDisplay 把增量写到 stdout；没有增量时用助手终态文本补显一次。
//
// 每条助手回复结束时只补充缺失的行边界，不重复输出终态文本。
type replDisplay struct {
	out       io.Writer
	deltaSeen bool
	last      byte
}

func (d *replDisplay) write(text string) error {
	if text == "" {
		return nil
	}
	if _, err := io.WriteString(d.out, text); err != nil {
		return err
	}
	d.last = text[len(text)-1]
	return nil
}

// boundary 在该行尚未结束时补一个换行。
func (d *replDisplay) boundary() error {
	if d.last == 0 || d.last == '\n' {
		return nil
	}
	if _, err := io.WriteString(d.out, "\n"); err != nil {
		return err
	}
	d.last = '\n'
	return nil
}

func (d *replDisplay) emit(_ context.Context, event agentcore.Event) error {
	switch value := event.(type) {
	case agentcore.TextDelta:
		if value.Text == "" {
			return nil
		}
		if err := d.write(value.Text); err != nil {
			return err
		}
		d.deltaSeen = true
	case agentcore.MessageEnded:
		if !d.deltaSeen {
			if err := d.write(agentcore.TextContent(value.Message)); err != nil {
				return err
			}
		}
		d.deltaSeen = false
		if err := d.boundary(); err != nil {
			return err
		}
	}
	return nil
}

// finish 处理没有正常 MessageEnded 的异常终止，仍只补一次行边界。
func (d *replDisplay) finish() error {
	return d.boundary()
}
