# 在 Windows 10 上实现无边框圆角窗口（Wails v2 实测）

> 本文记录本项目界面（**无边框 + 全透明 + 圆角 + 自绘阴影**）的实现方式与踩坑过程。
> 实测环境：Windows 10 19045、Wails v2.17.1、WebView2 156。Go 与前端代码见 `main.go` / `drag.go` / `frontend/dist/style.css`。

---

## 结论先行

**Windows 10 没有系统级窗口圆角**（那是 Windows 11 才有的 DWM 能力）。所以在 Win10 上，圆角窗口一律是**应用自己模拟**的：

```
窗口整体设透明  →  前端画一张白色圆角卡片  →  圆角外侧自然透出桌面
```

难点不在"画圆角"（CSS 一行 `border-radius`），而在**把 Windows 叠在窗口上的四层系统装饰逐一剥掉**，否则圆角外面会多出一圈看得见的"框"。

---

## 四层系统装饰（按发现顺序）

| # | 装饰 | 现象 | 在什么背景下最明显 |
| --- | --- | --- | --- |
| 1 | **窗口边框样式** `WS_CAPTION / WS_THICKFRAME / WS_BORDER` | 窗口四周有一圈系统边框线 | 任何背景 |
| 2 | **DWM 非客户区渲染**（投影 + 边框延伸） | 圆角外有一圈矩形投影，与圆角形状对不上 | 浅色背景 |
| 3 | **Accent 磨砂雾底** `ACCENT_ENABLE_BLURBEHIND` | 圆角外一圈发白、糊状的半透明区域 | 浅色/彩色背景 |
| 4 | **Wails 无边框窗口装饰** `framelessWithDecorations` | 窗口每次激活时附加系统 Aero 投影 | 白背景下有明显深色外框 |

第 4 项最容易漏：它是 Wails 在 `frameless: true` 时**默认开启**的，而且会在窗口每次被激活时重新应用，只关前三个是不够的。

---

## 实现

### 1. Wails 窗口配置（`main.go`）

```go
wails.Run(&options.App{
    Frameless:        true,
    BackgroundColour: &options.RGBA{R: 0, G: 0, B: 0, A: 0}, // 全透明底
    Windows: &windows.Options{
        WebviewIsTransparent: true,
        WindowIsTranslucent:  true,
        BackdropType:         windows.None,
        // 关键：关掉无边框窗口默认装饰，否则 DWM 框架会被延伸 1px 进客户区
        // 并附加系统 Aero 投影，形成深色外框。
        DisableFramelessWindowDecorations: true,
    },
})
```

> `BackdropType` 建议用 `None`。用 `Mica` 在 Win10 上可能导致窗口创建成功但**不可见**。

### 2. 剥掉系统装饰（`drag.go`）

窗口创建后（`OnDomReady`）执行一次，全部失败静默忽略：

```go
func stripSystemFrame() {
    h := findMainHWND()
    if h == 0 { return }

    // ① 去掉边框样式位
    st, _, _ := procGetWindowLong.Call(h, gwlStyle)
    _, _, _ = procSetWindowLong.Call(h, gwlStyle, st & ^uintptr(wsCaption|wsThickFrame|wsBorder))
    _, _, _ = procSetWindowPos.Call(h, 0, 0, 0, 0, 0, uintptr(swpFrameChanged|swpNoActivate|swpNoZOrder|swpNoSize|swpNoMove))

    // ② 关闭 DWM 非客户区渲染（投影/边框线），DWMWA_NCRENDERING_POLICY = 2
    off := uint32(1)
    _, _, _ = procDwmSetAttr.Call(h, 2, uintptr(unsafe.Pointer(&off)), 4)

    // ③ 关掉磨砂雾底，ACCENT_POLICY{ state: ACCENT_DISABLED }
    p := accentPolicy{state: accentDisabled}
    d := compAttribData{attrib: wcaAccentPolicy, pvData: unsafe.Pointer(&p), cbData: unsafe.Sizeof(p)}
    _, _, _ = procSetWinComp.Call(h, uintptr(unsafe.Pointer(&d)))

    // ④ 把 DWM 框架延伸归零，覆盖 Wails 无边框装饰在激活时设置的 1px 延伸
    var zero = [4]int32{0, 0, 0, 0}
    _, _, _ = procDwmExtendFrame.Call(h, uintptr(unsafe.Pointer(&zero)))

    // Win11 才有：显式声明圆角偏好（Win10 返回错误，忽略）
    pref := uint32(2) // DWMWCP_ROUND
    _, _, _ = procDwmSetAttr.Call(h, 33, uintptr(unsafe.Pointer(&pref)), 4)
}
```

