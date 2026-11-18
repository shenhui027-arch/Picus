package kube

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"picus/internal/devices"
	"picus/internal/edgeproto"
)

// edgeTransport carries a clientset's GET requests to a cluster through the Edge on deviceID: each
// request becomes one edgeproto.MethodKubeGet call (path, encoded query, Accept header) and the
// Edge's KubeGetResult becomes the response (status, Content-Type, body; gunzip when Gzip is set).
// The request's host is ignored: the Edge decides where the API server is.
//
// A request edgeproto.KubeReadable or KubeAcceptable refuses is not sent (*Reason "failed"). A
// "busy" Edge is asked once more after edgeBusyRetry (within the request's context). Failures map
// to *Reason:
//
//	devices.ErrNotConnected, devices.ErrDisconnected    -> edge_offline
//	devices.ErrEdgeOutdated                             -> edge_outdated
//	devices.ErrServerOutdated                           -> failed{detail: 平台版本过旧}
//	*devices.EdgeError with CodeBusy (twice)            -> edge_busy
//	*devices.EdgeError edgeproto.KubeErrNotConfigured   -> edge_not_configured
//	*devices.EdgeError edgeproto.KubeErrTooLarge        -> too_large
//	*devices.EdgeError edgeproto.KubeErrUnreachable...  -> unreachable{detail: text after ": "}
//	any other *devices.EdgeError                        -> failed{detail}
//	the device does not exist (see how devices.Call reports it) -> edge_missing
//
// client-go wraps a transport error in *url.Error; reasonOf finds the *Reason with errors.As.
type edgeTransport struct {
	devices  Devices
	deviceID int64
}

func (t edgeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		_ = req.Body.Close()
	}
	if req.Method != http.MethodGet {
		return nil, errWrite
	}
	accept := req.Header.Get("Accept")
	if !edgeproto.KubeReadable(req.URL.Path, req.URL.Query()) || !edgeproto.KubeAcceptable(accept) {
		return nil, newReason("failed", map[string]any{"detail": "request not allowed: " + req.URL.Path + " (query " + strings.Join(queryKeys(req.URL.Query()), ",") + "; accept " + accept + ")"})
	}
	params := edgeproto.KubeGetParams{Path: req.URL.Path, Query: req.URL.RawQuery, Accept: accept}
	raw, err := t.devices.Call(req.Context(), t.deviceID, edgeproto.MethodKubeGet, params)
	if isBusy(err) {
		// The Edge is at its maximum for a moment (inspections, actions); ask once more.
		select {
		case <-time.After(edgeBusyRetry):
			raw, err = t.devices.Call(req.Context(), t.deviceID, edgeproto.MethodKubeGet, params)
		case <-req.Context().Done():
			return nil, req.Context().Err()
		}
	}
	if err != nil {
		return nil, t.reason(req.Context(), err)
	}
	var res edgeproto.KubeGetResult
	if err := json.Unmarshal(raw, &res); err != nil || res.Status < 100 || res.Status > 999 {
		return nil, newReason("failed", map[string]any{"detail": "malformed answer from the Edge"})
	}
	body := res.Body
	if res.Gzip {
		zr, err := gzip.NewReader(bytes.NewReader(body))
		if err != nil {
			return nil, newReason("failed", map[string]any{"detail": "malformed answer from the Edge"})
		}
		body, err = io.ReadAll(io.LimitReader(zr, edgeproto.KubeMaxBody+1))
		if err != nil {
			return nil, newReason("failed", map[string]any{"detail": "malformed answer from the Edge"})
		}
		if len(body) > edgeproto.KubeMaxBody {
			return nil, newReason("too_large", nil)
		}
	}
	header := http.Header{}
	if res.ContentType != "" {
		header.Set("Content-Type", res.ContentType)
	}
	return &http.Response{
		Status:        fmt.Sprintf("%d %s", res.Status, http.StatusText(res.Status)),
		StatusCode:    res.Status,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        header,
		Body:          io.NopCloser(bytes.NewReader(body)),
		ContentLength: int64(len(body)),
		Request:       req,
	}, nil
}

// isBusy reports whether err is the Edge saying it is serving its maximum of requests.
func isBusy(err error) bool {
	var edgeErr *devices.EdgeError
	return errors.As(err, &edgeErr) && edgeErr.Code == edgeproto.CodeBusy
}

// reason maps a failed devices.Call to a *Reason; a context error is returned as is.
func (t edgeTransport) reason(ctx context.Context, err error) error {
	var edgeErr *devices.EdgeError
	switch {
	case errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded):
		return err
	case errors.Is(err, devices.ErrNotFound):
		return newReason("edge_missing", nil)
	case errors.Is(err, devices.ErrNotConnected):
		// devices.Call says "not connected" for a device that does not exist as well; look once.
		if list, listErr := t.devices.Devices(ctx); listErr == nil {
			found := false
			for _, d := range list {
				found = found || d.ID == t.deviceID
			}
			if !found {
				return newReason("edge_missing", nil)
			}
		}
		return newReason("edge_offline", nil)
	case errors.Is(err, devices.ErrDisconnected):
		return newReason("edge_offline", nil)
	case errors.Is(err, devices.ErrEdgeOutdated):
		return newReason("edge_outdated", nil)
	case errors.Is(err, devices.ErrServerOutdated):
		return newReason("failed", map[string]any{"detail": err.Error()})
	case errors.As(err, &edgeErr):
		msg := edgeErr.Message
		switch {
		case edgeErr.Code == edgeproto.CodeBusy:
			return newReason("edge_busy", nil)
		case msg == edgeproto.KubeErrNotConfigured:
			return newReason("edge_not_configured", nil)
		case msg == edgeproto.KubeErrTooLarge:
			return newReason("too_large", nil)
		case strings.HasPrefix(msg, edgeproto.KubeErrUnreachable):
			_, detail, _ := strings.Cut(msg, ": ")
			return newReason("unreachable", map[string]any{"detail": cut(detail)})
		}
		return newReason("failed", map[string]any{"detail": cut(msg)})
	}
	return newReason("failed", map[string]any{"detail": cut(err.Error())})
}

// queryKeys lists the keys of a query, sorted; values (continue tokens) are left out.
func queryKeys(q url.Values) []string {
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
