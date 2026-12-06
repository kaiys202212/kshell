package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yangk/kshell/internal/agentapi"
	"github.com/yangk/kshell/internal/chat"
	"github.com/yangk/kshell/internal/config"
	"github.com/yangk/kshell/internal/discovery"
	"github.com/yangk/kshell/internal/hub"
	"github.com/yangk/kshell/internal/hubtools"
	"github.com/yangk/kshell/internal/providers"
	"github.com/yangk/kshell/internal/weixin"
)

// wxStatusApp 构造带最小依赖的 App（Windows/Scan 注入满足 ready()，无扫描数据）。
func wxStatusApp(t *testing.T) *App {
	t.Helper()
	return NewAppWith(Options{
		Home:    t.TempDir(),
		Windows: NewWindowManager(&stubLauncher{}, nil),
		Scan: func(string, []providers.Provider, string, discovery.ScanOptions) (*discovery.Result, error) {
			return &discovery.Result{}, nil
		},
		Emit: func(string, ...any) {},
	})
}

// HubCommand("#?") 返回含命令表的非空回复（wxExecutor 对 nil manager 安全）。
func TestWeixinHubCommandHelp(t *testing.T) {
	app := wxStatusApp(t)
	replies, err := app.HubCommand("#?")
	if err != nil {
		t.Fatalf("HubCommand: %v", err)
	}
	if len(replies) == 0 || replies[0].Text == "" {
		t.Fatalf("#? 应返回非空命令表: %+v", replies)
	}
	if !strings.Contains(replies[0].Text, "#l") {
		t.Errorf("命令表应含 #l: %q", replies[0].Text)
	}
}

// HubCommand("#l") 空会话回「暂无会话」（wxStatusApp 未设置语言，默认英文文案；
// 命令层文案随语言配置走，见 internal/hub/lang.go）。
func TestWeixinHubCommandListEmpty(t *testing.T) {
	app := wxStatusApp(t)
	replies, err := app.HubCommand("#l")
	if err != nil {
		t.Fatalf("HubCommand: %v", err)
	}
	if len(replies) != 1 || replies[0].Text != "No sessions yet" {
		t.Fatalf("#l 空会话应回 No sessions yet: %+v", replies)
	}
}

// recordHubMessage 出站钩子：agent 消息经 Runtime.OnHubMessage 异步镜像到
// Bridge 并真正 sendmessage（httptest 服务端作为 iLink client 的 baseURL）。
func TestWeixinRecordHubMessageMirror(t *testing.T) {
	var mu chan struct{} = make(chan struct{}, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ilink/bot/sendmessage" {
			mu <- struct{}{}
		}
		_, _ = w.Write([]byte(`{"code":0}`))
	}))
	t.Cleanup(srv.Close)

	app := wxStatusApp(t)
	r := weixin.NewRuntime(newWXExecutor(app), "zh-CN")
	r.SetPersist(func(weixin.WeixinPersist) error { return nil })
	r.SetBaseURL(srv.URL)
	r.Configure("tok", "u1")
	bridge := r.GetBridge()
	if bridge == nil {
		t.Fatal("Configure 后应有 bridge")
	}
	// 入站建立发送上下文（白名单 u1）。
	bridge.HandleInbound("u1", "ct-1", "hi")
	app.mu.Lock()
	app.wx = r
	app.mu.Unlock()

	// agent 消息出站镜像：异步 → 等服务端收到 sendmessage。
	app.recordHubMessage(hub.Message{Kind: "agent", Text: "hello bridge"})
	select {
	case <-mu: // 收到 sendmessage 即通过
	case <-time.After(2 * time.Second):
		t.Fatal("出站镜像未触发 sendmessage")
	}
}

// WeixinStatus 各字段映射（Bound/Running/Wxid/Pending/Undelivered/Binding）。
func TestWeixinStatusView(t *testing.T) {
	app := wxStatusApp(t)
	// 未装配：idle。
	st := app.WeixinStatus()
	if st.Bound || st.Running || st.Binding != "idle" {
		t.Fatalf("未装配 Status = %+v", st)
	}

	r := weixin.NewRuntime(newWXExecutor(app), "zh-CN")
	r.SetPersist(func(weixin.WeixinPersist) error { return nil })
	r.Configure("tok", "u-me")
	app.mu.Lock()
	app.wx = r
	app.mu.Unlock()

	st = app.WeixinStatus()
	if !st.Bound || !st.Running || st.Wxid != "u-me" || st.Binding != "idle" {
		t.Fatalf("Status = %+v", st)
	}

	// Unbind 后归零。
	if err := app.WeixinUnbind(); err != nil {
		t.Fatalf("WeixinUnbind: %v", err)
	}
	st = app.WeixinStatus()
	if st.Bound || st.Running || st.Wxid != "" {
		t.Fatalf("Unbind 后 Status = %+v", st)
	}
}

