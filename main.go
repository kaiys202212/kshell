// Wails 桌面版入口（根包 main）。TUI 入口在 cmd/kshell，两者互不影响。
// 注意：本文件不加构建标签——wails build 的绑定生成阶段会剔除 desktop 等标签，
// 根包必须无条件可编译；frontend/dist 由 .gitkeep 占位保证 embed 始终可解析。
// 平台差异逻辑一律放 internal/desktop（托盘、关闭行为），这里只做装配。
package main

import (
	"embed"
	"fmt"
	"io/fs"
	"log"
	"os"
	"runtime"
	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
	"github.com/yangk/kshell/internal/agenthook"
	"github.com/yangk/kshell/internal/cursoragent"
	"github.com/yangk/kshell/internal/desktop"
	"github.com/yangk/kshell/internal/mcparchive"
	"github.com/yangk/kshell/internal/mcpssh"
	"github.com/yangk/kshell/internal/remote"
)

//go:embed all:frontend/dist
var assets embed.FS

//go:embed build/appicon.png
var appIconPNG []byte

//go:embed build/windows/icon.ico
var trayIconICO []byte

//go:embed build/cli
var cliDir embed.FS

// cliBinary 从 build/cli 挑出内嵌的最小 agent CLI 二进制（build.ps1 -Desktop
// 先编 cmd/kshell-cli 放入该目录；README.md 是编译占位）。按可执行魔数识别，
// 只嵌到占位文件（dev 构建）时返回 nil，释放步骤据此跳过。
func cliBinary() []byte {
	entries, err := fs.ReadDir(cliDir, "build/cli")
	if err != nil {
		return nil
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		b, err := fs.ReadFile(cliDir, "build/cli/"+e.Name())
		if err != nil || len(b) < 4 || !isExecutableMagic(b) {
			continue
		}
		return b
	}
	return nil
}

// isExecutableMagic 识别 PE / ELF / Mach-O 文件头。
func isExecutableMagic(b []byte) bool {
	switch {
	case b[0] == 'M' && b[1] == 'Z': // PE（Windows）
		return true
	case b[0] == 0x7f && b[1] == 'E' && b[2] == 'L' && b[3] == 'F': // ELF（Linux）
		return true
	case b[0] == 0xCF && b[1] == 0xFA, b[0] == 0xCA && b[1] == 0xFE: // Mach-O 64/32 位
		return true
	}
	return false
}

// trayIcon 按平台选择托盘图标：Windows 通知区只认 ICO（见 energye/systray Windows 实现），
// 其它平台（Linux 走 dbus）用 PNG。
func trayIcon() []byte {
	if runtime.GOOS == "windows" {
		return trayIconICO
	}
	return appIconPNG
}

// desktopApp 是暴露给前端的绑定对象（Task 3 起逐步实现各方法）；
// 托盘图标在装配期经 Options 注入（embed 数据在包初始化时即可用）；
// StartHidden 在此一并透传（os.Args 在包初始化时已可用），Startup 据此同步
// windowHidden 标志，避免静默拉起后「窗口实际隐藏、标志仍为 false」的语义滞后。
var desktopApp = desktop.NewAppWith(desktop.Options{
	TrayIcon:    trayIcon(),
	StartHidden: startHiddenFromArgs(os.Args),
	CLIBinary:   cliBinary(),
	Assets:      assets,
})

// startHiddenFromArgs 判定本次是否为开机自启动的静默拉起：只认 os.Args[1]
// （即应用自己的第一个参数），避免用户在会话参数里误传同名值。
// 该判定放在隐藏子命令分发之后、PrepareLaunch 之前，保证 agent-hook /
// askpass / mcp-* 等子命令路径完全不受影响。
func startHiddenFromArgs(args []string) bool {
	return len(args) > 1 && args[1] == "--autostart-hidden"
}

