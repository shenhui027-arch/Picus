package config

import (
	"os"
	"path"
)

type Logging struct {
	Level string  `yaml:"level"`
	File  LogFile `yaml:"file"`
}

type LogFile struct {
	Enabled    bool   `yaml:"enabled"`
	Directory  string `yaml:"directory"`
	MaxSizeMB  int    `yaml:"max_size_mb"`
	MaxBackups int    `yaml:"max_backups"`
	MaxAgeDays int    `yaml:"max_age_days"`
	Compress   bool   `yaml:"compress"`
}

// A single location per deployment lets operators find the same logs via the CLI and on disk.
func logDirectory() string {
	if home := os.Getenv("PICUS_NATIVE_HOME"); home != "" {
		return path.Join(home, "logs/picus")
	}
	return "/var/log/picus"
}

func defaultLogging() Logging {
	return Logging{Level: "info", File: LogFile{
		Directory: logDirectory(), MaxSizeMB: 50, MaxBackups: 3, MaxAgeDays: 14, Compress: true,
	}}
}

func (l Logging) check(bad func(string, ...any)) {
	switch l.Level {
	case "debug", "info", "warn", "error":
	default:
		bad("logging.level 必须是 debug、info、warn 或 error")
	}
	if want := logDirectory(); l.File.Directory != want || !path.IsAbs(want) {
		bad("logging.file.directory 请使用当前安装的日志目录 %s", want)
	}
	if n := l.File.MaxSizeMB; n < 1 || n > 1024 {
		bad("logging.file.max_size_mb 必须在 1 到 1024 之间")
	}
	if n := l.File.MaxBackups; n < 1 || n > 100 {
		bad("logging.file.max_backups 必须在 1 到 100 之间")
	}
	if n := l.File.MaxAgeDays; n < 1 || n > 3650 {
		bad("logging.file.max_age_days 必须在 1 到 3650 之间")
	}
}
