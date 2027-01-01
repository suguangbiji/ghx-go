package engine

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ghx/internal/config"
	"ghx/internal/dnsx"
	"ghx/internal/hostsx"
	"ghx/internal/logx"
	"ghx/internal/resolver"
)

// 模式
const (
	ModeHosts  = "hosts"
	ModeSystem = "system"
	ModeProxy  = "proxy"
)

// Settings 全部可持久化的设置
type Settings struct {
	Mode               string   `json:"mode"`
	DNSServers         []string `json:"dnsServers"`
	MaxCandidates      int      `json:"maxCandidates"`
	MeasureConcurrency int      `json:"measureConcurrency"`
	ConnectTimeout     float64  `json:"connectTimeout"`
	SpeedTimeout       float64  `json:"speedTimeout"`
	RefreshInterval    float64  `json:"refreshInterval"`
	RetryAttempts      int      `json:"retryAttempts"`
	IPv6               string   `json:"ipv6"`
	LogLevel           string   `json:"logLevel"`
	Autostart          bool     `json:"autostart"`
	RestoreOnExit      bool     `json:"restoreOnExit"`
	ProxyPort          int      `json:"proxyPort"`
	StartOnLaunch      bool     `json:"startOnLaunch"`
	ExtraPorts         bool     `json:"extraPorts"`
}

// DefaultSettings 默认设置
func DefaultSettings() Settings {
	return Settings{
		Mode:               ModeHosts,
		DNSServers:         append([]string(nil), config.DefaultDNSServers...),
		MaxCandidates:      8,
		MeasureConcurrency: 8,
		ConnectTimeout:     8,
		SpeedTimeout:       3,
		RefreshInterval:    30,
		RetryAttempts:      3,
		IPv6:               "auto",
		LogLevel:           "Info",
		Autostart:          false,
		RestoreOnExit:      true,
		ProxyPort:          17890,
		StartOnLaunch:      true,
		ExtraPorts:         true,
	}
}

// Normalize 修正非法值
func (s *Settings) Normalize() {
	def := DefaultSettings()
	switch s.Mode {
	case ModeHosts, ModeSystem, ModeProxy:
	default:
		s.Mode = def.Mode
	}
	if len(s.DNSServers) == 0 {
		s.DNSServers = def.DNSServers
	}
	if s.MaxCandidates < 2 || s.MaxCandidates > 32 {
		s.MaxCandidates = def.MaxCandidates
	}
	if s.MeasureConcurrency < 1 || s.MeasureConcurrency > 64 {
		s.MeasureConcurrency = def.MeasureConcurrency
	}
	if s.ConnectTimeout < 6 || s.ConnectTimeout > 30 {
		s.ConnectTimeout = def.ConnectTimeout
	}
	if s.SpeedTimeout < 1 || s.SpeedTimeout > 30 {
		s.SpeedTimeout = def.SpeedTimeout
	}
	if s.RefreshInterval < 10 || s.RefreshInterval > 600 {
		s.RefreshInterval = def.RefreshInterval
	}
	if s.RetryAttempts < 1 || s.RetryAttempts > 5 {
		s.RetryAttempts = def.RetryAttempts
	}
	switch s.IPv6 {
	case "auto", "on", "off":
	default:
		s.IPv6 = "auto"
	}
	switch s.LogLevel {
	case "Trace", "Debug", "Info", "Warn", "Error":
	default:
		s.LogLevel = "Info"
	}
	if s.ProxyPort < 1024 || s.ProxyPort > 65000 {
		s.ProxyPort = def.ProxyPort
	}
}

// Status 界面状态
type Status struct {
	Running    bool           `json:"running"`
	Mode       string         `json:"mode"`
	StartedAt  string         `json:"startedAt"`
	UptimeSec  int64          `json:"uptimeSec"`
	Conns      int64          `json:"conns"`
	Active     int64          `json:"active"`
	BytesUp    int64          `json:"bytesUp"`
	BytesDown  int64          `json:"bytesDown"`
	Failures   int64          `json:"failures"`
	Ports      map[string]int `json:"ports"`
	Elevated   bool           `json:"elevated"`
	CanHosts   bool           `json:"canHosts"`
	Progress   [2]int         `json:"progress"`
	Message    string         `json:"message"`
	HostsRows  []resolver.Row `json:"hostsRows"`
	HostsBlock bool           `json:"hostsBlock"`
	ModeLabel  string         `json:"modeLabel"`
}

// Engine 加速引擎
type Engine struct {
	mu      sync.Mutex
	st      Settings
	dns     *dnsx.Resolver
	res     *resolver.Resolver
	running bool
	started time.Time
	msg     string

	listeners []net.Listener
	conns     map[net.Conn]struct{}
	proxySnap hostsx.ProxySnapshot
	hostsOn   bool
	proxyOn   bool

	connsTotal  atomic.Int64
	active      atomic.Int64
	bytesUp     atomic.Int64
	bytesDown   atomic.Int64
	failures    atomic.Int64
	progressNow atomic.Int64
	progressAll atomic.Int64

	// 每个域名的命中次数（界面展示用）
	hitMu sync.Mutex
	hits  map[string]int64
}

