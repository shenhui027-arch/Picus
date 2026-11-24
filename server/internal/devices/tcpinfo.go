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
			httpapi.WriteError(w, http.StatusBadRequest, "本机端口须为 1–65535")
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
		httpapi.WriteError(w, http.StatusNotFound, "没有匹配的 Edge 主机")
	case errors.Is(err, ErrAmbiguousHost):
		httpapi.WriteError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, ErrToolHostOffline):
		httpapi.WriteError(w, http.StatusServiceUnavailable, "匹配的 Edge 均离线")
	case err != nil:
		httpapi.Fail(m.log, w, r, err)
	case !device.Online:
		httpapi.WriteError(w, http.StatusServiceUnavailable, "目标主机的 Edge 离线")
	default:
		out, err := m.Call(ctx, device.ID, method, params)
		var edgeErr *EdgeError
		switch {
		case err == nil:
			httpapi.WriteJSON(w, http.StatusOK, map[string]any{"device": device, "snapshot": out})
		case errors.Is(err, ErrEdgeOutdated):
			httpapi.WriteError(w, http.StatusServiceUnavailable, "当前 Edge 不支持 TCP_INFO 快照")
		case errors.As(err, &edgeErr):
			httpapi.WriteError(w, http.StatusServiceUnavailable, edgeErr.Message)
		default:
			httpapi.WriteError(w, http.StatusServiceUnavailable, "未能从目标主机取得 TCP_INFO 快照")
		}
	}
}