// 绑定状态机：未绑定时 BindStatus 为 idle；已绑定时 Bind 允许重扫（-14 过期
// 恢复路径）；绑定进行中再 Bind 报错（不测真实网络）。
func TestWeixinBindGuards(t *testing.T) {
	app := wxStatusApp(t)
	if got := app.WeixinBindStatus(); got != "idle" {
		t.Fatalf("初始 BindStatus = %q", got)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ilink/bot/get_bot_qrcode" {
			_, _ = w.Write([]byte(`{"code":0,"qrcode_img_content":"https://qr/x","qrcode":"key-1"}`))
			return
		}
		_, _ = w.Write([]byte(`{"code":0}`))
	}))
	t.Cleanup(srv.Close)
	r := weixin.NewRuntime(newWXExecutor(app), "zh-CN")
	r.SetPersist(func(weixin.WeixinPersist) error { return nil })
	r.SetBaseURL(srv.URL)
	r.Configure("tok", "u1")
	app.mu.Lock()
	app.wx = r
	app.mu.Unlock()
	// 已绑定允许重扫：返回二维码 URL，状态进入 pending。
	url, err := app.WeixinBind()
	if err != nil || url == "" {
		t.Fatalf("已绑定 WeixinBind 应允许重扫: url=%q err=%v", url, err)
	}
	// 绑定进行中拒绝。
	if _, err := app.WeixinBind(); err == nil {
		t.Fatal("绑定进行中再 Bind 应报错")
	}
	r.Stop()
}

// startWeixin 装配：配置有 token → Runtime 就绪并运行；配置为空 → Runtime 就绪但未运行。
func TestWeixinStartWeixinAssembly(t *testing.T) {
	app := wxStatusApp(t)
	cfg := config.Default()
	cfg.Weixin = config.WeixinConfig{Enabled: true, Token: "tok", Wxid: "u1"}
	app.mu.Lock()
	app.opts.Config = cfg
	app.mu.Unlock()

	app.startWeixin()
	r := app.wxRuntime()
	if r == nil {
		t.Fatal("startWeixin 应装配 Runtime")
	}
	st := app.WeixinStatus()
	if !st.Bound || !st.Running || st.Wxid != "u1" {
		t.Fatalf("有凭据 Status = %+v", st)
	}
	r.Stop()

	// 空配置：Runtime 存在但未启动（等扫码）。
	app2 := wxStatusApp(t)
	app2.mu.Lock()
	app2.opts.Config = config.Default()
	app2.mu.Unlock()
	app2.startWeixin()
	st2 := app2.WeixinStatus()
	if st2.Bound || st2.Running || st2.Binding != "idle" {
		t.Fatalf("空配置 Status = %+v", st2)
	}
}

// weixinTranscriber 映射：hubtools「模型不支持音频」哨兵应映射为
// weixin.ErrVoiceUnsupported（%w 包裹保留原 key 供日志归因），其余错误原样透传。
func TestWeixinTranscriberMapsAudioUnsupported(t *testing.T) {
	app := wxStatusApp(t)
	orig := app.snapshot().Config.Model
	app.mu.Lock()
	app.opts.Config.Model.Platforms = []config.ModelPlatform{{
		ID: "p1", Name: "p", OpenAIBaseURL: "http://unused", APIKey: "k", Models: []string{"m1"},
	}}
	app.opts.Config.Model.ActivePlatformID = "p1"
	app.mu.Unlock()
	defer func() {
		app.mu.Lock()
		app.opts.Config.Model = orig
		app.mu.Unlock()
	}()

	tr := app.weixinTranscriber()
	if tr == nil {
		t.Fatal("weixinTranscriber 应非 nil")
	}

	// 平台配置了专用 ASR 模型：转写路径由 hubtools 决定，这里不真正发请求，
	// 只验证映射逻辑 —— 用无网络 BaseURL 会以连接错误失败，属普通错误透传。
	_, err := tr(context.Background(), []byte("x"))
	if err != nil && errors.Is(err, weixin.ErrVoiceUnsupported) {
		t.Fatalf("连接错误不应被判为不支持音频: %v", err)
	}

	// 哨兵映射：直接构造 hubtools 哨兵经映射函数（与闭包内同款逻辑）。
	wrapped := fmt.Errorf("%w: 状态码 400", hubtools.ErrChatAudioUnsupported)
	mapped := mapVoiceErr(wrapped)
	if !errors.Is(mapped, weixin.ErrVoiceUnsupported) {
		t.Fatalf("hubtools 哨兵应映射为 weixin.ErrVoiceUnsupported: %v", mapped)
	}
	if !errors.Is(mapped, hubtools.ErrChatAudioUnsupported) {
		t.Fatalf("映射应保留原哨兵链供日志: %v", mapped)
	}
	other := context.DeadlineExceeded
	if mapVoiceErr(other) != other {
		t.Fatalf("普通错误应原样透传: %v", mapVoiceErr(other))
	}
}

