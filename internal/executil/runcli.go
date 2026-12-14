package executil

import (
	"bytes"
	"context"
	"time"
)

// runCLIKillGrace 是树杀后等待 Wait 返回的宽限：正常会立即返回；孙进程仍持有
// 句柄时也不能让调用方无限等下去（丢残余输出，优先保证调用方可返回）。
var runCLIKillGrace = 500 * time.Millisecond

// RunCLI 执行一次短命令并收齐 stdout/stderr，超时用进程树杀收尾。
//
// 不用 exec.CommandContext：Windows 上 npm 的 .cmd 包装经 cmd.exe 执行，node
// 真身是孙进程，CommandContext 超时只杀 cmd.exe，node 会成孤儿（codebuddy
// 探测曾实测堆积 88 个 ~140MB 孤儿）。
//
// 注意：Stdout/Stderr 设为非 *os.File 时 os/exec 仍会建管道与拷贝协程，Wait
// 依旧要等管道 EOF；真正的兜底是 timer + 进程树杀 + 宽限（孙进程若脱离进程树
// 仍持有写端，最多留下一个有界的等待协程，不影响调用方返回）。
//
// 超时返回 context.DeadlineExceeded；正常退出保留 *exec.ExitError 语义。
// timeout<=0 表示不设超时（仅测试/特殊场景使用）。
func RunCLI(bin string, args []string, timeout time.Duration) (stdout, stderr []byte, err error) {
	cmd := NewCLICommand(context.Background(), bin, args)
	PrepareProcessGroup(cmd)
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	if timeout <= 0 {
		err = <-done
		return out.Bytes(), errBuf.Bytes(), err
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case err = <-done:
		return out.Bytes(), errBuf.Bytes(), err
	case <-timer.C:
		KillProcessTree(cmd)
		select {
		case <-done:
			return out.Bytes(), errBuf.Bytes(), context.DeadlineExceeded
		case <-time.After(runCLIKillGrace):
			// Wait 尚未返回：不再读 buffer（可能仍有并发写），直接放弃残余输出。
			return nil, nil, context.DeadlineExceeded
		}
	}
}
