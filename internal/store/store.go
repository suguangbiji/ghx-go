package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// 数据都放在 exe 同目录的「数据」文件夹，不写 C 盘用户目录
var (
	mu      sync.Mutex
	dataDir string
)

// SetDir 由 main 启动时注入（exe 所在目录 / 数据）
func SetDir(dir string) {
	mu.Lock()
	dataDir = dir
	mu.Unlock()
	_ = os.MkdirAll(dir, 0o755)
}

// Dir 返回数据目录
func Dir() string {
	mu.Lock()
	defer mu.Unlock()
	return dataDir
}

// Path 数据目录内文件路径
func Path(name string) string {
	return filepath.Join(Dir(), name)
}

// LoadJSON 读取 json 到 v，不存在或出错返回 false
func LoadJSON(name string, v any) bool {
	mu.Lock()
	p := filepath.Join(dataDir, name)
	mu.Unlock()
	raw, err := os.ReadFile(p)
	if err != nil || len(raw) == 0 {
		return false
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return false
	}
	return true
}

// SaveJSON 原子写 json
func SaveJSON(name string, v any) error {
	mu.Lock()
	defer mu.Unlock()
	if dataDir == "" {
		return os.ErrInvalid
	}
	_ = os.MkdirAll(dataDir, 0o755)
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(dataDir, name+".tmp")
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dataDir, name))
}

// Usage 累计用量（按天，保留最近 30 天）
type Usage struct {
	Days map[string]DayUsage `json:"days"`
}

type DayUsage struct {
	Conns     int64 `json:"conns"`
	BytesUp   int64 `json:"bytesUp"`
	BytesDown int64 `json:"bytesDown"`
	UptimeSec int64 `json:"uptimeSec"`
}

// AddUptime 累计加速时长（秒）
func (u *Usage) AddUptime(sec int64) {
	if u.Days == nil {
		u.Days = map[string]DayUsage{}
	}
	k := dayKey()
	d := u.Days[k]
	d.UptimeSec += sec
	u.Days[k] = d
	cutoff := time.Now().AddDate(0, 0, -30).Format("2006-01-02")
	for key := range u.Days {
		if key < cutoff {
			delete(u.Days, key)
		}
	}
}

// TotalUptime 累计时长
func (u *Usage) TotalUptime() int64 {
	var t int64
	for _, d := range u.Days {
		t += d.UptimeSec
	}
	return t
}

func NewUsage() *Usage {
	return &Usage{Days: map[string]DayUsage{}}
}

func dayKey() string { return time.Now().Format("2006-01-02") }

func (u *Usage) Add(conns, up, down int64) {
	if u.Days == nil {
		u.Days = map[string]DayUsage{}
	}
	k := dayKey()
	d := u.Days[k]
	d.Conns += conns
	d.BytesUp += up
	d.BytesDown += down
	u.Days[k] = d
	// 清理 30 天前的记录
	cutoff := time.Now().AddDate(0, 0, -30).Format("2006-01-02")
	for key := range u.Days {
		if key < cutoff {
			delete(u.Days, key)
		}
	}
}

func (u *Usage) Total() (conns, up, down int64) {
	for _, d := range u.Days {
		conns += d.Conns
		up += d.BytesUp
		down += d.BytesDown
	}
	return
}

// LoadUsage 读取或新建
func LoadUsage() *Usage {
	u := NewUsage()
	if !LoadJSON("usage.json", u) || u.Days == nil {
		return NewUsage()
	}
	return u
}