// HubPickTarget 是 AgentHub 无精确目标时的待选入口：返回编号列表、暂存正文，
// 不写 hub 历史（原话可见性由前端本地渲染，权威落盘在发送链）、不投递。
func TestWeixinHubPickTarget(t *testing.T) {
	app := wxApp(t, []providers.Session{
		{ID: "s1", ToolID: "claude", Workspace: `D:\ws\a`, Title: "会话A"},
	})
	app.mu.Lock()
	app.opts.Config.Language = "zh-CN"
	app.mu.Unlock()
	store := app.snapshot().HubStore
	if store == nil {
		t.Fatal("wxApp 未装配 HubStore")
	}

	view, err := app.HubPickTarget("  随便看看  ")
	if err != nil {
		t.Fatalf("HubPickTarget: %v", err)
	}
	if !view.Pending {
		t.Fatal("有会话时应报告进入待选菜单（前端据此清草稿）")
	}
	if len(view.Replies) != 1 {
		t.Fatalf("应返回一条待选回复: %+v", view.Replies)
	}
	text := view.Replies[0].Text
	if !strings.Contains(text, "未精确匹配到会话") ||
		!strings.Contains(text, "1. 新建 session") ||
		!strings.Contains(text, "2. [a] claude 会话A") {
		t.Fatalf("待选回复应含分组菜单: %q", text)
	}
	// 不落盘：原话可见性由前端本地渲染，权威落盘在发送链。
	for _, msg := range store.List() {
		if msg.Kind == "user" && msg.Text == "随便看看" {
			t.Fatalf("HubPickTarget 不得写 hub 历史（前端本地渲染负责可见性）: %+v", msg)
		}
	}

	// 无会话：仍进菜单（仅新建入口，Pending=true），前端可清草稿。
	empty := wxApp(t, nil)
	empty.mu.Lock()
	empty.opts.Config.Language = "zh-CN"
	empty.mu.Unlock()
	view, err = empty.HubPickTarget("随便看看")
	if err != nil {
		t.Fatalf("HubPickTarget(empty): %v", err)
	}
	if !view.Pending {
		t.Fatal("无会话仅新建入口时应报告进入待选菜单")
	}
	if len(view.Replies) != 1 || !strings.Contains(view.Replies[0].Text, "1. 新建 session") {
		t.Fatalf("无会话应回仅新建入口待选: %+v", view.Replies)
	}
}

// injectWXRunner 注入微信管理者循环桩并返回调用计数指针。
func injectWXRunner(app *App, fn func(ctx context.Context, input string, opts agentapi.RunOpts) (agentapi.RunResult, error)) *int {
	calls := 0
	app.mu.Lock()
	app.wxRunner = func(ctx context.Context, input string, opts agentapi.RunOpts) (agentapi.RunResult, error) {
		calls++
		return fn(ctx, input, opts)
	}
	app.mu.Unlock()
	return &calls
}

// injectWXResumeRunner 注入微信挂起反问显式续跑桩并返回调用计数指针。
func injectWXResumeRunner(app *App, fn func(ctx context.Context, input string, opts agentapi.RunOpts) (agentapi.RunResult, error)) *int {
	calls := 0
	app.mu.Lock()
	app.wxResumeRunner = func(ctx context.Context, input string, opts agentapi.RunOpts) (agentapi.RunResult, error) {
		calls++
		return fn(ctx, input, opts)
	}
	app.mu.Unlock()
	return &calls
}

// wxSendText 从 sendmessage 请求体提取文本（msg.item_list[0].text_item.text）。
func wxSendText(t *testing.T, body map[string]any) string {
	t.Helper()
	msg, ok := body["msg"].(map[string]any)
	if !ok {
		t.Fatalf("请求体缺少 msg 包裹: %v", body)
	}
	items, _ := msg["item_list"].([]any)
	if len(items) != 1 {
		t.Fatalf("item_list 应只有一项: %v", msg["item_list"])
	}
	item := items[0].(map[string]any)
	ti := item["text_item"].(map[string]any)
	text, _ := ti["text"].(string)
	return text
}