// New 创建引擎
func New(settings Settings) *Engine {
	settings.Normalize()
	e := &Engine{st: settings, hits: map[string]int64{}, conns: map[net.Conn]struct{}{}}
	e.dns = dnsx.New(settings.DNSServers)
	e.res = resolver.New(e.dns, e.resolverOptions())
	logx.Level = settings.LogLevel
	return e
}

func (e *Engine) resolverOptions() resolver.Options {
	s := e.st
	return resolver.Options{
		MaxCandidates:      s.MaxCandidates,
		MeasureConcurrency: s.MeasureConcurrency,
		ConnectTimeout:     time.Duration(s.ConnectTimeout * float64(time.Second)),
		SpeedTimeout:       time.Duration(s.SpeedTimeout * float64(time.Second)),
		IPv6:               s.IPv6,
		RefreshInterval:    time.Duration(s.RefreshInterval * float64(time.Second)),
	}
}

// Settings 返回当前设置副本
func (e *Engine) Settings() Settings {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.st
	s.DNSServers = append([]string(nil), s.DNSServers...)
	return s
}

// ApplySettings 更新设置（未运行时即时生效）
func (e *Engine) ApplySettings(s Settings) {
	s.Normalize()
	e.mu.Lock()
	restartNeeded := e.running && (s.Mode != e.st.Mode || s.ProxyPort != e.st.ProxyPort)
	e.st = s
	running := e.running
	e.mu.Unlock()

	logx.Level = s.LogLevel
	e.dns.SetServers(s.DNSServers)
	e.res.SetOptions(e.resolverOptions())
	if restartNeeded {
		logx.Info("引擎", "运行参数变化，正在重启加速")
		_ = e.Stop()
		if err := e.Start(); err != nil {
			logx.Error("引擎", "重启失败：%v", err)
		}
	} else if !running {
		logx.Debug("引擎", "设置已更新")
	}
}

// Running 是否运行中
func (e *Engine) Running() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.running
}

// Rows 候选表（界面用）
func (e *Engine) Rows() []resolver.Row {
	return e.res.Rows(config.HostsForWrite())
}

// SwitchLine 手动换线：把每个域名当前的首选地址挪后、解除冷却，并后台重新测速。
// 返回换掉的域名数量。
func (e *Engine) SwitchLine() int {
	n := e.res.SwitchLine(config.HostsForWrite())
	logx.Info("引擎", "已手动切换线路：%d 个域名已换到下一条候选，正在后台重新测速", n)
	return n
}

// Logs 供界面拉取日志
func (e *Engine) Status() Status {
	e.mu.Lock()
	st := Status{
		Running:    e.running,
		Mode:       e.st.Mode,
		Message:    e.msg,
		Elevated:   hostsx.IsElevated(),
		CanHosts:   hostsx.CanWriteHosts(),
		HostsBlock: hostsx.HasBlock(),
	}
	if e.running && !e.started.IsZero() {
		st.StartedAt = e.started.Format("15:04:05")
		st.UptimeSec = int64(time.Since(e.started).Seconds())
	}
	st.ModeLabel = modeLabel(e.st.Mode)
	ports := map[string]int{}
	for _, l := range e.listeners {
		addr := l.Addr().(*net.TCPAddr)
		ports[lname(addr.Port)] = addr.Port
	}
	st.Ports = ports
	e.mu.Unlock()

	st.Conns = e.connsTotal.Load()
	st.Active = e.active.Load()
	st.BytesUp = e.bytesUp.Load()
	st.BytesDown = e.bytesDown.Load()
	st.Failures = e.failures.Load()
	st.Progress = [2]int{int(e.progressNow.Load()), int(e.progressAll.Load())}
	st.HostsRows = e.Rows()
	return st
}

func modeLabel(mode string) string {
	switch mode {
	case ModeHosts:
		return "hosts 接管"
	case ModeSystem:
		return "系统代理"
	case ModeProxy:
		return "正向代理"
	}
	return mode
}

func lname(port int) string {
	switch port {
	case config.HTTPSPort:
		return "https"
	case config.HTTPPort:
		return "http"
	case config.SSHPort:
		return "ssh"
	case config.GITPort:
		return "git"
	}
	return "proxy"
}

