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

func (m *Module) tcpInfo(w http.ResponseWriter, r *http.Request, _ auth.User) {
	q := r.URL.Query()
	host := strings.TrimSpace(q.Get("host"))
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	device, err := m.FindToolHost(ctx, host)
	switch {
	case errors.Is(err, ErrNotFound):
		httpapi.WriteError(w, http.StatusNotFound, "没有匹配的 Edge 主机")
	case errors.Is(err, ErrAmbiguousHost):
		httpapi.WriteError(w, http.StatusBadRequest, "有多台 Edge 主机匹配，请使用唯一设备名")
	case err != nil:
		httpapi.Fail(m.log, w, r, err)
	case !device.Online:
		httpapi.WriteError(w, http.StatusServiceUnavailable, "调用端 Edge 离线")
	default:
		out, err := m.Call(ctx, device.ID, edgeproto.MethodTCPInfo, edgeproto.TCPInfoParams{Remote: q.Get("remote")})
		var edgeErr *EdgeError
		switch {
		case err == nil:
			httpapi.WriteJSON(w, http.StatusOK, out)
		case errors.Is(err, ErrEdgeOutdated):
			httpapi.WriteError(w, http.StatusServiceUnavailable, "当前 Edge 不支持 TCP_INFO 快照")
		case errors.As(err, &edgeErr):
			httpapi.WriteError(w, http.StatusServiceUnavailable, edgeErr.Message)
		default:
			httpapi.WriteError(w, http.StatusServiceUnavailable, "未能从调用端 Edge 取得 TCP_INFO 快照")
		}
	}
}