// TestWeixinBridgeAskSuspendFlow 端到端覆盖微信桥 × 管理者循环挂起-续跑语义：
// ask 挂起回显问题+编号选项 → 短输入经 managerRouter 原样透传（Run 内部按
// 渠道自动续跑，桥零特殊逻辑）→ 长输入同样原样透传（新跑判定也在 agentapi，
// 见 loop_test 的超时/长度门禁）。超时惰性过期不在此重复（agentapi 已覆盖）。
func TestWeixinBridgeAskSuspendFlow(t *testing.T) {
	app := wxStatusApp(t)
	app.mu.Lock()
	app.opts.Config = config.Default()
	app.mu.Unlock()

	var mu sync.Mutex
	var bodies []map[string]any
	notify := make(chan struct{}, 16)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ilink/bot/sendmessage" {
			var m map[string]any
			_ = json.NewDecoder(r.Body).Decode(&m)
			mu.Lock()
			bodies = append(bodies, m)
			mu.Unlock()
			notify <- struct{}{}
		}
		_, _ = w.Write([]byte(`{"code":0}`))
	}))
	t.Cleanup(srv.Close)

	calls, inputs := 0, []string(nil)
	// 桩内 calls/inputs 无锁：依赖 HandleInboundMsg 在调用方 goroutine 同步执行
	//（bridge.go 入站处理非异步），出站 bodies 因出站 worker 异步已单独加锁。
	injectWXRunner(app, func(_ context.Context, input string, opts agentapi.RunOpts) (agentapi.RunResult, error) {
		calls++
		inputs = append(inputs, input)
		if opts.Channel != "wechat" {
			t.Errorf("Channel = %q, 期望 wechat", opts.Channel)
		}
		switch calls {
		case 1: // ask 落地：挂起反问
			return agentapi.RunResult{
				Replies:   []string{"要发给哪个会话？\n1. 甲\n2. 乙"},
				Ask:       &agentapi.AskPayload{Question: "要发给哪个会话？", Options: []string{"甲", "乙"}, Mode: "single"},
				Suspended: true,
			}, nil
		case 2: // 短输入自动续跑：同渠道 Run 内部从挂起 msgs 续
			return agentapi.RunResult{Replies: []string{"已把任务发给甲。"}}, nil
		default: // 长输入清挂起新跑
			return agentapi.RunResult{Replies: []string{"新的结论。"}}, nil
		}
	})

	r := weixin.NewRuntime(newWXExecutor(app), "zh-CN")
	r.SetPersist(func(weixin.WeixinPersist) error { return nil })
	r.SetBaseURL(srv.URL)
	// routeable 判定要求 InputRouter 已装配（bridge.go：routerFn 为 nil 时
	// 整段路由跳过）：注入不消费的桩，让 managerRouter 始终是第一站。
	r.SetRouter(func(context.Context, string) (hubtools.RouteDecision, bool) {
		return hubtools.RouteDecision{}, false
	})
	r.SetManagerRouter(app.weixinManagerRouter())
	r.Configure("tok", "u1")
	defer r.Stop()
	app.mu.Lock()
	app.wx = r
	app.mu.Unlock()
	bridge := r.GetBridge()
	if bridge == nil {
		t.Fatal("Configure 后应有 bridge")
	}

	// 等到 sendmessage 出站条数达 n（deliver 异步）。
	waitSend := func(n int) {
		t.Helper()
		for {
			mu.Lock()
			n0 := len(bodies)
			mu.Unlock()
			if n0 >= n {
				return
			}
			select {
			case <-notify:
			case <-time.After(2 * time.Second):
				t.Fatalf("sendmessage 数量 %d < 期望 %d", n0, n)
			}
		}
	}

	// 1) ask 挂起：桥回显问题与编号选项文本（Replies 已是渲染后的待答文案）。
	bridge.HandleInbound("u1", "ct-1", "把任务分给甲")
	waitSend(1)
	// 2) 下一条短输入自动续：原样透传 managerRouter，桩返回结论即回显，
	//    证明续跑不需要桥侧任何挂起状态。
	bridge.HandleInbound("u1", "ct-2", "2")
	waitSend(2)
	// 3) 长输入清挂起新跑：同样原样透传，桩收到新开请求（RunOpts 无续跑标记）。
	longInput := "请把任务分给所有还没跑过回归测试的会话，然后把结果汇总发我"
	bridge.HandleInbound("u1", "ct-3", longInput)
	waitSend(3)

	mu.Lock()
	defer mu.Unlock()
	if calls != 3 {
		t.Fatalf("Run 调用次数 = %d, 期望 3 (inputs=%v)", calls, inputs)
	}
	if inputs[1] != "2" {
		t.Fatalf("短输入应原样透传 managerRouter: %q", inputs[1])
	}
	if inputs[2] != longInput {
		t.Fatalf("长输入应原样透传 managerRouter: %q", inputs[2])
	}
	if text := wxSendText(t, bodies[0]); !strings.Contains(text, "要发给哪个会话？") ||
		!strings.Contains(text, "1. 甲") || !strings.Contains(text, "2. 乙") {
		t.Fatalf("挂起反问应回显问题与编号选项: %q", text)
	}
	if text := wxSendText(t, bodies[1]); !strings.Contains(text, "已把任务发给甲。") {
		t.Fatalf("短输入续跑结论应回显: %q", text)
	}
	if text := wxSendText(t, bodies[2]); !strings.Contains(text, "新的结论。") {
		t.Fatalf("长输入新跑结论应回显: %q", text)
	}
}