// Start 启动加速
func (e *Engine) Start() error {
	e.mu.Lock()
	if e.running {
		e.mu.Unlock()
		return nil
	}
	st := e.st
	e.mu.Unlock()

	var listeners []net.Listener
	cleanup := func() {
		for _, l := range listeners {
			_ = l.Close()
		}
	}

	switch st.Mode {
	case ModeHosts:
		if !hostsx.CanWriteHosts() {
			e.setMsg("需要管理员权限才能接管 hosts")
			return errors.New("当前不是管理员身份，无法写入 hosts。可以右上方「以管理员重启」，或改用「系统代理」模式")
		}
		httpsL, err := listen(config.HTTPSPort)
		if err != nil {
			e.setMsg("443 端口被占用")
			return fmt.Errorf("443 端口被占用，无法接管 HTTPS：%v", err)
		}
		listeners = append(listeners, httpsL)
		// 第二回环 127.0.0.2:443：Fastly 共享证书那批域名（hosts 里指向它）的入口，
		// 与 127.0.0.1 上的 github.com 隔开，避免浏览器 HTTP/2 连接合并撞上
		// "Fastly error: unknown domain: github.com"。
		if l2, err2 := listenOn(config.LoopbackAlt, config.HTTPSPort); err2 == nil {
			listeners = append(listeners, l2)
		} else {
			logx.Warn("引擎", "127.0.0.2:443 监听失败（%v），退回统一走 127.0.0.1", err2)
			config.DisableAltLoopback()
		}
		if st.ExtraPorts {
			if l, err := listen(config.HTTPPort); err == nil {
				listeners = append(listeners, l)
				if l2, err2 := listenOn(config.LoopbackAlt, config.HTTPPort); err2 == nil {
					listeners = append(listeners, l2)
				}
			} else {
				logx.Warn("引擎", "80 端口不可用，HTTP 明文请求不再接管")
			}
			if l, err := listen(config.SSHPort); err == nil {
				listeners = append(listeners, l)
			} else {
				logx.Debug("引擎", "22 端口不可用，git over SSH 直连系统")
			}
			if l, err := listen(config.GITPort); err == nil {
				listeners = append(listeners, l)
			}
		}
		if err := hostsx.Apply(config.HostsForWrite()); err != nil {
			cleanup()
			e.setMsg(err.Error())
			return err
		}
		e.mu.Lock()
		e.hostsOn = true
		e.mu.Unlock()
		hostsx.FlushDNS()
		logx.Info("引擎", "已接管 %d 个 GitHub 域名的解析", len(config.HostsForWrite()))

	case ModeSystem, ModeProxy:
		l, err := listen(st.ProxyPort)
		if err != nil {
			e.setMsg("代理端口被占用")
			return fmt.Errorf("代理端口 %d 被占用，请在设置里换一个：%v", st.ProxyPort, err)
		}
		listeners = append(listeners, l)
		if st.Mode == ModeSystem {
			snap := hostsx.SnapshotProxy()
			override := strings.Join(append([]string{"<local>", "localhost", "127.*"}, config.HostsForWrite()...), ";")
			if err := hostsx.EnableSystemProxy(st.ProxyPort, override); err != nil {
				_ = l.Close()
				e.setMsg(err.Error())
				return err
			}
			e.mu.Lock()
			e.proxySnap = snap
			e.proxyOn = true
			e.mu.Unlock()
			logx.Info("引擎", "系统代理已指向 127.0.0.1:%d", st.ProxyPort)
		} else {
			logx.Info("引擎", "正向代理监听 127.0.0.1:%d（按需手动配置）", st.ProxyPort)
		}
	}

	// 先清掉上次异常退出留下的 hosts 块（hosts 模式自己会重新写）
	if st.Mode != ModeHosts && hostsx.HasBlock() {
		_ = hostsx.Restore()
		hostsx.FlushDNS()
	}

	e.mu.Lock()
	e.listeners = listeners
	e.running = true
	e.started = time.Now()
	e.msg = ""
	conns := e.conns
	e.mu.Unlock()

	for _, l := range listeners {
		go e.accept(l)
	}

	e.progressNow.Store(0)
	e.progressAll.Store(int64(len(config.HostsForWrite())))
	e.res.Start(config.HostsForWrite, func(done, total int) {
		e.progressNow.Store(int64(done))
		e.progressAll.Store(int64(total))
	})
	_ = conns
	return nil
}

// Stop 停止加速并还原系统状态
func (e *Engine) Stop() error {
	e.mu.Lock()
	if !e.running {
		e.mu.Unlock()
		return nil
	}
	e.running = false
	listeners := e.listeners
	e.listeners = nil
	hostsOn := e.hostsOn
	proxyOn := e.proxyOn
	snap := e.proxySnap
	e.hostsOn = false
	e.proxyOn = false
	conns := make([]net.Conn, 0, len(e.conns))
	for c := range e.conns {
		conns = append(conns, c)
	}
	e.mu.Unlock()

	e.res.Stop()
	for _, l := range listeners {
		_ = l.Close()
	}
	for _, c := range conns {
		_ = c.Close()
	}
	if hostsOn {
		if err := hostsx.Restore(); err != nil {
			logx.Warn("引擎", "还原 hosts 失败：%v", err)
		} else {
			hostsx.FlushDNS()
			logx.Info("引擎", "已还原 hosts")
		}
	}
	if proxyOn {
		hostsx.RestoreSystemProxy(snap)
		logx.Info("引擎", "已还原系统代理")
	}
	e.setMsg("已停止")
	logx.Info("引擎", "加速已停止")
	return nil
}

