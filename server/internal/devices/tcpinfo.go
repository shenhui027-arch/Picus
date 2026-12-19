package devices

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"picus/internal/auth"
	"picus/internal/edgeproto"
	"picus/internal/httpapi"
)

func (m *Module) tcpInfo(w http.ResponseWriter, r *http.Request, _ auth.User) {
	q := r.URL.Query()
	host := strings.TrimSpace(q.Get("host"))
	params := edgeproto.TCPInfoParams{Remote: strings.TrimSpace(q.Get("remote"))}
	method := edgeproto.MethodTCPInfo
	if value := q.Get("local_port"); value != "" {
		port, err := strconv.ParseUint(value, 10, 16)
		if err != nil || port == 0 {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "devices.invalid_port", "本机端口须为 1–65535")
			return
		}
		params.LocalPort = uint16(port)
		method = edgeproto.MethodTCPInfoLocal
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	device, err := m.FindToolHost(ctx, host, ToolHostTarget{PreferHost: true})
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
		httpapi.WriteErrorCode(w, http.StatusServiceUnavailable, "devices.offline", "目标主机的 Edge 离线")
	default:
		out, err := m.Call(ctx, device.ID, method, params)
		var edgeErr *EdgeError
		switch {
		case err == nil:
			httpapi.WriteJSON(w, http.StatusOK, map[string]any{"device": device, "snapshot": out})
		case errors.Is(err, ErrEdgeOutdated):
			httpapi.WriteErrorCode(w, http.StatusServiceUnavailable, "devices.edge_outdated", "当前 Edge 不支持 TCP_INFO 快照")
		case errors.As(err, &edgeErr):
			httpapi.WriteErrorCode(w, http.StatusServiceUnavailable, "devices.edge_error", edgeErr.Message)
		default:
			httpapi.WriteErrorCode(w, http.StatusServiceUnavailable, "devices.call_failed", "未能从目标主机取得 TCP_INFO 快照")
		}
	}
}
