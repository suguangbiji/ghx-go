package resolver

import (
	"bufio"
	"crypto/tls"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"ghx/internal/config"
	"ghx/internal/dnsx"
	"ghx/internal/logx"
)

// Options 优选参数
type Options struct {
	MaxCandidates      int
	MeasureConcurrency int
	ConnectTimeout     time.Duration
	SpeedTimeout       time.Duration
	IPv6               string // auto / on / off
	RefreshInterval    time.Duration
}

func (o Options) norm() Options {
	if o.MaxCandidates <= 0 {
		o.MaxCandidates = 8
	}
	if o.MeasureConcurrency <= 0 {
		o.MeasureConcurrency = 12
	}
	if o.ConnectTimeout <= 0 {
		o.ConnectTimeout = 8 * time.Second
	}
	if o.SpeedTimeout <= 0 {
		o.SpeedTimeout = 5 * time.Second
	}
	if o.RefreshInterval < 10*time.Second {
		o.RefreshInterval = 30 * time.Second
	}
	if o.IPv6 == "" {
		o.IPv6 = "auto"
	}
	return o
}

type health struct {
	latency  time.Duration
	fails    int
	cooldown time.Time
	sniNone  bool // 该 IP 需以"无 SNI"方式才能握手（带域名 SNI 会被阻断）
}

// Row 供界面展示的一行
type Row struct {
	Host       string `json:"host"`
	Best       string `json:"best"`
	LatencyMS  int64  `json:"latencyMs"`
	Candidates int    `json:"candidates"`
	State      string `json:"state"`
	Family     string `json:"family"`
}

// Resolver 候选地址优选与健康管理
type Resolver struct {
	dns *dnsx.Resolver

	mu         sync.Mutex
	opts       Options
	order      map[string][]string
	elapsed    map[string]time.Duration // host|ip -> latency
	health     map[string]*health       // host|ip -> health
	best       map[string]string
	inflight   map[string]chan struct{}
	refreshing map[string]bool

	stop chan struct{}
	wg   sync.WaitGroup
	once sync.Once
}

// New 创建优选器
func New(dns *dnsx.Resolver, opts Options) *Resolver {
	return &Resolver{
		dns:        dns,
		opts:       opts.norm(),
		order:      map[string][]string{},
		elapsed:    map[string]time.Duration{},
		health:     map[string]*health{},
		best:       map[string]string{},
		inflight:   map[string]chan struct{}{},
		refreshing: map[string]bool{},
		stop:       make(chan struct{}),
	}
}

// SetOptions 更新参数
func (r *Resolver) SetOptions(opts Options) {
	r.mu.Lock()
	r.opts = opts.norm()
	r.mu.Unlock()
}

func key(host, ip string) string { return host + "|" + ip }

func normHost(h string) string { return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(h), ".")) }

// Best 返回当前最优地址与延迟
func (r *Resolver) Best(host string) (string, time.Duration, int) {
	host = normHost(host)
	r.mu.Lock()
	defer r.mu.Unlock()
	order := r.order[host]
	if len(order) == 0 {
		return "", 0, 0
	}
	ip := r.best[host]
	if ip == "" {
		ip = order[0]
	}
	return ip, r.elapsed[key(host, ip)], len(order)
}

// Snapshot 返回候选顺序（不含出资深健康过滤）
func (r *Resolver) Snapshot(host string) []string {
	host = normHost(host)
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.order[host]...)
}

// Candidates 返回按优先级排好的候选地址；必要时触发一次解析测速
func (r *Resolver) Candidates(host string) []string {
	host = normHost(host)
	if net.ParseIP(host) != nil {
		return []string{host}
	}
	r.mu.Lock()
	order := r.order[host]
	if len(order) > 0 {
		now := time.Now()
		usable := make([]string, 0, len(order))
		for _, ip := range order {
			h := r.health[key(host, ip)]
			if h != nil && h.cooldown.After(now) {
				continue
			}
			usable = append(usable, ip)
		}
		if len(usable) == 0 {
			usable = append([]string(nil), order...)
		}
		r.mu.Unlock()
		return usable
	}
	if ch, ok := r.inflight[host]; ok {
		r.mu.Unlock()
		select {
		case <-ch:
		case <-time.After(3 * time.Second):
		}
		return r.Snapshot(host)
	}
	ch := make(chan struct{})
	r.inflight[host] = ch
	r.mu.Unlock()

	r.refresh(host)
	close(ch)
	return r.Snapshot(host)
}

// Refresh 强制重新解析并测速
func (r *Resolver) Refresh(host string) {
	host = normHost(host)
	r.refresh(host)
}