// 兼容运行中的重启：resolver 的 stop 通道只能关一次，所以重建它
func (e *Engine) rebuildResolver() {
	e.res = resolver.New(e.dns, e.resolverOptions())
}

func (e *Engine) setMsg(m string) {
	e.mu.Lock()
	e.msg = m
	e.mu.Unlock()
}

func listen(port int) (net.Listener, error) {
	return listenOn(config.LoopbackMain, port)
}

func listenOn(ip string, port int) (net.Listener, error) {
	return net.Listen("tcp", net.JoinHostPort(ip, strconv.Itoa(port)))
}

func (e *Engine) track(c net.Conn) {
	e.mu.Lock()
	e.conns[c] = struct{}{}
	e.mu.Unlock()
	e.connsTotal.Add(1)
	e.active.Add(1)
}

func (e *Engine) untrack(c net.Conn) {
	e.mu.Lock()
	delete(e.conns, c)
	e.mu.Unlock()
	e.active.Add(-1)
	_ = c.Close()
}

func (e *Engine) accept(l net.Listener) {
	port := l.Addr().(*net.TCPAddr).Port
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		switch port {
		case config.HTTPSPort, config.SSHPort, config.GITPort:
			go e.handleTLS(c)
		case config.HTTPPort:
			go e.handlePlain(c)
		default:
			go e.handleProxy(c)
		}
	}
}

// handleTLS TLS 直通：读出 SNI，按优选地址转发整条连接
func (e *Engine) handleTLS(c net.Conn) {
	e.track(c)
	defer e.untrack(c)
	_ = c.SetDeadline(time.Now().Add(15 * time.Second))
	buf := make([]byte, 16384)
	read := 0
	host := ""
	for read < len(buf) {
		n, err := c.Read(buf[read:])
		if n > 0 {
			read += n
			host = sniOf(buf[:read])
			if isClientHello(buf[:read]) || host != "" && read >= 200 || read >= 4096 {
				break
			}
		}
		if err != nil {
			return
		}
		if host != "" {
			break
		}
	}
	_ = c.SetDeadline(time.Time{})

	port := 443
	if lp := c.LocalAddr().(*net.TCPAddr).Port; lp == config.SSHPort {
		port = 22
	} else if lp == config.GITPort {
		port = 9418
	}
	if host == "" {
		host = portName(port)
	}
	first := buf[:read]

	// 候选列表（按测速质量排序）
	cands := e.res.Candidates(host)
	if len(cands) == 0 {
		cands = e.lookupCandidates(host)
	}
	if len(cands) == 0 {
		e.failures.Add(1)
		return
	}
	if len(cands) > 6 {
		cands = cands[:6]
	}

	// 并发拨号全部候选（被墙 IP 的 dial 会超时，必须并发），
	// 对 TCP 成功的连接依次做"发 ClientHello → 700ms 看有无数据"的活性验证。
	// 现在线路是动态封锁（TCP 能连但 TLS 被黑洞）+ 概率性放行，单次尝试不可靠，多轮提高命中率。
	logx.Debug("转发", "handleTLS host=%s cands=%v", host, cands)
	for round := 0; round < 3; round++ {
		conns := e.dialAll(host, cands, port)
		logx.Debug("转发", "round=%d dialAll 得到 %d 个 TCP 连接", round+1, len(conns))
		if len(conns) == 0 {
			logx.Debug("转发", "%s 第 %d 轮：所有候选 TCP 连不通", host, round+1)
			continue
		}
		for _, d := range conns {
			up, pre, ok := e.verifyCandidate(host, d.ip, d.conn, first)
			if ok {
				logx.Debug("转发", "候选 %s 验证通过 pre=%d 字节，开始转发", d.ip, len(pre))
				e.res.NoteSuccess(host, d.ip, 0)
				e.countHit(host)
				e.pipePre(c, up, pre)
				return
			}
		}
		logx.Debug("转发", "%s 第 %d 轮：%d 个 TCP 连接均无 TLS 响应", host, round+1, len(conns))
	}
	// 所有候选都失败了：后台重新测速这个域名，下一笔请求就能换到新线路
	e.res.RefreshAsync(host)
	// 全部无响应：最后试一次"慢速直通"——并发拨号，取第一个 TCP 成功的持续等待
	// （有的网络只是慢，ServerHello 要几秒才回来）。
	if conns := e.dialAll(host, cands, port); len(conns) > 0 {
		d := conns[0]
		hello := first
		if e.res.NeedSNIStrip(host, d.ip) {
			if s2, ch := stripClientHelloSNI(first); ch {
				hello = s2
			}
		}
		if _, werr := d.conn.Write(hello); werr == nil {
			e.countHit(host)
			e.pipePre(c, d.conn, nil)
			return
		}
		_ = d.conn.Close()
	}
}

