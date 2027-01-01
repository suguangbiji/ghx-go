package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	runtimelib "runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"ghx/internal/config"
	"ghx/internal/engine"
	"ghx/internal/hostsx"
	"ghx/internal/logx"
	"ghx/internal/resolver"
	"ghx/internal/store"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// App 绑定层
type App struct {
	ctx       context.Context
	eng       *engine.Engine
	mu        sync.Mutex
	usage     *store.Usage
	started   bool
	settings  engine.Settings
	lastConns int64
	lastUp    int64
	lastDown  int64
}

func NewApp() *App { return &App{} }

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	// 数据目录：exe 同目录 / 数据
	exe, _ := os.Executable()
	dir := filepath.Join(filepath.Dir(exe), "数据")
	store.SetDir(dir)
	logx.Init(store.Dir())

	// 读取设置
	a.settings = engine.DefaultSettings()
	store.LoadJSON("settings.json", &a.settings)
	a.settings.Normalize()
	a.eng = engine.New(a.settings)
	a.usage = store.LoadUsage()

	// 日志实时推送到前端
	logx.OnChange(func(e logx.Entry) {
		a.emit("log", e)
	})

	// 状态轮询推送
	go a.statusLoop()

	// 异常恢复：上次异常退出留下 hosts 块则还原
	if hostsx.HasBlock() && !a.eng.Running() {
		_ = hostsx.Restore()
		hostsx.FlushDNS()
		logx.Info("启动", "已清理上次异常退出残留的 hosts 接管")
	}

	// 开机自启加速
	if a.settings.StartOnLaunch {
		go func() {
			time.Sleep(800 * time.Millisecond)
			_ = a.Toggle()
		}()
	}
	logx.Info("启动", "%s %s 已就绪", config.AppName, config.AppVersion)
}

func (a *App) onDomReady(ctx context.Context) {
	// 透明窗口保持全透明背景（前端自绘圆角与柔和外阴影）
	wailsruntime.WindowSetBackgroundColour(ctx, 0, 0, 0, 0)
	// 去掉系统保留的边框与矩形投影，让圆角干净呈现
	stripSystemFrame()
}

func (a *App) beforeClose(ctx context.Context) bool {
	// 退出时按设置还原系统状态
	if a.eng != nil && a.eng.Running() && a.settings.RestoreOnExit {
		_ = a.eng.Stop()
	}
	a.persistUsage()
	return false
}

func (a *App) shutdown(ctx context.Context) {
	if a.eng != nil && a.eng.Running() {
		_ = a.eng.Stop()
	}
}

func (a *App) emit(name string, data any) {
	if a.ctx == nil {
		return
	}
	wailsruntime.EventsEmit(a.ctx, name, data)
}

// statusLoop 定时推送状态与统计
func (a *App) statusLoop() {
	t := time.NewTicker(1 * time.Second)
	defer t.Stop()
	for range t.C {
		if a.eng == nil {
			continue
		}
		st := a.eng.Status()
		a.emit("status", st)
		if st.Running {
			a.usage.AddUptime(1)
		}

		// 累计用量：统计增量
		if st.Conns >= a.lastConns {
			conns := st.Conns - a.lastConns
			up := st.BytesUp - a.lastUp
			down := st.BytesDown - a.lastDown
			if conns > 0 || up > 0 || down > 0 {
				a.usage.Add(conns, up, down)
				a.lastConns, a.lastUp, a.lastDown = st.Conns, st.BytesUp, st.BytesDown
				_ = store.SaveJSON("usage.json", a.usage)
			}
		}
	}
}

func (a *App) persistUsage() {
	if a.usage == nil {
		return
	}
	_ = store.SaveJSON("usage.json", a.usage)
}

// ============ 前端绑定方法 ============

// GetMeta 软件元信息（关于页）
func (a *App) GetMeta() map[string]string {
	return map[string]string{
		"appName":        config.AppName,
		"version":        config.AppVersion,
		"edition":        config.AppEdition,
		"upstreamRepo":   config.UpstreamRepo,
		"upstreamName":   config.UpstreamName,
		"upstreamAuthor": config.UpstreamAuthor,
		"license":        config.License,
		"dataDir":        store.Dir(),
		"goVersion":      runtimelib.Version(),
		"os":             runtimelib.GOOS + "/" + runtimelib.GOARCH,
	}
}

// Status 当前状态
func (a *App) Status() engine.Status {
	if a.eng == nil {
		return engine.Status{}
	}
	return a.eng.Status()
}

// GetSettings 读取设置
func (a *App) GetSettings() engine.Settings {
	if a.eng == nil {
		return engine.DefaultSettings()
	}
	return a.eng.Settings()
}

// SaveSettings 保存设置（即时生效，部分项需重启加速）
func (a *App) SaveSettings(s engine.Settings) map[string]any {
	s.Normalize()
	a.settings = s
	_ = store.SaveJSON("settings.json", s)
	if a.eng != nil {
		a.eng.ApplySettings(s)
	}
	// 开机自启
	_ = hostsx.SetAutostart(s.Autostart)
	return map[string]any{"ok": true, "message": "设置已保存"}
}