func (r *Resolver) refresh(host string) {
	host = normHost(host)
	if !config.Match(host) {
		// 不在加速范围内的域名交给系统解析，不做接管
		return
	}
	want6 := r.wantIPv6()
	ips, err := r.dns.Lookup(host, false)
	if err != nil {
		logx.Debug("优选", "%s 解析失败：%v", host, err)
	}
	var ips6 []string
	if want6 {
		if v6, err := r.dns.Lookup(host, true); err == nil {
			ips6 = v6
		}
	}
	candidates := r.orderedCandidates(host, ips, ips6)
	if len(candidates) == 0 {
		logx.Warn("优选", "%s 没有任何候选地址", host)
		return
	}
	limit := r.opts.MaxCandidates
	if len(candidates) > limit {
		candidates = candidates[:limit]
	}

	// 并发测速（TCP 连接 + TLS 握手 + HTTP 内容验证，按质量分级）
	lat := make(map[string]time.Duration, len(candidates))
	qual := make(map[string]int, len(candidates))
	imposter := make(map[string]bool) // 证书不属于该域名的 IP（DNS 污染指到的 CDN），永不入候选
	var wg sync.WaitGroup
	gate := make(chan struct{}, r.opts.MeasureConcurrency)
	var latMu sync.Mutex
	for _, ip := range candidates {
		wg.Add(1)
		go func(ip string) {
			defer wg.Done()
			gate <- struct{}{}
			defer func() { <-gate }()
			pb := r.measure(host, ip, 443)
			if pb.imposter {
				latMu.Lock()
				imposter[ip] = true
				latMu.Unlock()
				return
			}
			if pb.ok {
				latMu.Lock()
				lat[ip] = pb.dur
				qual[ip] = pb.quality
				if pb.noSNI {
					r.mu.Lock()
					h := r.health[key(host, ip)]
					if h != nil {
						h.sniNone = true
					} else {
						r.health[key(host, ip)] = &health{latency: pb.dur, sniNone: true}
					}
					r.mu.Unlock()
				}
				latMu.Unlock()
			}
		}(ip)
	}
	wg.Wait()

	alive := make([]string, 0, len(candidates))
	dead := make([]string, 0, len(candidates))
	for _, ip := range candidates {
		if imposter[ip] {
			continue // 冒充 IP（证书不符）直接丢弃，连备选都不当
		}
		if _, ok := lat[ip]; ok && qual[ip] >= 2 {
			alive = append(alive, ip)
		} else {
			dead = append(dead, ip)
		}
	}
	if len(imposter) > 0 {
		logx.Debug("优选", "%s 丢弃 %d 个证书不符的冒充 IP（DNS 污染）", host, len(imposter))
	}
	// 先按“能不能真实拿到内容（质量）”排序，再按延迟——避免选中 403 假 IP
	sort.SliceStable(alive, func(i, j int) bool {
		if qual[alive[i]] != qual[alive[j]] {
			return qual[alive[i]] > qual[alive[j]]
		}
		return lat[alive[i]] < lat[alive[j]]
	})
	// 不可达的排到最后，仍保留可用性（TLS 探测偶尔误判）
	final := append(append([]string(nil), alive...), dead...)

	now := time.Now()
	r.mu.Lock()
	for ip, d := range lat {
		r.elapsed[key(host, ip)] = d
		h := r.health[key(host, ip)]
		if h == nil {
			h = &health{}
			r.health[key(host, ip)] = h
		}
		h.fails = 0
		h.cooldown = time.Time{}
		h.latency = d
	}
	for _, ip := range dead {
		h := r.health[key(host, ip)]
		if h == nil {
			h = &health{}
			r.health[key(host, ip)] = h
		}
		h.fails++
		h.cooldown = now.Add(time.Duration(30*(1<<uint(minInt(h.fails, 5)))) * time.Second)
	}
	prev := r.order[host]
	r.order[host] = final
	if len(final) > 0 {
		r.best[host] = final[0]
	}
	r.mu.Unlock()

	if len(alive) == 0 {
		logx.Warn("优选", "%s 的候选地址全部连不通，保留 %d 个备选", host, len(final))
		return
	}
	if !sameOrder(prev, final) {
		var parts []string
		for _, ip := range final[:minInt(len(final), 3)] {
			parts = append(parts, ip+fmtMs(lat[ip]))
		}
		logx.Info("优选", "%s → %s", host, strings.Join(parts, ", "))
	} else {
		logx.Debug("优选", "刷新 %s：%d 个候选，顺序未变", host, len(final))
	}
}