**找窗口句柄**：用 `GetCurrentProcessId` + `EnumWindows` 找属于本进程、可见、有标题、面积最大的窗口，比 `GetForegroundWindow` 可靠。

**常量注意**：`GWL_STYLE = -16` 不能直接写成 `-16` 传给 `uintptr`（64 位下常量溢出），应写 `^uintptr(15)`。

### 3. 前端样式（`style.css`）

两条硬规则：

```css
/* ① 透明边距必须大于阴影扩散范围，否则阴影被窗口边缘裁掉，形成截断线 */
body { background: transparent; padding: 12px; }

/* ② 圆角 + 窄而淡的阴影（模仿 Win11 原生窗口），不要用大范围浓阴影 */
.shell {
    background: #fff;
    border-radius: 16px;
    box-shadow: 0 0 1px rgba(0,0,0,.16), 0 3px 10px rgba(0,0,0,.12);
}
```

阴影"浓、扩散大"在浅色背景下会被看成"多套了一层框"，因此宁可窄一点。

### 4. 无边框窗口的拖动（`drag.go` + 前端）

Wails 自带的拖动靠 CSS 属性 `--wails-draggable: drag`，但在透明窗口下不一定稳定。这里额外加了一条 Go 侧兜底，和 Wails 内部实现一致：

```go
// ReleaseCapture + 投递 WM_NCLBUTTONDOWN / HTCAPTION，把拖动交给系统
func (a *App) DragWindow() {
    h := windows.GetForegroundWindow()
    if h == 0 { return }
    _, _, _ = procReleaseCapture.Call()
    _, _, _ = procPostMessage.Call(h, wmNCLButtonDown, htCaption, 0)
}
```

前端：

```js
titlebar.addEventListener('mousedown', (e) => {
    if (e.button !== 0) return;
    if (e.target.closest('.titlebar-right')) return; // 按钮区不拖动
    be.DragWindow();
});
```

因为去掉了 `WS_THICKFRAME`，窗口边缘的"拖拽缩放"会失效，因此窗口用固定尺寸（1060×720）。

---

## 验证方法

**截图靠不住**：屏幕合成后的截图经常**看不出**系统附加的雾底/投影，但人眼能看见。建议用像素比对：

```python
# 取窗口紧贴外圈 4px 的像素均值，与远处桌面像素均值对比
# 差值很小（实测 < 5/255）说明没有系统附加层
```

并且**必须在浅色背景上验证**——深色背景下这些附加层是隐形的。

---

## 踩过的其它坑

- **`go build` 直接编译会弹 "Wails applications will not build without the correct build tags"**：必须用 `wails build`（或加 `-tags desktop,production`）。
- **`BackdropType: Mica` 导致窗口创建成功但不可见**（Win10）：改用 `None`。
- **相对路径启动 GUI 会立即退出**：用绝对路径 + 正确的 `-WorkingDirectory`。
- **exe 被占用导致 build 失败**：先结束进程再打包。
- **改了前端界面不更新**：WebView2 会缓存 JS/CSS，给引用加 `?v=` 版本参数。
- **模拟鼠标测拖动不可靠**：`mouse_event` 在 WebView2 里无法产生可信的 `mousedown`（`e.detail`/`e.buttons` 不对），拖动要用真实鼠标验证。