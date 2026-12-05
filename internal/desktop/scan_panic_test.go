package desktop

import "testing"

// 扫描 panic 被 goSafe 兜底后必须显式收尾「扫描中」标志：
// 原行为是 panic 直接杀进程，兜底后若只记录日志，前端会永远停在扫描中且不再恢复。
func TestRunScanPanicClearsScanningAndRethrows(t *testing.T) {
	silenceLog(t)
	a := &App{}
	a.scanning = true
	a.pendingScan = true

	func() {
		defer func() {
			if v := recover(); v == nil {
				t.Fatal("panic 应原样抛出，交由 goSafe 记录完整栈")
			}
		}()
		func() {
			defer a.scanPanicGuard()
			panic("scan boom")
		}()
	}()

	a.mu.Lock()
	defer a.mu.Unlock()
	if a.scanning {
		t.Fatal("panic 后 scanning 仍为 true，前端会永远显示扫描中")
	}
	if a.pendingScan {
		t.Fatal("panic 后 pendingScan 未清，可能误触发下一轮")
	}
}

// 正常返回时守卫不应改变任何状态。
func TestScanPanicGuardNoopWithoutPanic(t *testing.T) {
	silenceLog(t)
	a := &App{}
	a.scanning = true

	func() {
		defer a.scanPanicGuard()
	}()

	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.scanning {
		t.Fatal("未发生 panic 时不应清除 scanning 标志")
	}
}