func fmtMs(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	return " " + itoa(int64(d/time.Millisecond)) + "ms"
}

func itoa(v int64) string {
	if v == 0 {
		return "0"
	}
	var b []byte
	neg := v < 0
	if neg {
		v = -v
	}
	for v > 0 {
		b = append([]byte{byte('0' + v%10)}, b...)
		v /= 10
	}
	if neg {
		return "-" + string(b)
	}
	return string(b)
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func sameOrder(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// orderedCandidates 合并内置提示、解析结果与缓存，去重保序
func (r *Resolver) orderedCandidates(host string, ips, ips6 []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(ips)+len(ips6)+4)
	add := func(ip string) {
		ip = strings.TrimSpace(ip)
		if ip == "" || seen[ip] {
			return
		}
		seen[ip] = true
		out = append(out, ip)
	}
	for _, ip := range config.BuiltinHints[host] {
		add(ip)
	}
	for _, ip := range ips {
		add(ip)
	}
	for _, ip := range ips6 {
		add(ip)
	}
	r.mu.Lock()
	for _, ip := range r.order[host] {
		add(ip)
	}
	r.mu.Unlock()
	return out
}

// measure 测一次可用性（带一次重试，抵抗网络波动导致的误判）。
// 返回 quality：2=真内容(2xx/3xx)，1=有 HTTP 响应但非 2xx/3xx，0=TLS 通但无响应。
// probe 一次测速的结果
type probe struct {
	dur      time.Duration
	quality  int
	ok       bool
	noSNI    bool
	imposter bool // 证书不属于该域名（DNS 污染指到的 CDN IP），永不能当候选
}

func (r *Resolver) measure(host, ip string, port int) probe {
	// 带域名 SNI 测一次；失败立刻改"无 SNI"测一次（应对 SNI 阻断）。
	if pb := r.measureOnce(host, ip, port, false); pb.ok || pb.imposter {
		return pb
	}
	pb := r.measureOnce(host, ip, port, true)
	if pb.ok {
		pb.noSNI = true
	}
	return pb
}

func (r *Resolver) measureOnce(host, ip string, port int, noSNI bool) probe {
	addr := net.JoinHostPort(ip, itoa(int64(port)))
	start := time.Now()
	conn, err := net.DialTimeout("tcp", addr, r.opts.SpeedTimeout)
	if err != nil {
		return probe{}
	}
	defer conn.Close()

	if port != 443 {
		return probe{dur: time.Since(start), quality: 1, ok: true}
	}
	// noSNI=false 时携带域名 SNI；true 时不发 SNI（ServerName 留空）
	cfg := &tls.Config{InsecureSkipVerify: true}
	if !noSNI {
		cfg.ServerName = host
	}
	tc := tls.Client(conn, cfg)
	_ = tc.SetDeadline(time.Now().Add(r.opts.SpeedTimeout))
	if err := tc.Handshake(); err != nil {
		return probe{}
	}
	// 证书必须是这个域名的（防 DNS 污染把域名指到别的站点）。
	// 注意：Fastly 的证书 SAN 里也有 github.com，此法拦不住它；
	// Fastly 那种靠下面的响应体辨认。
	if st := tc.ConnectionState(); len(st.PeerCertificates) > 0 {
		if err := st.PeerCertificates[0].VerifyHostname(host); err != nil {
			return probe{imposter: true}
		}
	}
	req := "GET / HTTP/1.1\r\nHost: " + host + "\r\nUser-Agent: Mozilla/5.0\r\nAccept: */*\r\nConnection: close\r\n\r\n"
	_ = tc.SetDeadline(time.Now().Add(r.opts.SpeedTimeout))
	if _, werr := tc.Write([]byte(req)); werr != nil {
		return probe{dur: time.Since(start), quality: 1, ok: true}
	}
	br := bufio.NewReader(tc)
	line, rerr := br.ReadString('\n')
	cost := time.Since(start)
	if rerr != nil {
		return probe{dur: cost, quality: 0, ok: true}
	}
	code := statusCode(line)
	// 认出"冒充 CDN"：DNS 污染会把域名指到 Fastly 等 CDN 的 IP，
	// 这类 IP 回一页 "Fastly error: unknown domain: xxx"（HTTP 500）——
	// 它的证书 SAN 里也可能带着域名（拦不住），只能靠页面内容认。认出就永久剔除。
	if code >= 400 {
		_ = tc.SetReadDeadline(time.Now().Add(800 * time.Millisecond))
		// 响应头在前面，正文在后面：循环读到 4KB 内找关键字
		seen := strings.ToLower(line)
		tmp := make([]byte, 1024)
		for i := 0; i < 8; i++ {
			bn, berr := br.Read(tmp)
			seen += strings.ToLower(string(tmp[:bn]))
			if strings.Contains(seen, "fastly error") {
				return probe{imposter: true}
			}
			if berr != nil {
				break
			}
		}
	}
	q := 1
	if code >= 200 && code < 400 {
		q = 2
	}
	return probe{dur: cost, quality: q, ok: true}
}

// statusCode 从 "HTTP/1.1 200 OK" 这样的状态行里取出状态码
func statusCode(line string) int {
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "HTTP/") {
		return 0
	}
	f := strings.Fields(line)
	if len(f) < 2 {
		return 0
	}
	if c, err := strconv.Atoi(f[1]); err == nil {
		return c
	}
	return 0
}