// desktopOptions 组装 Wails 启动选项（拆出来便于测试断言 StartHidden 透传）。
//
// Frameless：标题栏由前端自绘（页签直接排进标题栏）。Wails v2 默认走
// framelessWithDecorations 分支（DWM 扩展边框进客户区），因此缩放边框、系统阴影、
// 最小化/最大化动画都保留，只是标题栏内容归前端——窗口拖拽靠 CSS
// --wails-draggable:drag（见 style.css 的 .kshell-drag）。
func desktopOptions(src fs.FS, startHidden bool) *options.App {
	return &options.App{
		Title: "Capybara",
		// Wails 内部日志转发到 desktop.log：默认 logger 写 stdout，windowsgui
		// 下不可见，Wails 自己 os.Exit(-1)/Fatal 前的最后一条线索会丢。
		Logger:    desktop.WailsLogger(),
		Width:     1280,
		Height:    800,
		MinWidth:  960,
		MinHeight: 640,
		Frameless: true,
		// 默认最大化启动（2026-10-04 优化轮）
		WindowStartState: options.Maximised,
		// frameless 换用纯无框分支：默认 framelessWithDecorations（WS_THICKFRAME 等 DWM
		// 装饰）在 200% DPI 下最大化时输入命中区会错位（能看不能敲）。纯无框分支不进
		// 这条 WM 路径，高 DPI 最大化输入正常（2026-11-02 排查轮）。
		Windows: &windows.Options{
			DisableFramelessWindowDecorations: true,
		},
		// 开机自启动静默拉起：启动即隐藏进托盘，托盘「显示主窗口」照常唤起。
		// 升级拉起（--after-update）不传该参数，窗口照常出现。
		StartHidden: startHidden,
		AssetServer: &assetserver.Options{
			Assets: src,
			// HTML 浏览器页签的子资源通道：Wails 仅在内嵌资产未命中时回调此 Handler，
			// 内部有工作区根限定 + 扩展名白名单（见 internal/desktop/files_asset.go）。
			Handler: desktopApp.WorkspaceFileHandler(),
		},
		OnStartup:     desktopApp.Startup,
		OnBeforeClose: desktopApp.BeforeClose,
		SingleInstanceLock: &options.SingleInstanceLock{
			UniqueId:               "kshell-desktop",
			OnSecondInstanceLaunch: desktopApp.OnSecondInstanceLaunch,
		},
		// 退出时收掉所有内嵌终端，避免 pty 里的 CLI 子进程残留
		OnShutdown: desktopApp.Shutdown,
		Bind: []interface{}{
			desktopApp,
		},
	}
}

// RunDesktop 用给定的前端资源启动 Wails 窗口（拆出来便于测试）。
func RunDesktop(src fs.FS, startHidden bool) error {
	return wails.Run(desktopOptions(src, startHidden))
}

func main() {
	// SSH ASKPASS：OpenSSH 会再拉起本进程回填密码；必须在一切初始化之前退出。
	if remote.TryAskPassMain(os.Args) {
		return
	}
	// agent-hook 隐藏子命令：agent CLI 的 hook/notify 会拉起本进程投递事件。
	// 必须放在一切初始化之前直接返回，绝不初始化 Wails / 拉起第二个窗口；
	// Handle 恒返回 0，hook 非零退出会向 agent 报错、打扰对话。
	if len(os.Args) >= 2 && os.Args[1] == "agent-hook" {
		os.Exit(agenthook.Handle(os.Args[1:]))
	}
	// 必须在 Wails 单实例锁之前返回，否则作为 MCP / cursor-agent 代理启动会变成第二次拉起桌面窗口。
	if cursoragent.ShouldProxy() {
		os.Exit(cursoragent.Main())
	}
	if len(os.Args) > 1 && os.Args[1] == "mcp-archive" {
		if err := mcparchive.Main(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "mcp-ssh" {
		if err := mcpssh.Main(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	// 日志与崩溃落盘必须早于 PrepareLaunch / Wails 初始化就位：
	// windowsgui 下 stderr 不可见，晚一步这些阶段的崩溃就只剩「进程消失」。
	desktop.EnableEarlyDiagnostics()
	// 升级拉起时在单实例锁之前清场（兼容旧版替换脚本只 Start-Process 的路径）。
	_ = desktop.PrepareLaunch(os.Args)
	err := RunDesktop(assets, startHiddenFromArgs(os.Args))
	// 主循环返回意味着主线程消息泵收到 WM_QUIT：这是一条无退出审计的静默
	// 退出路径，必须留痕，否则进程消失时无法区分 os.Exit 与正常返回。
	log.Printf("桌面端主循环返回: err=%v（进程即将退出）", err)
	if err != nil {
		fmt.Fprintln(os.Stderr, "kshell 桌面版启动失败:", err)
		os.Exit(1)
	}
}