type dialConn struct {
	conn net.Conn
	ip   string
}

// dialAll 并发拨号全部候选，收集 TCP 成功的连接（最多等 4 秒）
func (e *Engine) dialAll(host string, cands []string, port int) []dialConn {
	type res struct {
		conn net.Conn
		ip   string
	}
	ch := make(chan res, len(cands))
	for _, ip := range cands {
		go func(ip string) {
			conn, err := net.DialTimeout("tcp", net.JoinHostPort(ip, strconv.Itoa(port)), 4*time.Second)
			if err != nil {
				e.res.NoteFailure(host, ip, err.Error())
				ch <- res{}
				return
			}
			if tc, ok := conn.(*net.TCPConn); ok {
				_ = tc.SetNoDelay(true)
			}
			ch <- res{conn, ip}
		}(ip)
	}
	deadline := time.After(4200 * time.Millisecond)
	var out []dialConn
	got := 0
	for got < len(cands) {
		select {
		case r := <-ch:
			got++
			if r.conn != nil {
				out = append(out, dialConn{r.conn, r.ip})
			}
		case <-deadline:
			return out
		}
	}
	return out
}

// verifyCandidate 对一个已 TCP 连上的候选发 ClientHello，700ms 内回数据 = 可用。
// 被 RST 时换"无 SNI"重发一次（SNI 阻断应对）。
func (e *Engine) verifyCandidate(host, ip string, conn net.Conn, first []byte) (net.Conn, []byte, bool) {
	hello := first
	noSNI := e.res.NeedSNIStrip(host, ip)
	if noSNI {
		if s2, ch := stripClientHelloSNI(first); ch {
			hello = s2
		}
	}
	if _, err := conn.Write(hello); err != nil {
		_ = conn.Close()
		return nil, nil, false
	}
	alive, pre := waitPeerAlive(conn, 700*time.Millisecond)
	if alive && len(pre) > 0 {
		return conn, pre, true
	}
	if !alive && !noSNI {
		// 被 RST：带 SNI 被阻断 → 换无 SNI 重发一次（同 IP 新连接）
		if s2, ch := stripClientHelloSNI(first); ch {
			if c2, err2 := net.DialTimeout("tcp", net.JoinHostPort(ip, strconv.Itoa(443)), 3*time.Second); err2 == nil {
				if _, werr := c2.Write(s2); werr == nil {
					if alive2, pre2 := waitPeerAlive(c2, 700*time.Millisecond); alive2 && len(pre2) > 0 {
						_ = conn.Close()
						e.res.MarkSNIStrip(host, ip)
						logx.Info("转发", "%s 带 SNI 被重置，已换无 SNI 重试到 %s", host, ip)
						return c2, pre2, true
					}
				}
				_ = c2.Close()
			}
		}
	}
	logx.Debug("转发", "候选 %s 无 TLS 响应（alive=%v），换下一个", ip, alive)
	_ = conn.Close()
	// 关键：验证失败要记一笔，把这条线路后移并冷却——否则它一直排在前面，
	// 后面每个新连接都撞它，表现为"刚开时正常、过一会就不行了"。
	e.res.NoteFailure(host, ip, "TLS 无响应")
	return nil, nil, false
}

// lookupCandidates 候选兜底：加速域名用内置 IP 提示（此时 hosts 已接管，
// 系统 DNS 会把域名解析回 127.0.0.1，绝不能用）；非加速域名才用系统解析。
func (e *Engine) lookupCandidates(host string) []string {
	if net.ParseIP(host) != nil {
		return []string{host}
	}
	if config.Match(host) {
		if h := config.BuiltinHints[host]; len(h) > 0 {
			return append([]string(nil), h...)
		}
	}
	addrs, err := net.LookupIP(host)
	if err != nil {
		return nil
	}
	var out []string
	for _, a := range addrs {
		if a.To4() != nil {
			ip := a.String()
			if strings.HasPrefix(ip, "127.") {
				continue // hosts 已接管时域名会解析到回环（127.0.0.1/127.0.0.2），避免自环
			}
			out = append(out, ip)
		}
	}
	return out
}