// wantIPv6 是否把 IPv6 候选取入
func (r *Resolver) wantIPv6() bool {
	r.mu.Lock()
	mode := strings.ToLower(r.opts.IPv6)
	r.mu.Unlock()
	switch mode {
	case "on", "true", "1", "启用":
		return true
	case "off", "false", "0", "禁用":
		return false
	}
	// auto：有 IPv6 出口才用
	return hasIPv6Egress()
}

var (
	v6mu      sync.Mutex
	v6ok      bool
	v6checked time.Time
)

func hasIPv6Egress() bool {
	v6mu.Lock()
	defer v6mu.Unlock()
	if !v6checked.IsZero() && time.Since(v6checked) < 10*time.Minute {
		return v6ok
	}
	v6checked = time.Now()
	v6ok = false
	addrs, err := net.InterfaceAddrs()
	if err == nil {
		for _, a := range addrs {
			if ipnet, ok := a.(*net.IPNet); ok && ipnet.IP.To4() == nil {
				ip := ipnet.IP
				// fe80:: 链路本地 / ::1 回环都不算 IPv6 出口（本机只有 fe80，没有公网 v6）
				if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
					continue
				}
				v6ok = true
				break
			}
		}
	}
	return v6ok
}

// NoteSuccess 记录一次成功转发
func (r *Resolver) NoteSuccess(host, ip string, d time.Duration) {
	host = normHost(host)
	r.mu.Lock()
	defer r.mu.Unlock()
	h := r.health[key(host, ip)]
	if h == nil {
		h = &health{}
		r.health[key(host, ip)] = h
	}
	h.fails = 0
	h.cooldown = time.Time{}
	if d > 0 {
		if h.latency <= 0 {
			h.latency = d
		} else {
			h.latency = (h.latency*3 + d) / 4
		}
		r.elapsed[key(host, ip)] = h.latency
	}
	if len(r.order[host]) > 0 {
		r.best[host] = ip
	}
}

// NoteFailure 记录一次失败并把该地址后移
func (r *Resolver) NoteFailure(host, ip, reason string) {
	host = normHost(host)
	r.mu.Lock()
	defer r.mu.Unlock()
	h := r.health[key(host, ip)]
	if h == nil {
		h = &health{}
		r.health[key(host, ip)] = h
	}
	h.fails = minInt(h.fails+1, 6)
	penalty := r.opts.RefreshInterval
	if penalty < 30*time.Second {
		penalty = 30 * time.Second
	}
	h.cooldown = time.Now().Add(penalty * time.Duration(1<<uint(minInt(h.fails-1, 4))))
	delete(r.elapsed, key(host, ip))
	order := r.order[host]
	for i, v := range order {
		if v == ip {
			order = append(order[:i], order[i+1:]...)
			order = append(order, ip)
			break
		}
	}
	r.order[host] = order
	if r.best[host] == ip {
		r.best[host] = ""
		if len(order) > 0 {
			r.best[host] = order[0]
		}
	}
	if reason != "" {
		logx.Warn("优选", "%s 的 %s 暂时不可用（%s），已换线", host, ip, reason)
	}
}

// Rows 生成界面展示用的行
func (r *Resolver) Rows(hosts []string) []Row {
	now := time.Now()
	rows := make([]Row, 0, len(hosts))
	for _, h := range hosts {
		host := normHost(h)
		r.mu.Lock()
		order := append([]string(nil), r.order[host]...)
		best := r.best[host]
		lat := time.Duration(0)
		if best != "" {
			lat = r.elapsed[key(host, best)]
		}
		state := "可用"
		if best != "" {
			if hh := r.health[key(host, best)]; hh != nil && hh.cooldown.After(now) {
				state = "冷却"
			}
		} else if len(order) == 0 {
			state = "待解析"
		}
		r.mu.Unlock()
		family := "IPv4"
		if strings.Contains(best, ":") {
			family = "IPv6"
		}
		ip := best
		if ip == "" {
			ip = "-"
		}
		rows = append(rows, Row{
			Host:       host,
			Best:       ip,
			LatencyMS:  int64(lat / time.Millisecond),
			Candidates: len(order),
			State:      state,
			Family:     family,
		})
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Host < rows[j].Host })
	return rows
}

