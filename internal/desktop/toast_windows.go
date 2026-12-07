//go:build windows

package desktop

import (
	"fmt"
	"html"
	"log"
	"os"
	"os/exec"
	"runtime/debug"
	"strings"
	"sync"
	"syscall"
	"time"

	toast "git.sr.ht/~jackmordaunt/go-toast/v2"
)

// toastAppID 是 toast 的 AppUserModelID：Windows 用它归组通知中心条目，
// 与应用名保持一致的展示形态即可（无需注册表级 AppData）。
const toastAppID = "KShell"

// toastTimeout 是单次 toast 的最长等待：COM/WinRT 卡死时不能把截图提交
// （Wails 绑定调用）一起拖住。
const toastTimeout = 3 * time.Second

// toastPush 是真正执行通知推送的接缝，单测注入用。
//
// 默认走 PowerShell 子进程，而不是 go-toast 的进程内 WinRT Push：
// 2026-12-07 实测 go-toast v2.0.3 的 notifications.GetDefault() 在第二次
// 通知时会触发 0xC0000005 访问违规（COM vtable 调用），Go 的 recover 接不住
// SEH，整个桌面进程随之消失（截图保存后的系统通知正好走这条路径）。
// 隔离到子进程后，WinRT 再崩也只是这一次提示失败。
var toastPush = pushToastViaPowerShell

// toastXML 构造最小可用的 ToastGeneric 通知体（标题/正文按 XML 规则转义）。
func toastXML(title, body string) string {
	return fmt.Sprintf(`<toast><visual><binding template="ToastGeneric"><text>%s</text><text>%s</text></binding></visual></toast>`,
		html.EscapeString(title), html.EscapeString(body))
}

// toastScript 生成发通知的 PowerShell 脚本；XML 经临时文件传入，
// 避免标题/正文进入命令行（PowerShell 的引号规则与 XML 转义叠加极易出错）。
func toastScript(xmlPath, appID string) string {
	return fmt.Sprintf(`$ErrorActionPreference = 'Stop'
[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] | Out-Null
[Windows.UI.Notifications.ToastNotification, Windows.UI.Notifications, ContentType = WindowsRuntime] | Out-Null
[Windows.Data.Xml.Dom.XmlDocument, Windows.Data.Xml.Dom.XmlDocument, ContentType = WindowsRuntime] | Out-Null
$doc = New-Object Windows.Data.Xml.Dom.XmlDocument
$doc.LoadXml((Get-Content -Raw -LiteralPath %s))
$t = New-Object Windows.UI.Notifications.ToastNotification $doc
[Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier(%s).Show($t)
`, psLiteral(xmlPath), psLiteral(appID))
}

// psLiteral 把字符串转成 PowerShell 单引号字面量（内部单引号双写）。
func psLiteral(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// pushToastViaPowerShell 在独立进程里发通知，主进程完全不加载 WinRT/COM。
func pushToastViaPowerShell(n toast.Notification) error {
	f, err := os.CreateTemp("", "kshell-toast-*.xml")
	if err != nil {
		return fmt.Errorf("toast temp: %w", err)
	}
	defer os.Remove(f.Name())
	if _, err := f.WriteString(toastXML(n.Title, n.Body)); err != nil {
		f.Close()
		return fmt.Errorf("toast write: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("toast close: %w", err)
	}
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", toastScript(f.Name(), toastAppID))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("powershell toast: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

type toastJob struct {
	title, body string
	reply       chan error
}

var (
	toastStart sync.Once
	toastJobs  = make(chan toastJob, 8)
)

// newAgentToast 构造一条系统通知（独立出来便于做构造层面的单测）。
func newAgentToast(title, body string) toast.Notification {
	return toast.Notification{AppID: toastAppID, Title: title, Body: body}
}

// showAgentToast 弹出 Windows 系统通知；失败返回 error，调用方降级为仅 emit。
//
// 推送串行到单条 worker 上：每次通知要拉起一个 PowerShell 子进程，串行避免
// 短时间大量并发进程，也保证通知按产生顺序出现。
func showAgentToast(title, body string) error {
	toastStart.Do(func() { goSafe("toast-worker", toastWorker) })
	reply := make(chan error, 1)
	// 队列满即丢弃：toast 是提示，不能反压截图交付。
	select {
	case toastJobs <- toastJob{title: title, body: body, reply: reply}:
	default:
		return fmt.Errorf("toast queue full")
	}
	select {
	case err := <-reply:
		return err
	case <-time.After(toastTimeout):
		return fmt.Errorf("toast timeout after %s", toastTimeout)
	}
}

// toastWorker 串行消费队列。
func toastWorker() {
	defer log.Printf("toast worker 已退出：后续通知将全部超时（queue 仍可入队）")
	for job := range toastJobs {
		job.reply <- pushToastSafely(job.title, job.body)
	}
}

// pushToastSafely 兜底单次 Push 的 panic：toast 只是提示，绝不能带走应用。
func pushToastSafely(title, body string) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("toast panic: %v", v)
			log.Printf("toast panic 已拦截: %v\n%s", v, debug.Stack())
		}
	}()
	return toastPush(newAgentToast(title, body))
}
