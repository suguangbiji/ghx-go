package logx

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Level 日志级别
var Level = "Info"

var order = map[string]int{"Trace": 0, "Debug": 1, "Info": 2, "Warn": 3, "Error": 4}

// Entry 一条日志
type Entry struct {
	Time  string `json:"time"`
	Level string `json:"level"`
	Text  string `json:"text"`
	Tag   string `json:"tag"`
}

var (
	mu       sync.Mutex
	ring     []Entry
	ringMax  = 800
	logDir   string
	logFile  *os.File
	onChange func(Entry)
)

// Init 初始化日志目录与文件（保留最近 30 天）
func Init(dir string) {
	mu.Lock()
	defer mu.Unlock()
	logDir = dir
	_ = os.MkdirAll(dir, 0o755)
	path := filepath.Join(dir, "ghx.log")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err == nil {
		logFile = f
	}
	cleanup(dir, 30)
}

// OnChange 订阅新日志（UI 实时推送）
func OnChange(fn func(Entry)) {
	mu.Lock()
	defer mu.Unlock()
	onChange = fn
}

func cleanup(dir string, days int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := time.Now().AddDate(0, 0, -days)
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, "ghx-") || !strings.HasSuffix(name, ".log") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}

func write(level, tag, text string) {
	if order[level] < order[Level] {
		return
	}
	e := Entry{Time: time.Now().Format("15:04:05"), Level: level, Text: text, Tag: tag}
	mu.Lock()
	ring = append(ring, e)
	if len(ring) > ringMax {
		ring = ring[len(ring)-ringMax:]
	}
	if logFile != nil {
		fmt.Fprintf(logFile, "%s [%s] %s %s\n", time.Now().Format("2006-01-02 15:04:05"), level, tag, text)
	}
	fn := onChange
	mu.Unlock()
	if fn != nil {
		fn(e)
	}
}

// Trace / Debug / Info / Warn / Error 写日志
func Trace(tag, format string, args ...any) { write("Trace", tag, fmt.Sprintf(format, args...)) }
func Debug(tag, format string, args ...any) { write("Debug", tag, fmt.Sprintf(format, args...)) }
func Info(tag, format string, args ...any)  { write("Info", tag, fmt.Sprintf(format, args...)) }
func Warn(tag, format string, args ...any)  { write("Warn", tag, fmt.Sprintf(format, args...)) }
func Error(tag, format string, args ...any) { write("Error", tag, fmt.Sprintf(format, args...)) }

// Snapshot 取最近日志（新→旧，取后反转）
func Snapshot(limit int) []Entry {
	mu.Lock()
	defer mu.Unlock()
	if limit <= 0 || limit > len(ring) {
		limit = len(ring)
	}
	out := make([]Entry, limit)
	copy(out, ring[len(ring)-limit:])
	return out
}

// Close 关闭日志文件
func Close() {
	mu.Lock()
	defer mu.Unlock()
	if logFile != nil {
		_ = logFile.Close()
		logFile = nil
	}
	sort.SliceStable(ring, func(i, j int) bool { return false })
}