package config

import (
	"regexp"
	"strings"
	"sync"
)

// AppMeta 软件元信息（关于页使用）
const (
	AppName    = "GHX 加速助手"
	AppVersion = "3.3.0"
	AppEdition = "Go 重写美化版"
	// 上游原项目（保留开源署名，本项目只是在其思路上重写与美化）
	UpstreamRepo   = "https://github.com/zsh-cn/ghx"
	UpstreamAuthor = "zsh-cn"
	UpstreamName   = "ghx · GitHub 访问加速工具"
	License        = "MIT"
	// 本版本仓库占位，可在设置里改写
	ThisRepo = "https://github.com/zsh-cn/ghx"
)

// 端口
const (
	HTTPSPort = 443
	HTTPPort  = 80
	SSHPort   = 22
	GITPort   = 9418
)

// HostEntry 一条需要接管的域名
type HostEntry struct {
	Host  string
	Group string
}

// GroupList 分组顺序
var GroupOrder = []string{"网页与 API", "静态资源", "下载与 Release", "包与容器", "Copilot"}

// Domains 需要接管的域名清单（取自上游 ghx 的默认清单）
var Domains = []HostEntry{
	{"github.com", "网页与 API"},
	{"www.github.com", "网页与 API"},
	{"api.github.com", "网页与 API"},
	{"uploads.github.com", "网页与 API"},
	{"gist.github.com", "网页与 API"},
	{"githubstatus.com", "网页与 API"},
	{"vscode-auth.github.com", "网页与 API"},
	{"alive.github.com", "网页与 API"},
	{"central.github.com", "网页与 API"},
	{"desktop.github.com", "网页与 API"},
	{"github.dev", "网页与 API"},
	{"github.githubassets.com", "静态资源"},
	{"collector.github.com", "静态资源"},
	{"avatars.githubusercontent.com", "静态资源"},
	{"camo.githubusercontent.com", "静态资源"},
	{"favicons.githubusercontent.com", "静态资源"},
	{"raw.githubusercontent.com", "静态资源"},
	{"gist.githubusercontent.com", "静态资源"},
	{"objects.githubusercontent.com", "静态资源"},
	{"media.githubusercontent.com", "静态资源"},
	{"user-images.githubusercontent.com", "静态资源"},
	{"private-user-images.githubusercontent.com", "静态资源"},
	{"release-assets.githubusercontent.com", "下载与 Release"},
	{"github-releases.githubusercontent.com", "下载与 Release"},
	{"github-registry-files.githubusercontent.com", "下载与 Release"},
	{"codeload.github.com", "下载与 Release"},
	{"github-cloud.s3.amazonaws.com", "下载与 Release"},
	{"github-production-release-asset-2e65be.s3.amazonaws.com", "下载与 Release"},
	{"github-production-user-asset-6210df.s3.amazonaws.com", "下载与 Release"},
	{"github-production-repository-file-5c1aeb.s3.amazonaws.com", "下载与 Release"},
	{"ghcr.io", "包与容器"},
	{"npm.pkg.github.com", "包与容器"},
	{"maven.pkg.github.com", "包与容器"},
	{"pipelines.actions.githubusercontent.com", "包与容器"},
	{"pkg-containers.githubusercontent.com", "包与容器"},
	{"api.githubcopilot.com", "Copilot"},
	{"copilot-proxy.githubusercontent.com", "Copilot"},
}

// 两个回环地址：
// raw.githubusercontent.com 等一批域名的证书和 github.com 是同一张 Fastly 证书
// （SAN 里同时有 github.com 和 *.githubusercontent.com）。如果它们都指向 127.0.0.1，
// Chrome 会把 github.com 的请求做 HTTP/2 连接合并、复用到那条已经连到 Fastly 的连接上，
// Fastly 不认 github.com，于是回 "Fastly error: unknown domain: github.com"。
// 把这一批单独指到 127.0.0.2（不同 IP → 不会合并），问题消失。
const (
	LoopbackMain = "127.0.0.1"
	LoopbackAlt  = "127.0.0.2"
)

// AltLoopbackHosts 使用第二回环地址的域名（与 github.com 共用 Fastly 证书的那一批）
var AltLoopbackHosts = map[string]bool{
	"vscode-auth.github.com":                      true,
	"desktop.github.com":                          true,
	"avatars.githubusercontent.com":               true,
	"camo.githubusercontent.com":                  true,
	"favicons.githubusercontent.com":              true,
	"raw.githubusercontent.com":                   true,
	"gist.githubusercontent.com":                  true,
	"objects.githubusercontent.com":               true,
	"media.githubusercontent.com":                 true,
	"user-images.githubusercontent.com":           true,
	"private-user-images.githubusercontent.com":   true,
	"release-assets.githubusercontent.com":        true,
	"github-releases.githubusercontent.com":       true,
	"github-registry-files.githubusercontent.com": true,
	"pkg-containers.githubusercontent.com":        true,
}

// altLoopbackOff 运行期禁用第二回环（127.0.0.2:443 绑不上时退回老行为）
var altLoopbackOff bool