// tryCandidate 连一个候选 IP 并验证活性：
// 发 ClientHello → 700ms 内对端回数据 = 可用；被 RST 则试"无 SNI"重发一次。
func (e *Engine) tryCandidate(host, ip string, port int, first []byte) (net.Conn, []byte, bool) {
	addr := net.JoinHostPort(ip, strconv.Itoa(port))
	conn, err := net.DialTimeout("tcp", addr, 8*time.Second)
	if err != nil {
		e.res.NoteFailure(host, ip, err.Error())
		return nil, nil, false
	}
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}
	hello := first
	noSNI := e.res.NeedSNIStrip(host, ip)
	if noSNI {
		if s2, ch := stripClientHelloSNI(first); ch {
			hello = s2
		}
	}
	if _, err := conn.Write(hello); err != nil {
		_ = conn.Close()
		e.res.NoteFailure(host, ip, "写入 ClientHello 失败")
		return nil, nil, false
	}
	alive, pre := waitPeerAlive(conn, 700*time.Millisecond)
	if alive && len(pre) > 0 {
		return conn, pre, true
	}
	logx.Debug("转发", "候选 %s 700ms 无数据（alive=%v），换下一个", ip, alive)
	// 被 RST/EOF：带 SNI 被阻断 → 换无 SNI 重发一次（同 IP）
	if !alive && !noSNI {
		if s2, ch := stripClientHelloSNI(first); ch {
			if c2, err2 := net.DialTimeout("tcp", addr, 8*time.Second); err2 == nil {
				if _, werr := c2.Write(s2); werr == nil {
					if alive2, pre2 := waitPeerAlive(c2, 700*time.Millisecond); alive2 && len(pre2) > 0 {
						_ = conn.Close()
						e.res.MarkSNIStrip(host, ip)
						logx.Info("转发", "%s 带 SNI 被重置，已换无 SNI 重试到 %s", host, ip)
						return c2, pre2, true
					}
				}
				_ = c2.Close()
			}
		}
	}
	_ = conn.Close()
	e.res.NoteFailure(host, ip, "TLS 无响应")
	return nil, nil, false
}

// waitPeerAlive 在 timeout 内观察上游是否被对端立即关闭（被阻断时典型表现为写完即断）
// readFirstByte 等对端回第一个字节（最长 3 秒），用于对冲赛跑
func readFirstByte(conn net.Conn) ([]byte, bool) {
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	one := make([]byte, 1)
	n, err := conn.Read(one)
	_ = conn.SetReadDeadline(time.Time{})
	if n > 0 {
		return one[:n], true
	}
	_ = err
	return nil, false
}

// waitPeerAlive 在 timeout 内观察上游是否被对端立即关闭。
// 注意：若对端已回数据，读到的字节必须原样交给客户端（pre），不能丢——否则 TLS 首字节被吞，握手必坏。
func waitPeerAlive(conn net.Conn, timeout time.Duration) (bool, []byte) {
	_ = conn.SetReadDeadline(time.Now().Add(timeout))
	one := make([]byte, 1)
	n, err := conn.Read(one)
	_ = conn.SetReadDeadline(time.Time{})
	if n > 0 {
		return true, one[:n] // 对端活着且已回数据：保存预读字节
	}
	if err != nil {
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			return true, nil // 超时＝对端没关，正常（只是回得慢）
		}
		return false, nil // EOF / RST：对端立即关闭
	}
	return true, nil
}

// handlePlain 80 端口明文：读请求头取 Host，再整条转发
func (e *Engine) handlePlain(c net.Conn) {
	e.track(c)
	defer e.untrack(c)
	_ = c.SetDeadline(time.Now().Add(15 * time.Second))
	buf := make([]byte, 16384)
	read := 0
	host := ""
	for read < len(buf) {
		n, err := c.Read(buf[read:])
		if n > 0 {
			read += n
			host = hostOfHTTP(buf[:read])
			if host != "" || read >= 4096 {
				break
			}
		}
		if err != nil {
			return
		}
		if host != "" {
			break
		}
	}
	_ = c.SetDeadline(time.Time{})
	if host == "" {
		return
	}
	up, _ := e.dialBest(host, 80)
	if up == nil {
		return
	}
	defer func() { _ = up.Close() }()
	if _, err := up.Write(buf[:read]); err != nil {
		return
	}
	e.countHit(host)
	e.pipe(c, up)
}

