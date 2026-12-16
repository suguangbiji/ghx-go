package dnsx

import (
	"bytes"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"math/rand"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"ghx/internal/logx"
)

const qTypeA = 1
const qTypeAAAA = 28

// Resolver 多来源解析器（DoH 优先 + UDP 兜底），带内存缓存
type Resolver struct {
	mu      sync.Mutex
	servers []string
	cache   map[string]*cacheItem
	flight  map[string]*flight
	client  *http.Client
}

type cacheItem struct {
	ips    []string
	expire time.Time
}

type flight struct {
	done chan struct{}
	ips  []string
}

// New 创建解析器
func New(servers []string) *Resolver {
	return &Resolver{
		servers: append([]string(nil), servers...),
		cache:   map[string]*cacheItem{},
		flight:  map[string]*flight{},
		client: &http.Client{
			Timeout: 6 * time.Second,
			Transport: &http.Transport{
				TLSClientConfig:     &tls.Config{InsecureSkipVerify: true},
				ForceAttemptHTTP2:   false,
				MaxIdleConnsPerHost: 4,
				IdleConnTimeout:     55 * time.Second,
			},
		},
	}
}

// SetServers 更新解析服务列表
func (r *Resolver) SetServers(servers []string) {
	r.mu.Lock()
	r.servers = append([]string(nil), servers...)
	r.cache = map[string]*cacheItem{}
	r.mu.Unlock()
}

// Invalidate 清掉某个域名的缓存
func (r *Resolver) Invalidate(host string) {
	r.mu.Lock()
	delete(r.cache, host)
	r.mu.Unlock()
}

// Lookup 解析域名（返回 A 记录，可选 AAAA）
func (r *Resolver) Lookup(host string, want6 bool) ([]string, error) {
	host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if host == "" {
		return nil, errors.New("空域名")
	}
	key := host
	if want6 {
		key += "|6"
	}
	r.mu.Lock()
	if it, ok := r.cache[key]; ok && time.Now().Before(it.expire) {
		ips := append([]string(nil), it.ips...)
		r.mu.Unlock()
		return ips, nil
	}
	if f, ok := r.flight[key]; ok {
		r.mu.Unlock()
		<-f.done
		return append([]string(nil), f.ips...), nil
	}
	f := &flight{done: make(chan struct{})}
	r.flight[key] = f
	servers := append([]string(nil), r.servers...)
	r.mu.Unlock()

	ips := r.query(host, want6, servers)

	r.mu.Lock()
	f.ips = ips
	close(f.done)
	delete(r.flight, key)
	if len(ips) > 0 {
		r.cache[key] = &cacheItem{ips: ips, expire: time.Now().Add(5 * time.Minute)}
	}
	if len(r.cache) > 4096 {
		r.cache = map[string]*cacheItem{}
	}
	r.mu.Unlock()

	if len(ips) == 0 {
		return nil, errors.New("没解析到地址")
	}
	return ips, nil
}

// query 并发向多个服务查询，先到先用，凑满即止
func (r *Resolver) query(host string, want6 bool, servers []string) []string {
	if len(servers) == 0 {
		return nil
	}
	type result struct {
		ips []string
	}
	ch := make(chan result, len(servers))
	for _, s := range servers {
		srv := s
		go func() {
			ips := r.queryOne(srv, host, want6)
			ch <- result{ips: ips}
		}()
	}
	var merged []string
	seen := map[string]bool{}
	deadline := time.After(6 * time.Second)
	for i := 0; i < len(servers); i++ {
		select {
		case res := <-ch:
			for _, ip := range res.ips {
				if !seen[ip] {
					seen[ip] = true
					merged = append(merged, ip)
				}
			}
			if len(merged) >= 4 {
				return merged
			}
		case <-deadline:
			return merged
		}
	}
	return merged
}

func (r *Resolver) queryOne(server, host string, want6 bool) []string {
	if strings.HasPrefix(server, "https://") {
		return r.doh(server, host, want6)
	}
	return r.udp(server, host, want6)
}

