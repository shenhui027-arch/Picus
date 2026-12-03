package edge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"picus/internal/edgeproto"
)

const enrollTimeout = 15 * time.Second

// NormalizeServer validates a platform address and strips a trailing slash. https:// is always
// accepted; http:// only with allowInsecure, because the credential travels in a request header.
func NormalizeServer(server string, allowInsecure bool) (string, error) {
	server = strings.TrimRight(strings.TrimSpace(server), "/")
	u, err := url.Parse(server)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("平台地址不正确：%q（应形如 https://picus.example.com）", server)
	}
	if u.Scheme == "http" && !allowInsecure {
		return "", fmt.Errorf("平台地址 %q 是明文 http://：设备凭据会在网络上明文传输。请改用 https://；只有在可信内网里演示时，才加 --insecure（环境变量 PICUS_EDGE_INSECURE=true）", server)
	}
	return server, nil
}

// Enroll spends a one-time token and returns the Edge's credential. The caller stores it.
func Enroll(ctx context.Context, server, token string, facts edgeproto.HostFacts, allowInsecure bool) (Credential, error) {
	server, err := NormalizeServer(server, allowInsecure)
	if err != nil {
		return Credential{}, err
	}
	facts.Fit()
	if len(facts.Truncated) != 0 {
		slog.Warn("host facts exceeded limits", "truncated", facts.Truncated)
	}
	body, err := json.Marshal(edgeproto.EnrollRequest{Token: token, Facts: facts})
	if err != nil {
		return Credential{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, enrollTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server+"/api/v1/devices/enroll", bytes.NewReader(body))
	if err != nil {
		return Credential{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return Credential{}, fmt.Errorf("连接平台失败：%w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusCreated {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &e) == nil && e.Error != "" {
			return Credential{}, fmt.Errorf("注册被平台拒绝：%s", e.Error)
		}
		return Credential{}, fmt.Errorf("注册失败，平台返回 HTTP %d", resp.StatusCode)
	}
	var out edgeproto.EnrollResponse
	if err := json.Unmarshal(raw, &out); err != nil || out.Credential == "" {
		return Credential{}, errors.New("平台返回的注册结果无法解析")
	}
	return Credential{Server: server, DeviceID: out.DeviceID, Credential: out.Credential, Insecure: allowInsecure && strings.HasPrefix(server, "http:")}, nil
}
