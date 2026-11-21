package amconfig

import (
	"context"
	"crypto/md5"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"picus/internal/alertmanager"
	"picus/internal/catalog"
)

type RuntimeState string

const (
	RuntimeInSync      RuntimeState = "in_sync"
	RuntimeDrifted     RuntimeState = "drifted"
	RuntimeUnconfirmed RuntimeState = "unconfirmed"
)

// RuntimeCheck exposes only fixed states and reason codes.
type RuntimeCheck struct {
	Mode   string       `json:"mode"`
	State  RuntimeState `json:"state"`
	Reason string       `json:"reason,omitempty"`
	At     string       `json:"at"`
}

type driftResult struct {
	State       string   `json:"state"`
	Differences []string `json:"differences"`
	Message     string   `json:"message"`
	managed     *bool    // nil when ownership was not checked or could not be read
}

type startupCheck struct {
	RuntimeCheck
	Attempts int  `json:"attempts"`
	Done     bool `json:"done"` // no more retries will run
}

// inspect reads the running configuration once for both the semantic drift and runtime checks.
func (s *Service) inspect(ctx context.Context, mode string) (drift driftResult, check RuntimeCheck) {
	check = RuntimeCheck{Mode: mode, State: RuntimeUnconfirmed}
	defer func() { check.At = time.Now().UTC().Format(time.RFC3339) }()
	if mode == "none" {
		check.Reason = "not_configured"
		return driftResult{State: "not_configured"}, check
	}

	drift, generated, reason := s.inspectDrift(ctx, mode)
	if mode == "external" {
		check.Reason = "external"
		return drift, check
	}
	drift.managed = s.inspectOwnership(ctx)
	if drift.managed != nil && !*drift.managed {
		check.State, check.Reason = RuntimeDrifted, "unmanaged"
		return drift, check
	}

	switch drift.State {
	case "in_sync":
		hash, err := s.runningConfigHash(ctx)
		switch {
		case err != nil:
			s.log.Warn("无法读取 Alertmanager 运行配置哈希", "error", err)
			check.Reason = "hash_unreadable"
		case hash != configHash(generatedHeader+generated):
			check.State, check.Reason = RuntimeDrifted, "secrets_differ"
		default:
			check.State = RuntimeInSync
		}
	case "drifted":
		check.State = RuntimeDrifted
	default:
		check.Reason = reason
	}
	return drift, check
}

func (s *Service) inspectDrift(ctx context.Context, mode string) (driftResult, string, string) {
	drift := driftResult{State: "unreadable", Differences: []string{}}
	running, err := s.runningConfig(ctx)
	if err != nil {
		drift.Message = "无法读取 Alertmanager 的运行配置"
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			drift.Message = "读取 Alertmanager 运行配置超时"
		case errors.Is(err, alertmanager.ErrNotConfigured):
			drift.Message = "未设置 Alertmanager 数据源"
		}
		s.log.Warn("无法读取 Alertmanager 的运行配置", "error", err)
		return drift, "", "unreachable"
	}
	in, err := s.generateInput(ctx, mode, nil)
	if err != nil {
		drift.State, drift.Message = "generate_failed", "生成 Alertmanager 配置失败"
		var failure *catalog.PublishError
		if errors.As(err, &failure) && failure.Code == codePrefix+"public_url_missing" {
			drift.Message = "未设置 Picus 公开访问地址"
		} else {
			s.log.Warn("读取生成 Alertmanager 配置所需的数据失败", "error", err)
		}
		return drift, "", "generate_failed"
	}
	generated, err := Generate(in)
	if err != nil {
		s.log.Warn("生成 Alertmanager 配置失败", "error", err)
		drift.State, drift.Message = "generate_failed", "生成 Alertmanager 配置失败"
		return drift, "", "generate_failed"
	}
	equal, diffs, err := Equivalent(generated, running)
	if err != nil {
		s.log.Warn("无法校验 Alertmanager 返回的运行配置", "error", err)
		drift.Message = "无法校验 Alertmanager 返回的运行配置"
		return drift, "", "unreadable"
	}
	if equal {
		drift.State = "in_sync"
		return drift, generated, ""
	}
	drift.State, drift.Differences = "drifted", diffs[:min(len(diffs), 20)]
	return drift, "", ""
}