// handleProxy 正向代理：CONNECT 隧道 + 明文转发
func (e *Engine) handleProxy(c net.Conn) {
	e.track(c)
	defer e.untrack(c)
	_ = c.SetDeadline(time.Now().Add(20 * time.Second))
	buf := make([]byte, 16384)
	read := 0
	var headEnd int
	for read < len(buf) {
		n, err := c.Read(buf[read:])
		if n > 0 {
			read += n
			if i := strings.Index(string(buf[:read]), "\r\n\r\n"); i >= 0 {
				headEnd = i + 4
				break
			}
			if read > 4096 {
				return
			}
		}
		if err != nil {
			return
		}
	}
	head := string(buf[:headEnd])
	lines := strings.Split(head, "\r\n")
	if len(lines) == 0 {
		return
	}
	parts := strings.Split(lines[0], " ")
	if len(parts) < 2 {
		return
	}
	method, target := parts[0], parts[1]

	if strings.EqualFold(method, "CONNECT") {
		host, portStr, err := net.SplitHostPort(target)
		if err != nil {
			host, portStr = target, "443"
		}
		port, _ := strconv.Atoi(portStr)
		if port == 0 {
			port = 443
		}
		up, _ := e.dialBest(host, port)
		if up == nil {
			_, _ = c.Write([]byte("HTTP/1.1 502 Bad Gateway\r\n\r\n"))
			e.failures.Add(1)
			return
		}
		defer func() { _ = up.Close() }()
		if _, err := c.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n")); err != nil {
			return
		}
		_ = c.SetDeadline(time.Time{})
		if rest := buf[headEnd:read]; len(rest) > 0 {
			if _, err := up.Write(rest); err != nil {
				return
			}
		}
		e.countHit(host)
		e.pipe(c, up)
		return
	}

	// 明文绝对地址请求：http://host/path
	if !strings.HasPrefix(strings.ToLower(target), "http://") {
		_, _ = c.Write([]byte("HTTP/1.1 400 Bad Request\r\n\r\n"))
		return
	}
	rest := target[len("http://"):]
	host := rest
	path := "/"
	if i := strings.Index(rest, "/"); i >= 0 {
		host = rest[:i]
		path = rest[i:]
	}
	port := 80
	if i := strings.Index(host, ":"); i >= 0 {
		port, _ = strconv.Atoi(host[i+1:])
		host = host[:i]
	}
	lines[0] = method + " " + path + " " + parts[2]
	newHead := strings.Join(lines, "\r\n") + "\r\n"
	up, _ := e.dialBest(host, port)
	if up == nil {
		_, _ = c.Write([]byte("HTTP/1.1 502 Bad Gateway\r\n\r\n"))
		e.failures.Add(1)
		return
	}
	defer func() { _ = up.Close() }()
	_ = c.SetDeadline(time.Time{})
	if _, err := up.Write([]byte(newHead)); err != nil {
		return
	}
	if body := buf[headEnd:read]; len(body) > 0 {
		if _, err := up.Write(body); err != nil {
			return
		}
	}
	e.countHit(host)
	e.pipe(c, up)
}

func portName(port int) string {
	switch port {
	case 22:
		return "github.com"
	case 9418:
		return "github.com"
	}
	return "github.com"
}

// dialBest 按候选顺序连接，失败自动换线
func (e *Engine) dialBest(host string, port int) (net.Conn, string) {
	host = strings.ToLower(strings.TrimSpace(strings.TrimSuffix(host, ".")))
	if host == "" {
		return nil, ""
	}
	managed := config.Match(host) || net.ParseIP(host) != nil
	var candidates []string
	if managed {
		candidates = e.res.Candidates(host)
	} else {
		// 非加速域名（走代理的其它网站）：交给系统解析直连
		addrs, err := net.LookupIP(host)
		if err != nil {
			e.failures.Add(1)
			return nil, ""
		}
		for _, a := range addrs {
			if a.To4() != nil {
				candidates = append(candidates, a.String())
			}
		}
	}
	if len(candidates) == 0 {
		e.failures.Add(1)
		logx.Warn("转发", "%s 没有可用地址", host)
		return nil, ""
	}
	e.mu.Lock()
	attempts := e.st.RetryAttempts
	timeout := time.Duration(e.st.ConnectTimeout * float64(time.Second))
	e.mu.Unlock()
	if attempts <= 0 {
		attempts = 3
	}

	// 并发连接所有候选（Happy Eyeballs 思路）：取第一个成功的。
	// 现在线路被墙是动态的，测速时的"快 IP"随时可能被墙，
	// 只试前几个容易全军覆没，所以把候选全试一遍。
	try := len(candidates)
	if try > 8 {
		try = 8
	}
	if try < 1 {
		try = 1
	}
	_ = attempts
	type res struct {
		conn net.Conn
		ip   string
		cost time.Duration
	}
	winner := make(chan res, try)
	for i := 0; i < try; i++ {
		ip := candidates[i]
		go func(ip string) {
			start := time.Now()
			conn, err := net.DialTimeout("tcp", net.JoinHostPort(ip, strconv.Itoa(port)), timeout)
			if err != nil {
				if managed {
					e.res.NoteFailure(host, ip, err.Error())
				}
				winner <- res{}
				return
			}
			if tc, ok := conn.(*net.TCPConn); ok {
				_ = tc.SetNoDelay(true)
			}
			winner <- res{conn: conn, ip: ip, cost: time.Since(start)}
		}(ip)
	}

	var first net.Conn
	var firstIP string
	var firstCost time.Duration
	pending := try
	for pending > 0 {
		r := <-winner
		pending--
		if r.conn == nil {
			continue
		}
		if first == nil {
			first, firstIP, firstCost = r.conn, r.ip, r.cost
		} else {
			// 已经有更快的，后面成功的都关掉
			_ = r.conn.Close()
		}
	}
	if first == nil {
		e.failures.Add(1)
		logx.Warn("转发", "%s:%d 所有候选地址都连不通，已试 %d 个", host, port, try)
		return nil, ""
	}
	if managed {
		e.res.NoteSuccess(host, firstIP, firstCost)
	}
	e.tuneUpstream(first)
	return first, firstIP
}