// TestWeixinManagerRouter 覆盖微信管理者路由闭包：回显/挂起透传/降级/中途
// 进度推送。续轮衔接已改挂起-续跑语义（agentapi Run 内部按渠道+SuspendTTL
// 自动续跑，见 loop_test），desktop 不再维护续轮标记。bridge 侧挂钩（逃生门/
// 优先级/回显）由 weixin 包测试覆盖。
func TestWeixinManagerRouter(t *testing.T) {
	newApp := func(t *testing.T) *App {
		app := wxStatusApp(t)
		app.mu.Lock()
		app.opts.Config = config.Default()
		app.mu.Unlock()
		return app
	}

	t.Run("循环成功回显 Replies，挂起反问照常回显", func(t *testing.T) {
		app := newApp(t)
		calls := injectWXRunner(app, func(_ context.Context, _ string, opts agentapi.RunOpts) (agentapi.RunResult, error) {
			if opts.Channel != "wechat" {
				t.Errorf("Channel = %q, 期望 wechat", opts.Channel)
			}
			return agentapi.RunResult{
				Replies:   []string{"要发给哪个会话？\n1. 甲"},
				Suspended: true, TaskTitle: "帮我把任务分给甲",
			}, nil
		})
		out, handled := app.weixinManagerRouter()(context.Background(), "帮我把任务分给甲")
		if !handled {
			t.Fatal("循环成功应接管")
		}
		if len(out.Replies) != 1 || out.Replies[0] != "要发给哪个会话？\n1. 甲" {
			t.Fatalf("Replies 未透传: %+v", out)
		}
		if !out.Suspended || out.Attribution != "帮我把任务分给甲" {
			t.Fatalf("挂起反问应透传 Suspended/Attribution: %+v", out)
		}
		if *calls != 1 {
			t.Fatalf("Run 调用次数 = %d, 期望 1", *calls)
		}
	})

	t.Run("ErrLLMNotReady 回落并标记原因", func(t *testing.T) {
		app := newApp(t)
		injectWXRunner(app, func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
			return agentapi.RunResult{}, agentapi.ErrLLMNotReady
		})
		out, handled := app.weixinManagerRouter()(context.Background(), "随便看看")
		if handled {
			t.Fatal("ErrLLMNotReady 应回落 InputRouter")
		}
		if out.Replies != nil {
			t.Fatalf("回落应无 Replies: %+v", out)
		}
		if out.FailureKey != "err.router.llm_not_ready" {
			t.Fatalf("失败原因 key = %q, 期望 err.router.llm_not_ready", out.FailureKey)
		}
	})

	t.Run("其它错误回落并标记原因", func(t *testing.T) {
		app := newApp(t)
		injectWXRunner(app, func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
			return agentapi.RunResult{}, errors.New("err.workbuddy.chat_http|400")
		})
		out, handled := app.weixinManagerRouter()(context.Background(), "随便看看")
		if handled {
			t.Fatal("其它错误应回落 InputRouter")
		}
		if out.FailureKey != "err.router.loop_failed" {
			t.Fatalf("失败原因 key = %q, 期望 err.router.loop_failed", out.FailureKey)
		}
	})

	t.Run("总开关关闭不标记失败原因", func(t *testing.T) {
		app := newApp(t)
		off := false
		app.mu.Lock()
		app.opts.Config.AgentHub.Enabled = &off
		app.mu.Unlock()
		injectWXRunner(app, func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
			t.Fatal("总开关关闭不应调用管理者循环")
			return agentapi.RunResult{}, nil
		})
		out, handled := app.weixinManagerRouter()(context.Background(), "随便看看")
		if handled || out.FailureKey != "" {
			t.Fatalf("关闭态应是「未尝试」而非「失败」: handled=%v out=%+v", handled, out)
		}
	})

	t.Run("中途进度推送单轮一次", func(t *testing.T) {
		app := newApp(t)
		var pushes []int
		app.mu.Lock()
		app.wxNotify = func(step int) { pushes = append(pushes, step) }
		app.mu.Unlock()
		old := managerProgressInterval
		managerProgressInterval = 0 // 注入极短阈值：首个 Progress 即触发
		defer func() { managerProgressInterval = old }()
		injectWXRunner(app, func(_ context.Context, _ string, opts agentapi.RunOpts) (agentapi.RunResult, error) {
			if opts.Progress != nil {
				opts.Progress(agentapi.LoopProgress{Tool: "list_sessions", Round: 1})
				opts.Progress(agentapi.LoopProgress{Tool: "send", Round: 2})
			}
			return agentapi.RunResult{Replies: []string{"完成"}}, nil
		})
		mgr := app.weixinManagerRouter()
		mgr(context.Background(), "第一轮")
		if len(pushes) != 1 {
			t.Fatalf("单轮应最多推送一次, 实际 %d 次 (%v)", len(pushes), pushes)
		}
		if pushes[0] != 1 {
			t.Fatalf("推送轮次 = %d, 期望触发时刻的最新轮次 1", pushes[0])
		}
		// 下一轮：pushed 重置，仍只推一次。
		mgr(context.Background(), "第二轮")
		if len(pushes) != 2 {
			t.Fatalf("第二轮应再推一次, 累计 %d 次 (%v)", len(pushes), pushes)
		}
	})

	t.Run("总开关关闭不接管", func(t *testing.T) {
		app := newApp(t)
		off := false
		app.mu.Lock()
		app.opts.Config.AgentHub.Enabled = &off
		app.mu.Unlock()
		injectWXRunner(app, func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
			return agentapi.RunResult{Replies: []string{"不应到达"}}, nil
		})
		if _, handled := app.weixinManagerRouter()(context.Background(), "随便看看"); handled {
			t.Fatal("AgentHub 关闭时管理者路由不应接管")
		}
	})
}

