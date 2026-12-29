package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"picus/internal/auth"
	"picus/internal/config"
)

// ComponentStatus is the live state of one part of the platform, as shown on the home page.
type ComponentStatus struct {
	Name      string `json:"name"`
	Role      string `json:"role"`
	Status    string `json:"status"`              // "ok", "down" or "not_configured"
	Lifecycle string `json:"lifecycle,omitempty"` // data sources only
	Detail    string `json:"detail"`
	// Code is a stable name for Detail that the console translates: connected, unreachable, not_configured,
	// bad_url, no_response, bad_response, auth_failed and bad_status (Value is the HTTP status for both),
	// or ready (Value is the response time in ms).
	Code  string `json:"code"`
	Value int64  `json:"value,omitempty"`
}

const (
	componentTimeout  = 2 * time.Second
	componentCacheTTL = 8 * time.Second
)

// maxProbeBody bounds what a probe reads; the probe paths answer a few kilobytes.
const maxProbeBody = 1 << 20

// NoRedirect keeps requests at the configured address.
func NoRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// ComponentSource is implemented by a module that owns the list of components to probe, such as the
// data source settings; without one the list comes from the environment configuration.
type ComponentSource interface {
	Components() []config.Component
	ConfirmDiscovery(context.Context, config.Component) error
}

func (s *Server) configuredComponents() []config.Component {
	if s.componentSource != nil {
		return s.componentSource.Components()
	}
	return s.cfg.Components
}

// The public probe never confirms discovery or discloses addresses and errors.
// Coalesce concurrent probes, but never cache a successful database check.
func (s *Server) readiness(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	result, _, _ := s.compFlight.Do("readyz", func() (any, error) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), componentTimeout)
		defer cancel()
		if time.Since(s.degradedAt) >= componentCacheTTL {
			s.degraded = s.sourcesDegraded(ctx)
			s.degradedAt = time.Now()
		}
		// Check the database last: a slow optional source must not hide a
		// database outage that began while callers were waiting on it.
		if s.pingDatabase == nil || s.pingDatabase(ctx) != nil || ctx.Err() != nil {
			return "not_ready", nil
		}
		if s.degraded {
			return "degraded", nil
		}
		return "ready", nil
	})
	code := http.StatusOK
	if result == "not_ready" {
		code = http.StatusServiceUnavailable
	}
	WriteJSON(w, code, map[string]string{"status": result.(string)})
}

func (s *Server) sourcesDegraded(ctx context.Context) bool {
	// Reserve at least half the probe budget for the required database.
	ctx, cancel := context.WithTimeout(ctx, componentTimeout/2)
	defer cancel()
	var down atomic.Bool
	var probes sync.WaitGroup
	for _, source := range s.configuredComponents() {
		if source.Disabled || source.URL == "" || (source.AutoDiscover && !source.Discovered) {
			continue
		}
		probes.Go(func() {
			if Probe(ctx, s.probeClient, source).Status != "ok" {
				down.Store(true)
			}
		})
	}
	probes.Wait()
	return down.Load()
}

// componentStatuses probes the database and every configured component at the same time.
// A component that does not answer within the timeout is reported as down, never as healthy.
func (s *Server) componentStatuses(ctx context.Context) []ComponentStatus {
	ctx, cancel := context.WithTimeout(ctx, componentTimeout)
	defer cancel()
	components := s.configuredComponents()
	statuses := make([]ComponentStatus, len(components)+1)
	var wait sync.WaitGroup
	wait.Add(len(statuses))

	go func() {
		defer wait.Done()
		status := ComponentStatus{Name: "PostgreSQL", Role: "业务数据", Status: "ok", Detail: "连接正常", Code: "connected"}
		if err := s.pingDatabase(ctx); err != nil {
			status.Status, status.Detail, status.Code = "down", "连接数据库异常", "unreachable"
		}
		statuses[0] = status
	}()
	for i, component := range components {
		go func(i int, component config.Component) {
			defer wait.Done()
			status := Probe(ctx, s.probeClient, component)
			switch {
			case component.Disabled:
				status.Lifecycle = "disabled"
			case component.URL == "":
				status.Lifecycle = "not_configured"
			case status.Status == "ok":
				status.Lifecycle = "connected"
				if component.AutoDiscover && !component.Discovered && s.componentSource != nil {
					if err := s.componentSource.ConfirmDiscovery(ctx, component); err != nil {
						s.log.Warn("record data source discovery", "name", component.Name, "error", err)
					}
				}
			case component.AutoDiscover && !component.Discovered:
				status.Lifecycle = "pending"
			default:
				status.Lifecycle = "error"
			}
			statuses[i+1] = status
		}(i, component)
	}
	wait.Wait()
	return statuses
}