// DisableAltLoopback 退回统一 127.0.0.1（127.0.0.2 监听失败时调用）
func DisableAltLoopback() { altLoopbackOff = true }

// LoopbackFor 该域名在 hosts 里应指向的回环地址
func LoopbackFor(host string) string {
	if altLoopbackOff {
		return LoopbackMain
	}
	h := strings.ToLower(host)
	if AltLoopbackHosts[h] || strings.HasSuffix(h, ".githubusercontent.com") {
		return LoopbackAlt
	}
	return LoopbackMain
}

// HostsForWrite hosts 写入时使用的精确域名（不含通配）
func HostsForWrite() []string {
	out := make([]string, 0, len(Domains))
	for _, d := range Domains {
		out = append(out, d.Host)
	}
	return out
}

// Wildcards 通配域名：即使被解析到本机，也按需接管
var Wildcards = []string{
	"*.github.com",
	"*.githubusercontent.com",
	"*.githubassets.com",
	"*.github.io",
	"*.githubapp.com",
	"*.githubcopilot.com",
	"*.app.github.dev",
}

var (
	wildOnce sync.Once
	wildRe   []*regexp.Regexp
)

// Match 判断域名是否在加速范围内（精确或通配）
func Match(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if host == "" {
		return false
	}
	wildOnce.Do(func() {
		for _, w := range Wildcards {
			esc := regexp.QuoteMeta(w)
			esc = strings.ReplaceAll(esc, `\*`, `[^.]*`)
			re, err := regexp.Compile("^" + esc + "$")
			if err == nil {
				wildRe = append(wildRe, re)
			}
		}
	})
	for _, d := range Domains {
		if d.Host == host {
			return true
		}
	}
	for _, re := range wildRe {
		if re.MatchString(host) {
			return true
		}
	}
	return false
}

// BuiltinHints 内置候选地址，解析失败时兜底
var BuiltinHints = map[string][]string{
	"github.com":                                  {"20.205.243.166", "20.27.177.113", "20.200.245.247", "20.233.83.145", "20.201.28.151", "140.82.112.3", "140.82.113.3", "140.82.114.3", "140.82.121.3"},
	"www.github.com":                              {"140.82.112.3", "140.82.113.3", "140.82.114.3", "20.205.243.166", "20.27.177.113"},
	"api.github.com":                              {"140.82.112.5", "140.82.113.5", "140.82.114.5", "20.205.243.168", "20.27.177.116", "20.200.245.245"},
	"codeload.github.com":                         {"140.82.112.9", "140.82.113.9", "140.82.114.9", "20.205.243.165", "20.27.177.114"},
	"gist.github.com":                             {"140.82.112.3", "140.82.113.3", "20.205.243.166", "20.27.177.113"},
	"github.githubassets.com":                     {"185.199.108.154", "185.199.109.154", "185.199.110.154", "185.199.111.154"},
	"raw.githubusercontent.com":                   {"185.199.108.133", "185.199.109.133", "185.199.110.133", "185.199.111.133"},
	"objects.githubusercontent.com":               {"185.199.108.133", "185.199.109.133", "185.199.110.133", "185.199.111.133"},
	"release-assets.githubusercontent.com":        {"185.199.108.133", "185.199.109.133", "185.199.110.133", "185.199.111.133"},
	"avatars.githubusercontent.com":               {"185.199.108.133", "185.199.109.133", "185.199.110.133", "185.199.111.133"},
	"camo.githubusercontent.com":                  {"185.199.108.133", "185.199.109.133", "185.199.110.133", "185.199.111.133"},
	"user-images.githubusercontent.com":           {"185.199.108.133", "185.199.109.133", "185.199.110.133", "185.199.111.133"},
	"media.githubusercontent.com":                 {"185.199.108.133", "185.199.109.133", "185.199.110.133", "185.199.111.133"},
	"gist.githubusercontent.com":                  {"185.199.108.133", "185.199.109.133", "185.199.110.133", "185.199.111.133"},
	"private-user-images.githubusercontent.com":   {"185.199.108.133", "185.199.109.133", "185.199.110.133", "185.199.111.133"},
	"github-releases.githubusercontent.com":       {"185.199.108.133", "185.199.109.133", "185.199.110.133", "185.199.111.133"},
	"github-registry-files.githubusercontent.com": {"185.199.108.133", "185.199.109.133", "185.199.110.133", "185.199.111.133"},
	"github-cloud.s3.amazonaws.com":               {"52.216.0.0"},
	"ghcr.io":                                     {"140.82.112.33", "140.82.113.33"},
}

// DefaultDNSServers 默认解析服务（DoH 优先，UDP 兜底）
var DefaultDNSServers = []string{
	"https://doh.pub/dns-query",
	"https://dns.alidns.com/dns-query",
	"223.5.5.5",
	"119.29.29.29",
	"114.114.114.114",
}

// CoreDomain 默认首选测速域名
const CoreDomain = "github.com"
