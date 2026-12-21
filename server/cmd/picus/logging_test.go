package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"picus/internal/config"
)

func TestLogSecretMasking(t *testing.T) {
	var b bytes.Buffer
	log := jsonLogger(&b, slog.LevelWarn)
	log.Info("below threshold")
	log.Warn("password=sensitive-value", "api_key", "sensitive-value", "error", errors.New("postgres://alice:sensitive-value@db/test"), "summary", map[string]string{"password": "sensitive-value"}, "count", 3, "Authorization", "sensitive-value", slog.Group("credentials", "value", "sensitive-value"))
	var record map[string]any
	if err := json.Unmarshal(b.Bytes(), &record); err != nil || strings.Contains(b.String(), "sensitive-value") || record["count"] != float64(3) || record["level"] != "WARN" {
		t.Fatalf("unmasked or malformed JSON record %q: %v", b.String(), err)
	}
}

func TestPlatformFileLog(t *testing.T) {
	cfg := config.Defaults().Logging
	cfg.File.Directory = filepath.Join(t.TempDir(), "picus")
	_, closeLog, err := platformLogger(cfg)
	if err != nil {
		t.Fatal(err)
	}
	closeLog()
	if _, err := os.Stat(cfg.File.Directory); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("default logger touched disk: %v", err)
	}
	cfg.File.Enabled = true
	cfg.File.MaxSizeMB = 1
	cfg.File.MaxBackups = 1
	dir := cfg.File.Directory
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	// Seed one expired archive and a full file; the next write must rotate before appending.
	write("picus-2020-01-02T03-04-05.000.log", []byte("old"))
	payload := bytes.Repeat([]byte("x"), 1<<20)
	write("picus.log", payload)
	log, closeLog, err := platformLogger(cfg)
	if err != nil {
		t.Fatal(err)
	}
	log.Info("after rotation")
	closeLog()
	file := filepath.Join(dir, "picus.log")
	rec, err := os.ReadFile(file)
	if err != nil || !json.Valid(rec) || !bytes.Contains(rec, []byte("after rotation")) {
		t.Fatalf("active log: %v, size %d", err, len(rec))
	}
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("log permissions %v: %v", info, err)
		}
	}
	// lumberjack compresses archives asynchronously.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		archives, _ := filepath.Glob(filepath.Join(dir, "picus-*.log*"))
		if len(archives) == 1 && strings.HasSuffix(archives[0], ".gz") {
			f, err := os.Open(archives[0])
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			z, err := gzip.NewReader(f)
			if err != nil {
				t.Fatal(err)
			}
			defer z.Close()
			got, err := io.ReadAll(z)
			if err != nil || !bytes.Equal(got, payload) {
				t.Fatalf("archive: %v, %d bytes", err, len(got))
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("rotation/compression did not converge")
}

func TestLogRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Defaults().Logging
	cfg.File.Directory = filepath.Join(dir, "log")
	cfg.File.Enabled = true
	if err := os.Mkdir(cfg.File.Directory, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "unrelated"), filepath.Join(cfg.File.Directory, "picus.log")); err != nil {
		t.Skip(err)
	}
	if _, closeLog, err := platformLogger(cfg); err == nil {
		closeLog()
		t.Fatal("accepted log symlink")
	}
}
