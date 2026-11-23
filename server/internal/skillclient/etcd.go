package skillclient

import (
	"context"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"picus/internal/skilltool"
)

type etcdDriver struct{}

func init() { Register(etcdDriver{}) }

func (etcdDriver) Protocol() string { return skilltool.ProtocolEtcd }

func etcdExchange(ctx context.Context, t *Target, request *skilltool.EtcdRequest) (httpReply, error) {
	if len(t.Endpoints) != 1 || t.Dialer == nil {
		return httpReply{}, Errorf(KindNotRegistered, "etcd 需要一个单独登记的端点")
	}
	if t.Username != "" {
		return httpReply{}, Errorf(KindConfig, "etcd JSON Gateway 使用登记的令牌")
	}
	t.AddSecret(t.Password)
	var body io.Reader
	if payload := skilltool.EtcdGatewayBody(request); payload != "" {
		body = strings.NewReader(payload)
	}
	reply, err := exchangeHTTP(ctx, t, request.Method, request.Path, "", "application/json, text/plain", body, 1<<20)
	if err != nil {
		return reply, err
	}
	switch request.Path {
	case "/health", "/livez", "/readyz":
		if reply.status == http.StatusServiceUnavailable {
			return reply, nil
		}
	}
	if reply.status >= 200 && reply.status < 300 {
		return reply, nil
	}
	kind := KindServer
	if reply.status == http.StatusUnauthorized || reply.status == http.StatusForbidden {
		kind = KindAuth
	}
	message := ""
	if !reply.cut {
		value, err := s3JSON(reply.body)
		if err == nil {
			fields := s3Map(value)
			message, _ = fields["message"].(string)
			if message == "" {
				message, _ = fields["error"].(string)
			}
		} else if strings.HasPrefix(reply.header.Get("Content-Type"), "text/plain") {
			message = string(reply.body)
		}
	}
	return reply, Errorf(kind, "HTTP %d %s", reply.status, s3Redact(t, message))
}

var etcdMetricFamilies = map[string][]string{
	"latency": {"etcd_disk_wal_fsync_duration_seconds", "etcd_disk_backend_commit_duration_seconds",
		"etcd_network_peer_round_trip_time_seconds"},
	"elections": {"etcd_server_has_leader", "etcd_server_is_leader", "etcd_server_leader_changes_seen_total",
		"etcd_server_proposals_pending", "etcd_server_proposals_failed_total", "etcd_server_proposals_committed_total",
		"etcd_server_proposals_applied_total"},
	"storage": {"etcd_mvcc_db_total_size_in_bytes", "etcd_mvcc_db_total_size_in_use_in_bytes", "etcd_server_quota_backend_bytes"},
}

func etcdMetricAllowed(name, view string) bool {
	for _, suffix := range []string{"_bucket", "_count", "_sum"} {
		if strings.HasSuffix(name, suffix) {
			name = strings.TrimSuffix(name, suffix)
			break
		}
	}
	if view != "" {
		return slices.Contains(etcdMetricFamilies[view], name)
	}
	return slices.Contains(etcdMetricFamilies["latency"], name) ||
		slices.Contains(etcdMetricFamilies["elections"], name) ||
		slices.Contains(etcdMetricFamilies["storage"], name)
}

func etcdMetrics(out io.Writer, t *Target, reply httpReply, view string, limit int) error {
	bounded := s3BoundedOutput(out)
	data := strings.Split(string(reply.body), "\n")
	if reply.cut {
		data = data[:len(data)-1]
	}
	count := 0
	for _, line := range data {
		name, _, _ := strings.Cut(line, "{")
		name, _, _ = strings.Cut(name, " ")
		if !etcdMetricAllowed(name, view) || len(line) > 2048 {
			continue
		}
		if count == limit {
			return truncateRows(out, limit)
		}
		if _, err := io.WriteString(bounded, s3Redact(t, line)+"\n"); err != nil {
			return err
		}
		count++
	}
	if reply.cut {
		return s3Truncated(out)
	}
	return nil
}

func (etcdDriver) Run(ctx context.Context, t *Target, call Call, out io.Writer) error {
	if v := skilltool.CheckRequest(skilltool.ProtocolEtcd, call.Request); v != nil {
		return v
	}
	ctx, cancel := s3Timeout(ctx, t, 8*time.Second)
	defer cancel()
	r := call.Request.Etcd
	reply, err := etcdExchange(ctx, t, r)
	if err != nil {
		return err
	}
	if r.Path == "/metrics" {
		return outputError(t, ctx, etcdMetrics(out, t, reply, r.View, call.rowLimit()))
	}
	if reply.cut {
		return outputError(t, ctx, s3Truncated(out))
	}
	if r.Path == "/livez" || r.Path == "/readyz" {
		status := strings.TrimSpace(string(reply.body))
		if !strings.HasPrefix(reply.header.Get("Content-Type"), "text/plain") ||
			(reply.status != http.StatusServiceUnavailable && status != "ok") {
			return Errorf(KindProtocol, "etcd 探针响应格式无效（HTTP %d）", reply.status)
		}
		value := map[string]any{"http_status": reply.status, "status": status}
		return outputError(t, ctx, writeS3JSON(out, t, value, call.rowLimit()))
	}
	body, err := s3JSON(reply.body)
	value := s3Map(body)
	if err != nil || value == nil {
		return Errorf(KindProtocol, "etcd 返回的响应不是 JSON 对象（HTTP %d）", reply.status)
	}
	switch r.Path {
	case "/version":
		t.responseVersion, _ = value["etcdserver"].(string)
		value = s3Pick(value, "etcdserver", "etcdcluster", "storageVersion")
	case "/health":
		value = s3Pick(value, "health", "reason")
		value["http_status"] = reply.status
	case "/v3/maintenance/status":
		t.responseVersion, _ = value["version"].(string)
		value = s3Pick(value, "header", "version", "dbSize", "leader", "raftIndex", "raftTerm",
			"raftAppliedIndex", "dbSizeInUse", "errors", "isLearner", "dbSizeQuota", "storageVersion", "downgradeInfo")
	case "/v3/maintenance/alarm":
		value = s3Pick(value, "header", "alarms")
	case "/v3/cluster/member/list":
		value = s3Pick(value, "header", "members")
	}
	return outputError(t, ctx, writeS3JSON(out, t, value, call.rowLimit()))
}

func (etcdDriver) Version(ctx context.Context, t *Target) (Detected, error) {
	ctx, cancel := s3Timeout(ctx, t, 5*time.Second)
	defer cancel()
	reply, err := etcdExchange(ctx, t, &skilltool.EtcdRequest{Method: "GET", Path: "/version"})
	if err != nil {
		return Detected{}, err
	}
	value, err := s3JSON(reply.body)
	version, _ := s3Map(value)["etcdserver"].(string)
	if err != nil || version == "" || reply.cut {
		return Detected{}, Errorf(KindProtocol, "etcd /version 未返回 etcdserver")
	}
	t.responseVersion = version
	return Detected{Raw: version}, nil
}

func (d etcdDriver) Probe(ctx context.Context, t *Target) (string, error) {
	detected, err := d.Version(ctx, t)
	if err != nil {
		return "", err
	}
	return probeSummary(t, "版本端点可用", "etcd", detected), nil
}