// TestWeixinAskResumer 覆盖微信挂起反问显式续跑闭包：Resume 成功回显、
// 挂起在判定与续跑之间过期时回落 Run 新开循环、总开关关闭不接管。
func TestWeixinAskResumer(t *testing.T) {
	newApp := func(t *testing.T) *App {
		app := wxStatusApp(t)
		app.mu.Lock()
		app.opts.Config = config.Default()
		app.mu.Unlock()
		return app
	}

	t.Run("Resume 成功接管并透传归因", func(t *testing.T) {
		app := newApp(t)
		calls := injectWXResumeRunner(app, func(_ context.Context, input string, opts agentapi.RunOpts) (agentapi.RunResult, error) {
			if opts.Channel != "wechat" {
				t.Errorf("Channel = %q, 期望 wechat", opts.Channel)
			}
			if !strings.Contains(input, "[附件] image.jpg") {
				t.Errorf("合并文本应原样透传 Resume: %q", input)
			}
			return agentapi.RunResult{
				Replies: []string{"【问题1】交给哪个会话？"}, Suspended: true, TaskTitle: "分析 RPA 任务",
			}, nil
		})
		out, handled := app.weixinAskResumer()(context.Background(), "[附件] image.jpg 已保存至 x\n\n问题1给1")
		if !handled {
			t.Fatal("Resume 成功应接管")
		}
		if *calls != 1 {
			t.Fatalf("Resume 调用次数 = %d, 期望 1", *calls)
		}
		if !out.Suspended || out.Attribution != "分析 RPA 任务" {
			t.Fatalf("挂起归因未透传: %+v", out)
		}
		if len(out.Replies) != 1 || out.Replies[0] != "【问题1】交给哪个会话？" {
			t.Fatalf("Replies 未透传: %+v", out)
		}
	})

	t.Run("ErrNoSuspend 回落 Run 新开循环", func(t *testing.T) {
		app := newApp(t)
		resumeCalls := injectWXResumeRunner(app, func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
			return agentapi.RunResult{}, agentapi.ErrNoSuspend
		})
		runCalls := injectWXRunner(app, func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
			return agentapi.RunResult{Replies: []string{"已作为新任务处理。"}}, nil
		})
		out, handled := app.weixinAskResumer()(context.Background(), "问题1给1")
		if !handled {
			t.Fatal("回落 Run 成功应接管")
		}
		if *resumeCalls != 1 || *runCalls != 1 {
			t.Fatalf("调用次数 resume=%d run=%d, 期望 1/1", *resumeCalls, *runCalls)
		}
		if len(out.Replies) != 1 || out.Replies[0] != "已作为新任务处理。" {
			t.Fatalf("兜底 Run 结果未透传: %+v", out)
		}
	})

	t.Run("总开关关闭不接管", func(t *testing.T) {
		app := newApp(t)
		off := false
		app.mu.Lock()
		app.opts.Config.AgentHub.Enabled = &off
		app.mu.Unlock()
		injectWXResumeRunner(app, func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
			t.Fatal("AgentHub 关闭时不应调用 Resume")
			return agentapi.RunResult{}, nil
		})
		if _, handled := app.weixinAskResumer()(context.Background(), "问题1给1"); handled {
			t.Fatal("AgentHub 关闭时续跑路由不应接管")
		}
	})
}

