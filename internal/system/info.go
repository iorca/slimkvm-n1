// Package system 提供运行时元信息（版本、启动时间、平台、主机名）。
package system

import (
	"os"
	"runtime"
	"time"
)

// Version 由 ldflags 在构建时注入；默认 "dev"。
var Version = "dev"

// Commit 由 ldflags 注入。
var Commit = ""

// BuildTime 由 ldflags 注入。
var BuildTime = ""

var startedAt = time.Now()

// Info 返回当前进程与平台信息。
func Info() map[string]any {
	host, _ := os.Hostname()
	return map[string]any{
		"name":       "SlimKVM",
		"version":    Version,
		"commit":     Commit,
		"build_time": BuildTime,
		"go":         runtime.Version(),
		"os":         runtime.GOOS,
		"arch":       runtime.GOARCH,
		"hostname":   host,
		"started_at": startedAt.Unix(),
		"uptime_sec": int64(time.Since(startedAt).Seconds()),
		"pid":        os.Getpid(),
	}
}