// tuneUpstream 放大上游socket缓冲区，提升大文件下载吞吐
func (e *Engine) tuneUpstream(c net.Conn) {
	if tc, ok := c.(*net.TCPConn); ok {
		_ = tc.SetReadBuffer(512 * 1024)
		_ = tc.SetWriteBuffer(512 * 1024)
	}
}

// pipe 双向转发并统计流量
func (e *Engine) pipe(client, upstream net.Conn) { e.pipePre(client, upstream, nil) }

// pipePre 双向转发；downPre 是已从 upstream 预读出的字节（需先发给 client 再续传）
func (e *Engine) pipePre(client, upstream net.Conn, downPre []byte) {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		n, _ := io.Copy(upstream, client)
		e.bytesUp.Add(n)
		halfClose(upstream)
	}()
	go func() {
		defer wg.Done()
		var down io.Reader = upstream
		if len(downPre) > 0 {
			down = io.MultiReader(bytes.NewReader(downPre), upstream)
		}
		n, _ := io.Copy(client, down)
		e.bytesDown.Add(n)
		halfClose(client)
	}()
	wg.Wait()
}

func halfClose(c net.Conn) {
	if tc, ok := c.(*net.TCPConn); ok {
		_ = tc.CloseWrite()
		return
	}
	_ = c.Close()
}

func (e *Engine) countHit(host string) {
	e.hitMu.Lock()
	e.hits[host]++
	e.hitMu.Unlock()
}

// sniOf 从 TLS ClientHello 里取出 SNI
func sniOf(data []byte) string {
	if len(data) < 44 || data[0] != 0x16 {
		return ""
	}
	i := 5
	if i+4 > len(data) {
		return ""
	}
	i += 4 // handshake header
	i += 2 // client version
	i += 32
	if i >= len(data) {
		return ""
	}
	sidLen := int(data[i])
	i += 1 + sidLen
	if i+2 > len(data) {
		return ""
	}
	csLen := int(binary.BigEndian.Uint16(data[i : i+2]))
	i += 2 + csLen
	if i >= len(data) {
		return ""
	}
	compLen := int(data[i])
	i += 1 + compLen
	if i+2 > len(data) {
		return ""
	}
	extLen := int(binary.BigEndian.Uint16(data[i : i+2]))
	i += 2
	end := i + extLen
	if end > len(data) {
		end = len(data)
	}
	for i+4 <= end {
		extType := binary.BigEndian.Uint16(data[i : i+2])
		extSize := int(binary.BigEndian.Uint16(data[i+2 : i+4]))
		i += 4
		if i+extSize > end {
			break
		}
		if extType == 0 {
			d := data[i : i+extSize]
			if len(d) < 5 {
				return ""
			}
			j := 2
			for j+3 <= len(d) {
				nameType := d[j]
				nameLen := int(binary.BigEndian.Uint16(d[j+1 : j+3]))
				j += 3
				if nameType == 0 && j+nameLen <= len(d) {
					return strings.ToLower(string(d[j : j+nameLen]))
				}
				j += nameLen
			}
		}
		i += extSize
	}
	return ""
}

// hostOfHTTP 从 HTTP 请求头里取 Host
func hostOfHTTP(data []byte) string {
	text := string(data)
	end := strings.Index(text, "\r\n\r\n")
	if end < 0 {
		end = len(text)
	}
	lines := strings.Split(text[:end], "\r\n")
	for _, line := range lines[1:] {
		if len(line) > 5 && strings.EqualFold(line[:5], "Host:") {
			h := strings.TrimSpace(line[5:])
			if i := strings.Index(h, ":"); i >= 0 {
				h = h[:i]
			}
			return strings.ToLower(strings.TrimSuffix(h, "."))
		}
	}
	// 绝对地址形式（代理请求）
	parts := strings.Split(lines[0], " ")
	if len(parts) >= 2 && strings.Contains(parts[1], "://") {
		rest := parts[1][strings.Index(parts[1], "://")+3:]
		if i := strings.IndexAny(rest, "/:"); i >= 0 {
			return strings.ToLower(rest[:i])
		}
		return strings.ToLower(rest)
	}
	return ""
}
