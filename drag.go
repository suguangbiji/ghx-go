package main

import (
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	wmNCLButtonDown = 0x00A1
	htCaption       = 0x0002

	wsCaption    = 0x00C00000
	wsThickFrame = 0x00040000
	wsBorder     = 0x00800000

	swpFrameChanged = 0x0020
	swpNoActivate   = 0x0010
	swpNoZOrder     = 0x0004
	swpNoSize       = 0x0001
	swpNoMove       = 0x0002

	// GWL_STYLE = -16；写成 64 位位模式（低 32 位即 -16），避免常量溢出
	gwlStyle = ^uintptr(15)

	dwmwaNCRenderingPolicy = 2
	dwmncrpDisabled        = 1
	dwmwaCornerPreference  = 33
	dwmwcpRound            = 2
)

var (
	user32            = windows.NewLazySystemDLL("user32.dll")
	dwmapi            = windows.NewLazySystemDLL("dwmapi.dll")
	procEnumWindows   = user32.NewProc("EnumWindows")
	procIsVisible     = user32.NewProc("IsWindowVisible")
	procGetPID        = user32.NewProc("GetWindowThreadProcessId")
	procGetWindowRect = user32.NewProc("GetWindowRect")
	procGetWindowLong = user32.NewProc("GetWindowLongW")
	procSetWindowLong = user32.NewProc("SetWindowLongW")
	procSetWindowPos  = user32.NewProc("SetWindowPos")
	procReleaseCap    = user32.NewProc("ReleaseCapture")
	procPostMessage   = user32.NewProc("PostMessageW")
	procDwmSetAttr    = dwmapi.NewProc("DwmSetWindowAttribute")
	procDwmExtendFrame = dwmapi.NewProc("DwmExtendFrameIntoClientArea")
	procSetWinComp    = user32.NewProc("SetWindowCompositionAttribute")
)

type winRect struct{ Left, Top, Right, Bottom int32 }

// ACCENT_POLICY：与 Wails Win10 透明路径使用的同一未文档化接口
type accentPolicy struct {
	state         uint32
	flags         uint32
	gradientColor uint32
	animationID   uint32
}

type compAttribData struct {
	attrib uint32
	pvData unsafe.Pointer
	cbData uintptr
}

const (
	wcaAccentPolicy = 0x13 // WCA_ACCENT_POLICY
	accentDisabled  = 0    // ACCENT_DISABLED
)

// findMainHWND 枚举本进程可见窗口，取面积最大的作为主窗口
func findMainHWND() uintptr {
	pid := windows.GetCurrentProcessId()
	var best uintptr
	var bestArea uintptr
	cb := syscall.NewCallback(func(h, _ uintptr) uintptr {
		if v, _, _ := procIsVisible.Call(h); v == 0 {
			return 1
		}
		var p uint32
		procGetPID.Call(h, uintptr(unsafe.Pointer(&p)))
		if p != pid {
			return 1
		}
		var r winRect
		if ret, _, _ := procGetWindowRect.Call(h, uintptr(unsafe.Pointer(&r))); ret == 0 {
			return 1
		}
		area := uintptr(r.Right-r.Left) * uintptr(r.Bottom-r.Top)
		if area > bestArea {
			bestArea = area
			best = h
		}
		return 1
	})
	procEnumWindows.Call(cb, 0)
	return best
}

// stripSystemFrame 去掉系统保留的边框、投影与磨砂雾底，让圆角窗口干净呈现。
// 各步失败都静默忽略（Win10 上圆角属性会返回错误，无影响）。
func stripSystemFrame() {
	h := findMainHWND()
	if h == 0 {
		return
	}
	st, _, _ := procGetWindowLong.Call(h, gwlStyle)
	_, _, _ = procSetWindowLong.Call(h, gwlStyle, st&^uintptr(wsCaption|wsThickFrame|wsBorder))
	_, _, _ = procSetWindowPos.Call(h, 0, 0, 0, 0, 0,
		uintptr(swpFrameChanged|swpNoActivate|swpNoZOrder|swpNoSize|swpNoMove))
	// 关闭 DWM 非客户区渲染（去掉系统矩形投影与边框线）
	v := uint32(dwmncrpDisabled)
	_, _, _ = procDwmSetAttr.Call(h, dwmwaNCRenderingPolicy, uintptr(unsafe.Pointer(&v)), 4)
	// Win11 上声明系统级圆角；Win10 返回错误，忽略即可
	c := uint32(dwmwcpRound)
	_, _, _ = procDwmSetAttr.Call(h, dwmwaCornerPreference, uintptr(unsafe.Pointer(&c)), 4)
	// 关掉 Wails Win10 透明路径开的 ACCENT_ENABLE_BLURBEHIND 磨砂雾底——
	// 它画在整个窗口矩形上，就是圆角外那圈半透明“透明框”的来源。
	// WS_EX_NOREDIRECTIONBITMAP 不受影响，WebView2 透明内容照常直接合成。
	p := accentPolicy{state: accentDisabled}
	d := compAttribData{attrib: wcaAccentPolicy, pvData: unsafe.Pointer(&p), cbData: unsafe.Sizeof(p)}
	_, _, _ = procSetWinComp.Call(h, uintptr(unsafe.Pointer(&d)))
	// 把 DWM 框架延伸归零（margins 全 0），覆盖 Wails 无边框装饰在窗口激活时
	// 设置的 1px 延伸 + Aero 投影，确保圆角外不再有任何系统层附加物。
	var zeroMargins = [4]int32{0, 0, 0, 0}
	_, _, _ = procDwmExtendFrame.Call(h, uintptr(unsafe.Pointer(&zeroMargins)))
}

// DragWindow 供前端标题栏 mousedown 调用：把窗口交给系统进入标准拖动。
// 与 Wails 内部 startDrag 的做法一致：ReleaseCapture 后投递 WM_NCLBUTTONDOWN/HTCAPTION。
func (a *App) DragWindow() {
	h := windows.GetForegroundWindow()
	if h == 0 {
		return
	}
	procReleaseCap.Call()
	procPostMessage.Call(uintptr(h), wmNCLButtonDown, htCaption, 0)
}