// Probe checks whether a component answers its probe request. The caller's ctx sets how long to wait.
func Probe(ctx context.Context, client *http.Client, component config.Component) ComponentStatus {
	status := ComponentStatus{Name: component.Name, Role: component.Role}
	if component.URL == "" {
		status.Status, status.Detail, status.Code = "not_configured", "没有配置地址", "not_configured"
		return status
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, component.URL+component.ProbePath, nil)
	if err != nil {
		status.Status, status.Detail, status.Code = "down", "地址不合法", "bad_url"
		return status
	}
	if component.AuthHeader != "" {
		request.Header.Set("Authorization", component.AuthHeader)
	}
	started := time.Now()
	response, err := client.Do(request)
	if err != nil {
		status.Status, status.Detail, status.Code = "down", "没有响应", "no_response"
		return status
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		status.Status, status.Detail, status.Code, status.Value = "down", fmt.Sprintf("认证失败或权限不足（返回 %d）", response.StatusCode), "auth_failed", int64(response.StatusCode)
		return status
	case http.StatusOK:
	default:
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		status.Status, status.Detail, status.Code, status.Value = "down", fmt.Sprintf("返回 %d，可能还在启动", response.StatusCode), "bad_status", int64(response.StatusCode)
		return status
	}
	// Every probe path answers JSON; a 200 page of anything else (a proxy's default page) is the wrong address.
	if body, err := io.ReadAll(io.LimitReader(response.Body, maxProbeBody)); err != nil || !json.Valid(body) {
		status.Status, status.Detail, status.Code = "down", "返回的不是预期的 JSON，地址可能填错了", "bad_response"
		return status
	}
	// At least 1: a zero is left out of the JSON, and the console would show no number.
	status.Value = max(time.Since(started).Milliseconds(), 1)
	status.Status, status.Detail, status.Code = "ok", fmt.Sprintf("响应 %d 毫秒", status.Value), "ready"
	return status
}

func (s *Server) cachedComponentStatuses(ctx context.Context) ([]ComponentStatus, error) {
	s.compMu.Lock()
	if !s.compAt.IsZero() && time.Since(s.compAt) < componentCacheTTL {
		cached := s.compCached
		s.compMu.Unlock()
		return cached, nil
	}
	s.compMu.Unlock()

	ch := s.compFlight.DoChan("components", func() (any, error) {
		s.compMu.Lock()
		if !s.compAt.IsZero() && time.Since(s.compAt) < componentCacheTTL {
			cached := s.compCached
			s.compMu.Unlock()
			return cached, nil
		}
		s.compMu.Unlock()

		statuses := s.componentStatuses(context.WithoutCancel(ctx))
		s.compMu.Lock()
		s.compCached, s.compAt = statuses, time.Now()
		s.compMu.Unlock()
		return statuses, nil
	})
	select {
	case res := <-ch:
		return res.Val.([]ComponentStatus), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *Server) components(w http.ResponseWriter, r *http.Request, _ auth.User) {
	statuses, err := s.cachedComponentStatuses(r.Context())
	if err != nil {
		return
	}
	WriteJSON(w, http.StatusOK, statuses)
}