// answerWXApp 构造带单个会话的微信 mgr 测试 App：会话「屏幕抓取」（D:/wq），
// hub store 可注入问句消息。
func answerWXApp(t *testing.T) (*App, string) {
	t.Helper()
	app := wxApp(t, nil)
	m := newChatManagerWith(func(string, ...any) {}, fakeChatBackend{}, nil, nil, nil, nil, nil)
	t.Cleanup(m.CloseAll)
	if _, err := m.Open("session:q1", chat.Info{
		Kind: chat.KindSession, SessionID: "q1", Workspace: "D:/wq", Title: "屏幕抓取", ToolID: "claude",
	}, chat.Spec{Path: "x"}, "q1"); err != nil {
		t.Fatalf("open: %v", err)
	}
	app.mu.Lock()
	app.opts.Chats = m
	app.opts.Config = config.Default()
	app.opts.Config.Language = "zh-CN"
	app.mu.Unlock()
	refs := newWXExecutor(app).ListSessions()
	if len(refs) != 1 {
		t.Fatalf("应有 1 个会话, got %d: %+v", len(refs), refs)
	}
	return app, refs[0].ChatID
}

// appendWXQuestion 向 hub store 追加一条普通 agent 消息（非 Notification），
// 使该会话最后一条 agent 消息命中 AnswerTarget 的问句判定。
func appendWXQuestion(t *testing.T, app *App, chatID, text string) {
	t.Helper()
	store := app.snapshot().HubStore
	if store == nil {
		t.Fatal("应装配 HubStore")
	}
	if err := store.Append(hub.Message{ChatID: chatID, Kind: "agent", Text: text}); err != nil {
		t.Fatalf("append question: %v", err)
	}
}