// Toggle 一键启动/停止加速
func (a *App) Toggle() bool {
	if a.eng == nil {
		return false
	}
	if a.eng.Running() {
		_ = a.eng.Stop()
		logx.Info("引擎", "已停止加速")
		return false
	}
	err := a.eng.Start()
	if err != nil {
		logx.Error("引擎", "启动失败：%v", err)
		a.emit("error", err.Error())
		return false
	}
	logx.Info("引擎", "加速已启动")
	return true
}

// Start / Stop 显式控制
func (a *App) Start() map[string]any {
	if a.eng == nil {
		return map[string]any{"ok": false, "message": "引擎未就绪"}
	}
	if a.eng.Running() {
		return map[string]any{"ok": true, "message": "已在运行"}
	}
	err := a.eng.Start()
	if err != nil {
		return map[string]any{"ok": false, "message": err.Error()}
	}
	return map[string]any{"ok": true, "message": "已启动"}
}

func (a *App) Stop() map[string]any {
	if a.eng == nil {
		return map[string]any{"ok": false, "message": "引擎未就绪"}
	}
	_ = a.eng.Stop()
	return map[string]any{"ok": true, "message": "已停止"}
}

// SwitchLine 手动切换线路（把每个域名当前首选地址挪后，并后台重新测速）
func (a *App) SwitchLine() map[string]any {
	if a.eng == nil {
		return map[string]any{"ok": false, "message": "引擎未就绪"}
	}
	if !a.eng.Running() {
		return map[string]any{"ok": false, "message": "还没启动加速"}
	}
	n := a.eng.SwitchLine()
	return map[string]any{"ok": true, "switched": n, "message": fmt.Sprintf("已切换 %d 个域名的线路，正在重新测速", n)}
}

// Rows 候选线路表
func (a *App) Rows() []resolver.Row {
	if a.eng == nil {
		return nil
	}
	return a.eng.Rows()
}

// Logs 最近日志
func (a *App) Logs(limit int) []logx.Entry {
	if limit <= 0 {
		limit = 120
	}
	return logx.Snapshot(limit)
}

// Usage 累计用量
func (a *App) Usage() map[string]any {
	conns, up, down := a.usage.Total()
	return map[string]any{"conns": conns, "bytesUp": up, "bytesDown": down, "uptimeSec": a.usage.TotalUptime()}
}

// IsElevated 是否管理员
func (a *App) IsElevated() bool { return hostsx.IsElevated() }

// RestartAsAdmin 提权重启
func (a *App) RestartAsAdmin() {
	_ = hostsx.RunAsAdmin("")
	a.Quit()
}

// Quit 退出程序
func (a *App) Quit() {
	if a.eng != nil && a.eng.Running() && a.settings.RestoreOnExit {
		_ = a.eng.Stop()
	}
	a.persistUsage()
	wailsruntime.Quit(a.ctx)
}

// OpenDataDir 打开数据目录
func (a *App) OpenDataDir() { hostsx.OpenPath(store.Dir()) }

// OpenURL 用系统浏览器打开链接
func (a *App) OpenURL(url string) {
	hostsx.OpenPath(url)
}

// CopyText 复制文本到系统剪贴板（走宿主，避免非安全上下文限制）
func (a *App) CopyText(text string) {
	wailsruntime.ClipboardSetText(a.ctx, text)
}

// HostsBlocked 是否存在残留接管
func (a *App) HostsBlocked() bool { return hostsx.HasBlock() }

// FlushDNS 清理 DNS 缓存
func (a *App) FlushDNS() { hostsx.FlushDNS() }

// FormatBytes 前端展示用的字节格式化（Go 侧统一口径）
func (a *App) FormatBytes(n int64) string {
	if n <= 0 {
		return "0 B"
	}
	units := []string{"B", "KB", "MB", "GB", "TB"}
	f := float64(n)
	i := 0
	for f >= 1024 && i < len(units)-1 {
		f /= 1024
		i++
	}
	return fmt.Sprintf("%.1f %s", f, units[i])
}

// DebugInfo 诊断信息
func (a *App) DebugInfo() string {
	var b strings.Builder
	b.WriteString("软件: " + config.AppName + " " + config.AppVersion + " (" + config.AppEdition + ")\n")
	b.WriteString("上游: " + config.UpstreamRepo + "\n")
	b.WriteString("系统: " + runtimelib.GOOS + "/" + runtimelib.GOARCH + ", " + runtimelib.Version() + "\n")
	b.WriteString("数据: " + store.Dir() + "\n")
	b.WriteString("管理员: " + strconv.FormatBool(hostsx.IsElevated()) + "\n")
	b.WriteString("hosts可写: " + strconv.FormatBool(hostsx.CanWriteHosts()) + "\n")
	if a.eng != nil {
		b.WriteString("运行中: " + strconv.FormatBool(a.eng.Running()) + "\n")
	}
	return b.String()
}