// Start 启动后台定期优选
func (r *Resolver) Start(hosts func() []string, progress func(done, total int)) {
	r.once.Do(func() {
		r.wg.Add(1)
		go func() {
			defer r.wg.Done()
			time.Sleep(200 * time.Millisecond)
			for {
				select {
				case <-r.stop:
					return
				default:
				}
				list := hosts()
				total := len(list)
				// 先小并发预热用户最常访问的核心域名（网页与 API 等前若干项），
				// 避免一上来就几十个域名同时测速把带宽/连接数打满，反而拖慢真实请求。
				var mu sync.Mutex
				done := 0
				warm := func(batch []string, conc int) {
					if conc < 1 {
						conc = 1
					}
					var bwg sync.WaitGroup
					gate := make(chan struct{}, conc)
					for _, h := range batch {
						select {
						case <-r.stop:
							return
						default:
						}
						bwg.Add(1)
						go func(h string) {
							defer bwg.Done()
							gate <- struct{}{}
							defer func() { <-gate }()
							r.refresh(h)
							if progress != nil {
								mu.Lock()
								done++
								d := done
								mu.Unlock()
								progress(d, total)
							}
						}(h)
					}
					bwg.Wait()
				}
				coreN := 12
				if coreN > total {
					coreN = total
				}
				warm(list[:coreN], 3)
				if coreN < total {
					warm(list[coreN:], 3)
				}
				r.mu.Lock()
				interval := r.opts.RefreshInterval
				r.mu.Unlock()
				select {
				case <-r.stop:
					return
				case <-time.After(interval):
				}
			}
		}()
	})
}

// Stop 停止后台优选
func (r *Resolver) Stop() {
	select {
	case <-r.stop:
	default:
		close(r.stop)
	}
	r.wg.Wait()
}

// NeedSNIStrip 该 (host,ip) 是否需以"无 SNI"方式转发（测速时带域名 SNI 握手失败、无 SNI 成功）
func (r *Resolver) NeedSNIStrip(host, ip string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	h := r.health[key(host, ip)]
	return h != nil && h.sniNone
}

// MarkSNISplit 运行期发现该 (host,ip) 带域名 SNI 被重置、无 SNI 可用时，记录下来供后续直用
func (r *Resolver) MarkSNIStrip(host, ip string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	h := r.health[key(host, ip)]
	if h == nil {
		h = &health{}
		r.health[key(host, ip)] = h
	}
	h.sniNone = true
	h.cooldown = time.Time{} // 清冷却，允许继续用
}

// RefreshAsync 异步重新测速一个域名（同域名同时只跑一次）
func (r *Resolver) RefreshAsync(host string) {
	host = normHost(host)
	r.mu.Lock()
	if r.refreshing[host] {
		r.mu.Unlock()
		return
	}
	r.refreshing[host] = true
	r.mu.Unlock()
	go func() {
		defer func() {
			r.mu.Lock()
			delete(r.refreshing, host)
			r.mu.Unlock()
		}()
		r.refresh(host)
	}()
}

// SwitchLine 手动换线：把每个域名当前排首位的地址挪到末尾（立刻避开它），
// 解除所有冷却，并在后台重新测速一轮。返回被换掉的域名数。
func (r *Resolver) SwitchLine(hosts []string) int {
	r.mu.Lock()
	moved := 0
	now := time.Now()
	for _, h := range hosts {
		h = normHost(h)
		order := r.order[h]
		if len(order) == 0 {
			continue
		}
		// 解除冷却：让所有候选重新可用
		for _, ip := range order {
			if hh := r.health[key(h, ip)]; hh != nil {
				hh.cooldown = time.Time{}
				hh.fails = 0
			}
		}
		if len(order) > 1 {
			first := order[0]
			order = append(order[1:], first)
			r.order[h] = order
			r.best[h] = order[0]
			// 被换下的那条先冷一会儿，避免立刻又被选回来
			if hh := r.health[key(h, first)]; hh != nil {
				hh.cooldown = now.Add(60 * time.Second)
			}
			moved++
		}
	}
	r.mu.Unlock()

	// 后台重新测速，拿到最新排序
	for _, h := range hosts {
		r.RefreshAsync(h)
	}
	return moved
}
