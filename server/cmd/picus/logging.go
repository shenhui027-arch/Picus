package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"gopkg.in/natefinch/lumberjack.v2"

	"picus/internal/config"
	"picus/internal/redact"
	"picus/internal/skillclient"
)

func secretLogField(key string) bool {
	switch strings.ToLower(key) {
	case "cookie", "set-cookie", "authorization", "proxy-authorization":
		return true
	}
	return skillclient.MaskConfigValue(key, "") != ""
}

func jsonLogger(dst io.Writer, level slog.Level) *slog.Logger {
	return slog.New(slog.NewJSONHandler(dst, &slog.HandlerOptions{
		Level: level,
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			for _, name := range groups {
				if secretLogField(name) {
					return slog.String(a.Key, redact.Placeholder)
				}
			}
			if secretLogField(a.Key) {
				return slog.String(a.Key, redact.Placeholder)
			}
			switch a.Value.Kind() {
			case slog.KindString:
				a.Value = slog.StringValue(redact.EvidenceText(a.Value.String()))
			case slog.KindAny:
				switch value := a.Value.Any().(type) {
				case slog.Level:
					return a
				case error:
					return slog.String(a.Key, redact.EvidenceText(value.Error()))
				}
				// Keep structured diagnostics as JSON unless a field must be masked.
				if raw, err := json.Marshal(a.Value.Any()); err == nil {
					if masked, count := redact.String(string(raw)); count > 0 {
						if json.Valid([]byte(masked)) {
							return slog.Any(a.Key, json.RawMessage(masked))
						}
						return slog.String(a.Key, masked)
					}
				}
			}
			return a
		},
	}))
}

func platformLogger(cfg config.Logging) (*slog.Logger, func(), error) {
	var level slog.Level
	if err := level.UnmarshalText([]byte(cfg.Level)); err != nil {
		return nil, nil, err
	}
	f := cfg.File
	if !f.Enabled {
		return jsonLogger(os.Stdout, level), func() {}, nil
	}
	if err := os.MkdirAll(f.Directory, 0700); err != nil {
		return nil, nil, err
	}
	name := filepath.Join(f.Directory, "picus.log")
	// Never follow an existing link or inherit permissive modes on rotation.
	for _, path := range []string{f.Directory, name} {
		info, err := os.Lstat(path)
		if path == name && errors.Is(err, os.ErrNotExist) {
			break
		}
		if err != nil {
			return nil, nil, err
		}
		if (path == name && !info.Mode().IsRegular()) || (path == f.Directory && !info.IsDir()) ||
			(runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
			return nil, nil, fmt.Errorf("日志路径类型或权限不安全：%s（目录 0700，普通文件 0600）", path)
		}
	}
	sink := &lumberjack.Logger{
		Filename: name, MaxSize: f.MaxSizeMB, MaxAge: f.MaxAgeDays, MaxBackups: f.MaxBackups, Compress: f.Compress,
	}
	// slog discards handler errors. Verify the file can be opened before starting the server.
	if _, err := sink.Write(nil); err != nil {
		return nil, nil, err
	}
	return jsonLogger(fileOutput{sink}, level), func() { _ = sink.Close() }, nil
}

type fileOutput struct{ file io.Writer }

// Do not silently lose a record on a full disk or a failed rotation.
func (w fileOutput) Write(record []byte) (int, error) {
	if n, err := w.file.Write(record); err == nil {
		return n, nil
	}
	return os.Stderr.Write(record)
}
