package desktop

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
)

// crashLogMaxSize 与 desktop.log 同量级：panic 循环时不至于把磁盘写爆，
// 仍保留最近一次完整崩溃栈（轮转一份 .old）。
const crashLogMaxSize = 2 << 20

// enableCrashOutput 把 Go runtime 的崩溃输出（panic / throw / fatal error 的
// 完整栈）落到 <dir>/crash.log。log 包只接住 log.Printf；runtime 崩溃直接写
// fd 2，而 windowsgui 子系统没有控制台，不接这一层就只剩「进程消失」。
// 返回落盘路径；失败时调用方仍应继续启动（只是失去崩溃现场）。
func enableCrashOutput(dir string) (string, error) {
	path := filepath.Join(dir, "crash.log")
	if fi, err := os.Stat(path); err == nil && fi.Size() > crashLogMaxSize {
		_ = os.Rename(path, path+".old")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return "", err
	}
	// SetCrashOutput 内部会 dup fd，关闭文件不影响崩溃时的写入。
	defer f.Close()
	if err := debug.SetCrashOutput(f, debug.CrashOptions{}); err != nil {
		return "", fmt.Errorf("SetCrashOutput: %w", err)
	}
	return path, nil
}
