# GHX 加速助手（Go 重写版）

> 用 Go + Wails 重写的 GitHub 访问加速工具，船新设计的圆角界面。
> 在本机为 GitHub 挑选最快线路并接管转发，改善打开页面、克隆仓库、下载文件时的体验。

![Go](https://img.shields.io/badge/Go-1.26+-00ADD8?logo=go&logoColor=white)
![Wails](https://img.shields.io/badge/Wails-v2.17-DF0000?logo=wails&logoColor=white)
![Platform](https://img.shields.io/badge/Platform-Windows%2010%2F11-0078D6?logo=windows&logoColor=white)
![License](https://img.shields.io/badge/License-MIT-green)

![界面预览](docs/screenshot.png)

---

<!-- 合作推广：千问办公 PC 端 -->
<div align="center">

<a href="https://qwenwork.cn/download?utm_source=funianqi&amp;utm_content=banner34" target="_blank" rel="noopener">
  <img src="docs/qwenwork-banner.png" alt="千问办公 PC 端 — 阿里千问 × 钉钉生态，一句话做文档 / 表格 / PPT，免费下载" width="880">
</a>

</div>

---

<div align="center">

## ⚡ 本项目由「讯飞 Loomy AI 办公」辅助开发

从架构设计、Go 代码编写，到界面美化与调试，全程由 **讯飞 Loomy AI** 协作完成。

> 🎁 现在体验，**每日赠送价值 19 元的 5000 积分**

[**🚀 点此体验讯飞 Loomy AI / 领取积分**](https://loomy.cgref.cn/s/59ngj5xnr2)

</div>

---

## ⚠️ 关于本项目（请先看这里）

本项目是开源项目 [**zsh-cn/ghx**](https://github.com/zsh-cn/ghx) 的**修改与美化版本**，不是官方版本，与原作者无从属关系。

| | 说明 |
| --- | --- |
| 原项目 | [https://github.com/zsh-cn/ghx](https://github.com/zsh-cn/ghx)（作者：臻世好 / zsh-cn，MIT 协议） |
| 原实现 | Python + tkinter，约 9600 行 |
| 本版本 | **用 Go 完整重写核心引擎**，界面全新设计，圆角浮窗 |
| 协议 | MIT（保留原作者版权声明，见 [LICENSE](LICENSE)） |

**核心加速思路（hosts 接管 + 本机中转 + 多线路优选）来自原作者**，本仓库的工作是做语言重写、工程重构与界面美化。如果你只想用原版，请直接去原项目。

### 相对原版改了什么

- **语言**：Python/tkinter → Go + Wails（WebView2），单文件 exe，约 12 MB，无需安装 Python
- **证书方案**：原版用「本地根证书解密转发」，需要手动安装证书、浏览器偶发警告；本版改用 **TLS 直通**（只读取 SNI 域名，整条加密连接原样转发给最快线路），**不需要安装任何证书**
- **选线算法**：原版主要看 TCP 连通性；本版升级为 **TLS 握手 + 真实 HTTP 响应**双重验证，能过滤掉「TCP 通但返回 403」的假节点
- **启动体验**：启动即自动加速；后台并发预热核心域名，首个网页请求不再被测速拖慢
- **界面**：无边框圆角浮窗、自绘标题栏、实时数据面板、可选线路表、日志页
- **透明圆角在 Windows 10 的完整实现**记录在 [docs/rounded-window-win10.md](docs/rounded-window-win10.md)

---

## 功能

- **一键加速**：启动软件即自动开始，无需手动操作
- **三种接管模式**
  - `hosts 接管`（推荐）：把 GitHub 域名指向本机，浏览器 / git / 命令行工具无需任何配置
  - `系统代理`：写入系统代理设置，退出时还原
  - `正向代理`：只监听本地端口，供容器、脚本按需使用
- **智能选线**：DoH 解析（避开 DNS 污染）+ 并发测速 + 真实性验证，自动排除不通和假节点
- **自动容错**：图形界面正常、单个 IP 抖动时自动换线；连接失败有重试
- **全自动还原**：退出或停止时按启动前的快照还原 hosts / 系统代理；异常退出后下次启动会自动清理残留
- **不污染系统**：所有数据（设置、日志、证书）都在 exe 同目录的 `数据` 文件夹，不写注册表和用户目录
- **本地保留 30 天**：使用记录只保留最近一个月

## 工作原理

```
浏览器 / git / curl
        │  请求 github.com
        ▼
   hosts 指向 127.0.0.1
        │
        ▼
   本机监听 443（读 SNI 拿到真实域名）
        │
        ▼
   按域名挑选的最快 IP  →  转发整条连接
```

要点：

1. **不改动你的 DNS 服务器**，只在 hosts 里加一段带标记的记录（退出时自动删除）
2. **不解密流量**，只把连接转给最优线路，速度快、无证书警告
3. **只处理 GitHub 相关域名**，其它网站完全不受影响
4. 冲突的 hosts 记录会被自动注释停用，还原时恢复

## 使用方法

1. 从 [Releases](https://github.com/suguangbiji/ghx-go/releases) 下载最新的安装包（`GHX-Accelerator-vX.X.X-x64.exe`）
2. 双击运行，**在 UAC 弹窗点「是」**（接管 hosts 需要管理员权限）
3. 界面显示「加速中」即生效，打开 GitHub 即可
4. 退出软件会自动还原系统设置

> 首次运行需要 **WebView2 运行时**。Windows 11 和大部分 Windows 10 已自带；缺失时程序会提示，从 [微软官网](https://developer.microsoft.com/microsoft-edge/webview2/) 安装即可。
>
> 在「设置」页可以切换模式、调整 DNS、设置开机自启、选择是否退出时还原。

## 从源码构建

需要 Go 1.26+ 和 [Wails CLI](https://wails.io/docs/gettingstarted/installation)。

```bash
# 1. 安装 wails CLI
go install github.com/wailsapp/wails/v2/cmd/wails@latest

# 2. 克隆并构建
git clone https://github.com/suguangbiji/ghx-go.git
cd ghx-go
wails build

# 产物在 build/bin/
```

开发调试（前端热更新）：

```bash
wails dev
```

> 前端是纯 HTML/CSS/JS，没有构建步骤，直接改 `frontend/dist/` 下的文件即可。
> 改完前端记得重新 `wails build`，或给样式/脚本引用加 `?v=` 版本参数破除 WebView2 缓存。

## 目录结构

```
.
├── main.go                  # 程序入口、窗口配置
├── app.go                   # 前端绑定层（启动/停止/设置/状态推送）
├── drag.go                  # 无边框窗口拖动 + 系统装饰剥离
├── internal/
│   ├── config/              # 域名清单、内置候选 IP、端口常量
│   ├── dnsx/                # DoH / UDP DNS 解析（带缓存）
│   ├── resolver/            # 多线路测速优选与健康管理
│   ├── engine/              # 三种模式的启动、监听、转发、还原
│   ├── hostsx/              # hosts 读写、冲突处理、系统代理
│   ├── store/               # 设置与用量持久化（30 天）
│   └── logx/                # 日志
├── frontend/dist/           # 界面（html / css / js）
├── build/                   # Wails 打包资源（图标、manifest）
└── docs/                    # 截图与实现笔记
```

## 常见问题

**Q：为什么没有提示安装证书？**
本版是 TLS 直通方案，不解密流量，所以不需要证书。这是正常的，也是比原版更省事的地方。

**Q：点了加速没反应 / 提示需要管理员**
接管 hosts 必须提权。请关闭后右键「以管理员身份运行」，或在 UAC 弹窗点「是」。

**Q：443 端口被占用**
有其它程序占了 443（常见于已装其他加速器、IIS、开发服务器）。关掉它，或在设置里切到「系统代理」模式。

**Q：某些域名还是很慢**
`raw.githubusercontent.com` 等走国际 CDN，速度取决于你的网络出口。可以在「设置」里更换 DNS 源，或把线路模式换成「系统代理」试试。

**Q：会影响其它网站吗？**
不会。只接管 GitHub 相关域名，并且退出/停止时自动还原。

**Q：会被杀毒软件报毒吗？**
程序需要修改 hosts 并监听端口，部分杀软会提示。源码完全公开，可自行审阅或自行构建。

## 免责声明

- 本软件**完全在本机工作**，不借助任何第三方加速服务、镜像站或公共转发，不把流量交给他人。
- 除域名解析与 GitHub 自身外，不与任何第三方通信；不统计、不上报任何使用数据。
- 请遵守所在地区的法律法规与 GitHub 服务条款，自行承担使用风险。
- 本项目按 MIT 协议「按原样」提供，不附带任何担保。

## 许可证与致谢

- 本项目基于 [zsh-cn/ghx](https://github.com/zsh-cn/ghx) 的思路与默认域名清单重写，感谢原作者 **臻世好** 的开源工作。
- 采用 [MIT License](LICENSE)，保留原作者版权声明。
- 界面图标由本项目设计。
- 本项目的重写与美化由 [讯飞 Loomy AI 办公](https://loomy.cgref.cn/s/59ngj5xnr2) 辅助完成（[领取每日 5000 积分](https://loomy.cgref.cn/s/59ngj5xnr2)）。