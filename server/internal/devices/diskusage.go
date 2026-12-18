package devices

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"picus/internal/auth"
	"picus/internal/edgeproto"
	"picus/internal/httpapi"
)

func (m *Module) diskUsage(w http.ResponseWriter, r *http.Request, _ auth.User) {
	q := r.URL.Query()
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	device, err := m.FindToolHost(ctx, strings.TrimSpace(q.Get("host")), ToolHostTarget{PreferHost: true})
	switch {
	case errors.Is(err, ErrNotFound):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "devices.not_found", "没有匹配的 Edge 主机")
	case errors.Is(err, ErrAmbiguousHost):
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "devices.ambiguous_host", err.Error())
	case errors.Is(err, ErrToolHostOffline):
		httpapi.WriteErrorCode(w, http.StatusServiceUnavailable, "devices.offline", "匹配的 Edge 均离线")
	case err != nil:
		httpapi.Fail(m.log, w, r, err)
	case !device.Online:
		httpapi.WriteErrorCode(w, http.StatusServiceUnavailable, "devices.offline", "Edge 离线")
	default:
		out, err := m.Call(ctx, device.ID, edgeproto.MethodDiskUsage, edgeproto.DiskUsageParams{Mountpoint: q.Get("mountpoint")})
		var edgeErr *EdgeError
		switch {
		case err == nil:
			httpapi.WriteJSON(w, http.StatusOK, map[string]any{"device": device, "snapshot": out})
		case errors.Is(err, ErrEdgeOutdated):
			httpapi.WriteErrorCode(w, http.StatusServiceUnavailable, "devices.edge_outdated", "当前 Edge 不支持文件占用诊断")
		case errors.As(err, &edgeErr):
			httpapi.WriteErrorCode(w, http.StatusServiceUnavailable, "devices.edge_error", edgeErr.Message)
		default:
			httpapi.WriteErrorCode(w, http.StatusServiceUnavailable, "devices.call_failed", "未能从 Edge 取得文件占用")
		}
	}
}