// TestWeixinManagerRouterAnswerShortcut 覆盖微信 mgr 闭包的「短回答直投」
// 捷径：无指向短输入 + 最近一条对话在提问 → 直投不经 LLM；挂起反问在场时
// 让位续跑（Run 自动消费短输入）。
func TestWeixinManagerRouterAnswerShortcut(t *testing.T) {
	t.Run("裸字母直投最近提问会话", func(t *testing.T) {
		app, chatID := answerWXApp(t)
		appendWXQuestion(t, app, chatID, "热键方案选哪个？")
		calls := injectWXRunner(app, func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
			return agentapi.RunResult{Replies: []string{"不应进循环"}}, nil
		})
		out, handled := app.weixinManagerRouter()(context.Background(), "A")
		if !handled {
			t.Fatal("捷径命中应接管")
		}
		if *calls != 0 {
			t.Fatalf("捷径不应进循环, calls=%d", *calls)
		}
		want := fmt.Sprintf(hub.CmdText("zh-CN", "shortcut_sent"), "A", "屏幕抓取")
		if len(out.Replies) != 1 || out.Replies[0] != want {
			t.Fatalf("回执 = %+v, want %q", out.Replies, want)
		}
		// 原文经既有发送链落盘（用户消息带目标会话）。
		store := app.snapshot().HubStore
		sent := false
		for _, m := range store.List() {
			if m.Kind == "user" && m.ChatID == chatID && m.Text == "A" {
				sent = true
			}
		}
		if !sent {
			t.Fatal("捷径应经 Send 投递用户原文（hub store 未见目标会话的用户消息）")
		}
	})

	t.Run("挂起反问在场让位续跑", func(t *testing.T) {
		app, chatID := answerWXApp(t)
		appendWXQuestion(t, app, chatID, "方案定了吗？")
		prev := hubSuspendProbe
		hubSuspendProbe = func(*App, string) bool { return true }
		defer func() { hubSuspendProbe = prev }()
		calls := injectWXRunner(app, func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
			return agentapi.RunResult{Replies: []string{"续跑结论"}}, nil
		})
		out, handled := app.weixinManagerRouter()(context.Background(), "A")
		if !handled {
			t.Fatal("挂起语境应走循环续跑")
		}
		if *calls != 1 || len(out.Replies) != 1 || out.Replies[0] != "续跑结论" {
			t.Fatalf("挂起语境应进循环: calls=%d out=%+v", *calls, out)
		}
	})

	t.Run("长输入走管理者循环", func(t *testing.T) {
		app, chatID := answerWXApp(t)
		appendWXQuestion(t, app, chatID, "方案定了吗？")
		calls := injectWXRunner(app, func(context.Context, string, agentapi.RunOpts) (agentapi.RunResult, error) {
			return agentapi.RunResult{Replies: []string{"循环结论"}}, nil
		})
		out, handled := app.weixinManagerRouter()(context.Background(), "这个方案看起来不错，就按 A 方案来吧")
		if !handled || *calls != 1 || len(out.Replies) != 1 || out.Replies[0] != "循环结论" {
			t.Fatalf("长输入应进循环: handled=%v calls=%d out=%+v", handled, *calls, out)
		}
	})
}

// WeixinSetSummary 落盘开关且不得清掉 token/wxid；Status 反映生效值。
func TestWeixinSetSummaryPersists(t *testing.T) {
	dir := t.TempDir()
	app := wxStatusApp(t)
	cfg := config.Default()
	cfg.Weixin = config.WeixinConfig{Enabled: true, Token: "tok", Wxid: "u1"}
	app.mu.Lock()
	app.opts.Config = cfg
	app.opts.Layout = config.Layout{
		Root:   dir,
		Config: filepath.Join(dir, "config.yaml"),
		Cache:  filepath.Join(dir, "cache"),
	}
	app.mu.Unlock()

	if err := app.WeixinSetSummary(false); err != nil {
		t.Fatalf("WeixinSetSummary: %v", err)
	}
	got := app.snapshot().Config.Weixin
	if got.SummaryOn() {
		t.Fatal("显式关闭未落盘")
	}
	if got.Token != "tok" || got.Wxid != "u1" || !got.Enabled {
		t.Fatalf("开关写入不应清凭据: %+v", got)
	}
	if st := app.WeixinStatus(); st.Summary {
		t.Fatal("WeixinStatus.Summary 应为 false")
	}

	// 缺省（nil）视为开启。
	app2 := wxStatusApp(t)
	if st := app2.WeixinStatus(); !st.Summary {
		t.Fatal("缺省应开启汇总")
	}
}

// 未配置模型平台时，摘要函数必须返回错误（由桥层回落确定性截断）。
func TestWeixinSummarizerNotReady(t *testing.T) {
	app := wxStatusApp(t)
	fn := app.weixinSummarizer()
	if fn == nil {
		t.Fatal("weixinSummarizer 应非 nil")
	}
	if _, err := fn(context.Background(), "长文", 100); err == nil {
		t.Fatal("未配置模型应返回错误")
	}
}

// 超长正文喂给模型前必须裁剪：头部 70% + 尾部 30%，中间省略。
func TestClipSummaryInput(t *testing.T) {
	short := "短文"
	if got := clipSummaryInput(short, 10); got != short {
		t.Fatalf("未超限不应改动: %q", got)
	}
	raw := strings.Repeat("甲", 100) + "结论" + strings.Repeat("乙", 100)
	got := clipSummaryInput(raw, 50)
	runes := []rune(got)
	if len(runes) != 50+3 { // 50 + "\n…\n"
		t.Fatalf("裁剪后长度 = %d, want %d", len(runes), 53)
	}
	if !strings.HasPrefix(got, strings.Repeat("甲", 35)) {
		t.Error("头部内容比例不符")
	}
	if !strings.HasSuffix(got, strings.Repeat("乙", 15)) {
		t.Error("尾部内容比例不符")
	}
}
