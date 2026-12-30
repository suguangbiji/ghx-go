package hostsx

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"ghx/internal/config"
	"ghx/internal/logx"
)

const (
	beginMark = "# >>> GHX 加速助手 begin >>>"
	endMark   = "# <<< GHX 加速助手 end <<<"
)

// HostsPath 系统 hosts 路径
func HostsPath() string {
	root := os.Getenv("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	return filepath.Join(root, "System32", "drivers", "etc", "hosts")
}

// IsElevated 是否以管理员身份运行
func IsElevated() bool {
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &token); err != nil {
		return false
	}
	defer token.Close()
	type elevation struct {
		TokenIsElevated uint32
	}
	var elev elevation
	var outLen uint32
	if err := windows.GetTokenInformation(token, windows.TokenElevation, (*byte)(unsafe.Pointer(&elev)), uint32(unsafe.Sizeof(elev)), &outLen); err != nil {
		return false
	}
	return elev.TokenIsElevated != 0
}

// CanWriteHosts 当前是否有写 hosts 的权限
func CanWriteHosts() bool {
	f, err := os.OpenFile(HostsPath(), os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return false
	}
	_ = f.Close()
	return true
}

func readHosts() (string, error) {
	raw, err := os.ReadFile(HostsPath())
	if err != nil {
		return "", err
	}
	s := string(raw)
	if strings.HasPrefix(s, "\ufeff") {
		s = strings.TrimPrefix(s, "\ufeff")
	}
	return s, nil
}

// HasBlock 是否已存在接管块
func HasBlock() bool {
	s, err := readHosts()
	if err != nil {
		return false
	}
	return strings.Contains(s, beginMark)
}

// Apply 把加速域名写进 hosts，并注释掉冲突记录
func Apply(domains []string) error {
	s, err := readHosts()
	if err != nil {
		return errors.New("读不到 hosts：没有管理员权限？")
	}
	nl := "\r\n"
	if !strings.Contains(s, "\r\n") {
		nl = "\n"
	}
	clean, _ := stripBlock(s, nl)
	// 只在 GHX 块之外的原文里注释冲突行（块内的 127.0.0.1 行不能动）
	clean = commentConflict(clean, domains)

	var b strings.Builder
	b.WriteString(clean)
	if !strings.HasSuffix(clean, nl) {
		b.WriteString(nl)
	}
	b.WriteString(beginMark + nl)
	b.WriteString("# 本段由 GHX 加速助手维护，退出软件时会自动清理，请勿手工删除标记行" + nl)
	for _, d := range domains {
		// 只写 IPv4 回环（原版同款）：写 ::1 会让浏览器先试 IPv6 失败再回落，拖慢打开。
		// Fastly 共享证书的那批域名用 127.0.0.2，和 github.com 的 127.0.0.1 隔开，
		// 避免浏览器做 HTTP/2 连接合并（会撞上 "Fastly error: unknown domain"）。
		b.WriteString(config.LoopbackFor(d) + " " + d + nl)
	}
	b.WriteString(endMark + nl)

	return writeHosts(b.String())
}

// Restore 去掉接管块，恢复 hosts 原样
func Restore() error {
	s, err := readHosts()
	if err != nil {
		return err
	}
	nl := "\r\n"
	if !strings.Contains(s, "\r\n") {
		nl = "\n"
	}
	clean, found := stripBlock(s, nl)
	if !found {
		return nil
	}
	clean = uncommentConflict(clean)
	return writeHosts(clean)
}

func stripBlock(text, nl string) (string, bool) {
	lines := strings.Split(text, nl)
	out := make([]string, 0, len(lines))
	inside := false
	found := false
	for _, line := range lines {
		trim := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trim, "# >>> GHX"):
			inside = true
			found = true
			continue
		case strings.HasPrefix(trim, "# <<< GHX"):
			inside = false
			continue
		}
		if inside {
			continue
		}
		out = append(out, line)
	}
	return strings.Join(out, nl), found
}

const conflictPrefix = "# ghx-旧记录: "

func commentConflict(text string, domains []string) string {
	set := map[string]bool{}
	for _, d := range domains {
		set[strings.ToLower(d)] = true
	}
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		trim := strings.TrimSpace(line)
		if trim == "" || strings.HasPrefix(trim, "#") || strings.HasPrefix(trim, "# >>>") || strings.HasPrefix(trim, "# <<<") {
			continue
		}
		fields := strings.Fields(trim)
		if len(fields) < 2 {
			continue
		}
		for _, f := range fields[1:] {
			if set[strings.ToLower(f)] {
				lines[i] = conflictPrefix + trim
				break
			}
		}
	}
	return strings.Join(lines, "\n")
}

func uncommentConflict(text string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, conflictPrefix) {
			lines[i] = strings.TrimPrefix(trim, conflictPrefix)
		}
	}
	return strings.Join(lines, "\n")
}

func writeHosts(text string) error {
	path := HostsPath()
	tmp := path + ".ghx.tmp"
	if err := os.WriteFile(tmp, []byte(text), 0o644); err != nil {
		// 直接写原文件兜底（某些环境不允许在 etc 目录建临时文件）
		if err2 := os.WriteFile(path, []byte(text), 0o644); err2 != nil {
			return errors.New("写入 hosts 失败：" + err2.Error())
		}
		return nil
	}
	if err := os.Rename(tmp, path); err != nil {
		if err2 := os.WriteFile(path, []byte(text), 0o644); err2 != nil {
			_ = os.Remove(tmp)
			return errors.New("写入 hosts 失败：" + err2.Error())
		}
		_ = os.Remove(tmp)
	}
	return nil
}