func (r *Resolver) doh(endpoint, host string, want6 bool) []string {
	q := buildQuery(rand.Uint32()&0xffff, host, want6)
	req, err := http.NewRequest("POST", endpoint, bytes.NewReader(q))
	if err != nil {
		return nil
	}
	req.Header.Set("Content-Type", "application/dns-message")
	req.Header.Set("Accept", "application/dns-message")
	resp, err := r.client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16384))
	if err != nil {
		return nil
	}
	return parseAnswers(data)
}

func (r *Resolver) udp(server, host string, want6 bool) []string {
	addr := server
	if !strings.Contains(addr, ":") {
		addr += ":53"
	}
	c, err := net.DialTimeout("udp", addr, 3*time.Second)
	if err != nil {
		return nil
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	q := buildQuery(rand.Uint32()&0xffff, host, want6)
	if _, err := c.Write(q); err != nil {
		return nil
	}
	buf := make([]byte, 4096)
	n, err := c.Read(buf)
	if err != nil {
		return nil
	}
	return parseAnswers(buf[:n])
}

func buildQuery(id uint32, host string, want6 bool) []byte {
	b := make([]byte, 0, 64)
	b = binary.BigEndian.AppendUint16(b, uint16(id))
	b = append(b, 0x01, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0)
	for _, label := range strings.Split(host, ".") {
		if label == "" {
			continue
		}
		if len(label) > 63 {
			label = label[:63]
		}
		b = append(b, byte(len(label)))
		b = append(b, label...)
	}
	b = append(b, 0x00)
	if want6 {
		b = binary.BigEndian.AppendUint16(b, qTypeAAAA)
	} else {
		b = binary.BigEndian.AppendUint16(b, qTypeA)
	}
	b = binary.BigEndian.AppendUint16(b, 1)
	return b
}

func parseAnswers(msg []byte) []string {
	if len(msg) < 12 {
		return nil
	}
	qd := int(binary.BigEndian.Uint16(msg[4:6]))
	an := int(binary.BigEndian.Uint16(msg[6:8]))
	i := 12
	for k := 0; k < qd; k++ {
		var ok bool
		i, ok = skipName(msg, i)
		if !ok || i+4 > len(msg) {
			return nil
		}
		i += 4
	}
	var ips []string
	for k := 0; k < an; k++ {
		var ok bool
		i, ok = skipName(msg, i)
		if !ok || i+10 > len(msg) {
			break
		}
		typ := binary.BigEndian.Uint16(msg[i : i+2])
		rdlen := int(binary.BigEndian.Uint16(msg[i+8 : i+10]))
		i += 10
		if i+rdlen > len(msg) {
			break
		}
		switch {
		case typ == 1 && rdlen == 4:
			ips = append(ips, net.IP(msg[i:i+4]).String())
		case typ == 28 && rdlen == 16:
			ip := net.IP(msg[i : i+16])
			if isUsableV6(ip) {
				ips = append(ips, ip.String())
			}
		}
		i += rdlen
	}
	return ips
}

func isUsableV6(ip net.IP) bool {
	if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsMulticast() {
		return false
	}
	// GitHub 的 IPv6 段能连就先留着，其它常见不可达段过滤掉
	return len(ip.To16()) == 16
}

func skipName(msg []byte, i int) (int, bool) {
	steps := 0
	for {
		if i >= len(msg) || steps > 128 {
			return i, false
		}
		l := int(msg[i])
		if l == 0 {
			return i + 1, true
		}
		if l&0xC0 == 0xC0 {
			if i+2 > len(msg) {
				return i, false
			}
			return i + 2, true
		}
		i += l + 1
		steps++
	}
}

// log 解析失败提示（供上层调用）
func LogMiss(host string, err error) {
	logx.Debug("DNS", "解析 %s 失败：%v", host, err)
}