func (s *Service) inspectOwnership(ctx context.Context) *bool {
	raw, err := os.ReadFile(s.configPath())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		s.log.Warn("无法读取 Alertmanager 配置文件", "error", err)
		return nil
	}
	owned, err := s.managed(ctx, raw)
	if err != nil {
		s.log.Warn("无法确认 Alertmanager 配置接管状态", "error", err)
		return nil
	}
	return &owned
}

// Alertmanager v0.28.1 exports the low 48 little-endian bits of the file's MD5 digest.
func configHash(content string) float64 {
	digest := md5.Sum([]byte(content))
	return float64(binary.LittleEndian.Uint64(digest[:8]) & ((1 << 48) - 1))
}

func (s *Service) runningConfigHash(ctx context.Context) (float64, error) {
	addresses := s.am.Addresses()
	if len(addresses) == 0 {
		return 0, alertmanager.ErrNotConfigured
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, addresses[0].URL+"/metrics", nil)
	if err != nil {
		return 0, err
	}
	if addresses[0].AuthHeader != "" {
		req.Header.Set("Authorization", addresses[0].AuthHeader)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("读取 Alertmanager 指标失败（HTTP %d）", resp.StatusCode)
	}
	const maxMetrics = 4 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxMetrics+1))
	if err != nil {
		return 0, err
	}
	if len(raw) > maxMetrics {
		return 0, errors.New("Alertmanager 指标超过大小限制")
	}
	return parseConfigHash(string(raw))
}

func parseConfigHash(metrics string) (float64, error) {
	for line := range strings.SplitSeq(metrics, "\n") {
		sample, ok := strings.CutPrefix(line, "alertmanager_config_hash")
		if !ok || len(sample) == 0 || (sample[0] != ' ' && sample[0] != '{') {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) > 1 {
			return strconv.ParseFloat(fields[len(fields)-1], 64)
		}
	}
	return 0, errors.New("Alertmanager 指标缺少 alertmanager_config_hash 样本")
}

// reconcile runs under publishMu, after the last Hold has resumed.
func (s *Service) reconcile(ctx context.Context, allowRetry bool) *startupCheck {
	publishErr := s.publish(ctx, nil)
	drift, check := s.inspect(ctx, s.mode())
	var reloadErr error
	if check.Mode == "bundled" && check.State == RuntimeDrifted && drift.managed != nil && *drift.managed && ctx.Err() == nil {
		reloadErr = s.reload(ctx)
		_, check = s.inspect(ctx, s.mode())
	}
	attempts := 1
	if previous := s.startup.Load(); s.retrying && previous != nil {
		attempts += previous.Attempts
	}
	result := &startupCheck{
		RuntimeCheck: check,
		Attempts:     attempts,
		Done:         !allowRetry || ctx.Err() != nil || !retryRuntime(check, publishErr),
	}
	s.startup.Store(result)
	if check.State == RuntimeInSync {
		s.log.Info("Alertmanager 启动配置已确认", "state", check.State, "reason", check.Reason, "publish_error", publishErr, "reload_error", reloadErr)
	} else {
		s.log.Warn("Alertmanager 启动配置尚未确认", "state", check.State, "reason", check.Reason, "publish_error", publishErr, "reload_error", reloadErr)
	}
	return result
}

func retryRuntime(check RuntimeCheck, publishErr error) bool {
	if check.State == RuntimeInSync {
		return false
	}
	switch check.Reason {
	case "external", "not_configured", "generate_failed", "unmanaged":
		return false
	case "unreachable", "hash_unreadable", "secrets_differ":
		return true
	}
	if check.State == RuntimeDrifted {
		return true
	}
	var failure *catalog.PublishError
	if errors.As(publishErr, &failure) {
		switch failure.Code {
		case codePrefix + "am_reload_failed", codePrefix + "am_reload_unreachable",
			codePrefix + "am_not_loaded", codePrefix + "am_restore_reload_failed":
			return true
		}
	}
	return false
}

func (s *Service) retryStartup(ctx context.Context) {
	timer := time.NewTimer(s.reconcileEvery)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
		case <-timer.C:
		}
		s.publishMu.Lock()
		result := s.startup.Load()
		if !result.Done && ctx.Err() == nil && s.paused == 0 {
			result = s.reconcile(ctx, true)
		}
		if result.Done || ctx.Err() != nil {
			if !result.Done {
				final := *result
				final.Done = true
				s.startup.Store(&final)
			}
			s.retrying = false
			s.publishMu.Unlock()
			return
		}
		s.publishMu.Unlock()
		timer.Reset(s.reconcileEvery)
	}
}