// FlushDNS 清 DNS 缓存
func FlushDNS() {
	_ = hiddenRun("ipconfig", "/flushdns")
	logx.Debug("系统", "已刷新 DNS 缓存")
}

// ---- 系统代理 ----

const regPath = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`

// ProxySnapshot 记录设置前的代理状态
type ProxySnapshot struct {
	Enable      uint32
	Server      string
	Override    string
	AutoConfig  string
	HasOverride bool
	HasAuto     bool
}

// SnapshotProxy 读取当前代理设置
func SnapshotProxy() ProxySnapshot {
	var snap ProxySnapshot
	key, err := registry.OpenKey(registry.CURRENT_USER, regPath, registry.QUERY_VALUE)
	if err != nil {
		return snap
	}
	defer key.Close()
	if v, _, err := key.GetIntegerValue("ProxyEnable"); err == nil {
		snap.Enable = uint32(v)
	}
	if v, _, err := key.GetStringValue("ProxyServer"); err == nil {
		snap.Server = v
	}
	if v, _, err := key.GetStringValue("ProxyOverride"); err == nil {
		snap.Override = v
		snap.HasOverride = true
	}
	if v, _, err := key.GetStringValue("AutoConfigURL"); err == nil {
		snap.AutoConfig = v
		snap.HasAuto = true
	}
	return snap
}

// EnableSystemProxy 把系统代理指向本机
func EnableSystemProxy(port int, override string) error {
	key, err := registry.OpenKey(registry.CURRENT_USER, regPath, registry.SET_VALUE)
	if err != nil {
		return errors.New("打不开代理设置注册表")
	}
	defer key.Close()
	if err := key.SetDWordValue("ProxyEnable", 1); err != nil {
		return err
	}
	if err := key.SetStringValue("ProxyServer", "127.0.0.1:"+itoa(port)); err != nil {
		return err
	}
	if override != "" {
		if err := key.SetStringValue("ProxyOverride", override); err != nil {
			return err
		}
	}
	key.DeleteValue("AutoConfigURL")
	notifySettingsChange()
	return nil
}

// RestoreSystemProxy 还原系统代理
func RestoreSystemProxy(snap ProxySnapshot) {
	key, err := registry.OpenKey(registry.CURRENT_USER, regPath, registry.SET_VALUE)
	if err != nil {
		return
	}
	defer key.Close()
	_ = key.SetDWordValue("ProxyEnable", snap.Enable)
	if snap.Server == "" {
		_ = key.DeleteValue("ProxyServer")
	} else {
		_ = key.SetStringValue("ProxyServer", snap.Server)
	}
	if snap.HasOverride {
		_ = key.SetStringValue("ProxyOverride", snap.Override)
	} else {
		_ = key.DeleteValue("ProxyOverride")
	}
	if snap.HasAuto && snap.AutoConfig != "" {
		_ = key.SetStringValue("AutoConfigURL", snap.AutoConfig)
	}
	notifySettingsChange()
}

func notifySettingsChange() {
	const (
		internetOptionSettingsChanged = 39
		internetOptionRefresh         = 37
	)
	wininet := windows.NewLazySystemDLL("wininet.dll")
	proc := wininet.NewProc("InternetSetOptionW")
	_, _, _ = proc.Call(0, internetOptionSettingsChanged, 0, 0)
	_, _, _ = proc.Call(0, internetOptionRefresh, 0, 0)
}

// ---- 开机自启 ----

const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`
const runValue = "GHXAccelerator"

// SetAutostart 设置开机自启
func SetAutostart(enabled bool) error {
	key, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.SET_VALUE|registry.QUERY_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	if !enabled {
		if err := key.DeleteValue(runValue); err != nil && !errors.Is(err, registry.ErrNotExist) {
			return err
		}
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return key.SetStringValue(runValue, "\""+exe+"\" -autostart")
}

// AutostartEnabled 是否已设置开机自启
func AutostartEnabled() bool {
	key, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer key.Close()
	v, _, err := key.GetStringValue(runValue)
	return err == nil && v != ""
}

// RunAsAdmin 以管理员身份重启自己
func RunAsAdmin(args string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	verb, _ := syscall.UTF16PtrFromString("runas")
	file, _ := syscall.UTF16PtrFromString(exe)
	params, _ := syscall.UTF16PtrFromString(args)
	dir, _ := syscall.UTF16PtrFromString(filepath.Dir(exe))
	shell32 := windows.NewLazySystemDLL("shell32.dll")
	proc := shell32.NewProc("ShellExecuteW")
	ret, _, _ := proc.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(file)), uintptr(unsafe.Pointer(params)), uintptr(unsafe.Pointer(dir)), 1)
	if ret <= 1 {
		return errors.New("提权被取消或失败")
	}
	return nil
}

// OpenPath 用系统默认程序打开路径/网址
func OpenPath(target string) {
	_ = hiddenRun("rundll32", "url.dll,FileProtocolHandler", target)
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	var b []byte
	for v > 0 {
		b = append([]byte{byte('0' + v%10)}, b...)
		v /= 10
	}
	return string(b)
}

func hiddenRun(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Run()
}

// ReadHostsForCheck 读取 hosts 原始内容（供验证程序检查）
func ReadHostsForCheck() (string, error) { return readHosts() }
