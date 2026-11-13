package kube

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

// Error codes of this file, all written with httpapi.WriteErrorCode(w, status, code, 中文兜底):
//
//	kube.not_found            404  没有这个集群
//	kube.invalid_id           400  集群编号不对
//	kube.name_required        400  请填写名称                (empty, or longer than maxNameLength)
//	kube.name_taken           409  已有同名的集群
//	kube.invalid_mode         400  接入方式必须是 direct 或 edge
//	kube.invalid_url          400  API 地址需要是 https://（实验环境可用 http://）开头的完整地址
//	kube.secret_required      400  请填写 kubeconfig 或令牌
//	kube.secret_unreadable    400  已保存的凭据无法解密，请重新填写
//	kube.too_long             400  内容太长                   (kubeconfig, token or CA over its limit)
//	kube.invalid_ca           400  CA 证书不是有效的 PEM
//	kube.kubeconfig_invalid   400  kubeconfig 无法解析，或缺少它引用的集群、用户
//	kube.kubeconfig_exec      400  不接受需要执行外部程序的 kubeconfig（exec / auth-provider）
//	kube.kubeconfig_file      400  kubeconfig 引用了本地文件，请改用内嵌的 *-data 字段
//	kube.kubeconfig_proxy     400  不接受带 proxy-url 的 kubeconfig
//	kube.kubeconfig_basic     400  不接受用户名密码认证的 kubeconfig
//	kube.kubeconfig_impersonation 400  不接受带身份模拟（as）的 kubeconfig
//	kube.kubeconfig_no_auth   400  kubeconfig 里没有令牌或客户端证书
//	kube.device_required      400  请选择一台 Edge
//	kube.device_missing       400  这台 Edge 不存在
//
// A *Reason from parseKubeconfig / cleanAPIURL maps to "kube." + its code.

// settingsMessages are the fallback texts of the 400 codes above that a *Reason can carry.
var settingsMessages = map[string]string{
	"invalid_url":        "API 地址需要是 https://（实验环境可用 http://）开头的完整地址",
	"secret_unreadable":  "已保存的凭据无法解密，请重新填写",
	"kubeconfig_invalid": "kubeconfig 无法解析，或缺少它引用的集群、用户",
	"kubeconfig_exec":    "不接受需要执行外部程序的 kubeconfig（exec / auth-provider）",
	"kubeconfig_file":    "kubeconfig 引用了本地文件，请改用内嵌的 *-data 字段",
	"kubeconfig_proxy":   "不接受带 proxy-url 的 kubeconfig",
	"kubeconfig_basic":   "不接受用户名密码认证的 kubeconfig",
	"kubeconfig_no_auth": "kubeconfig 里没有令牌或客户端证书",

	"kubeconfig_impersonation": "不接受带身份模拟（as）的 kubeconfig",
}

// writeSettingsError answers err: a *Reason with a code of this file as a 400, anything else through httpapi.Fail.
func (m *Module) writeSettingsError(w http.ResponseWriter, r *http.Request, err error) {
	var reason *Reason
	if errors.As(err, &reason) {
		if msg, ok := settingsMessages[reason.Code]; ok {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "kube."+reason.Code, msg)
			return
		}
	}
	httpapi.Fail(m.log, w, r, err)
}

// clusterIDOf reads {id}; on failure it has written kube.invalid_id.
func clusterIDOf(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "kube.invalid_id", "集群编号不对")
		return 0, false
	}
	return id, true
}

// savedCluster reads the cluster named by {id}; on failure it has written the error.
func (m *Module) savedCluster(w http.ResponseWriter, r *http.Request) (row, bool) {
	id, ok := clusterIDOf(w, r)
	if !ok {
		return row{}, false
	}
	saved, err := m.store.get(r.Context(), id)
	if errors.Is(err, errNotFound) {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "kube.not_found", "没有这个集群")
		return row{}, false
	}
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return row{}, false
	}
	return saved, true
}

// view turns a row into what the API returns. names maps device id -> name and apis maps device id
// -> the API address that Edge reports (Device.Facts.KubeAPI); both may be nil.
func view(r row, names map[int64]string, apis map[int64]string) Cluster {
	c := Cluster{
		ID: r.ID, Name: r.Name, Mode: r.Mode, APIURL: r.APIURL, DeviceID: r.DeviceID, AuthType: r.AuthType,
		HasSecret: r.Credentials != nil, HasCA: r.HasCA, TLSVerify: r.TLSVerify,
		Status: r.Status, StatusParams: r.StatusParams, Version: r.Version, CheckedAt: r.CheckedAt,
		UpdatedAt: r.UpdatedAt, UpdatedBy: r.UpdatedBy,
	}
	if len(c.StatusParams) == 0 {
		c.StatusParams = nil
	}
	if r.Mode == "edge" && r.DeviceID != nil {
		c.APIURL = apis[*r.DeviceID]
		c.DeviceName = names[*r.DeviceID]
	}
	return c
}

// deviceMaps reads the devices once for view. A failure is logged and yields empty maps: the
// clusters are still listed.
func (m *Module) deviceMaps(ctx context.Context) (names, apis map[int64]string) {
	names, apis = map[int64]string{}, map[int64]string{}
	list, err := m.devices.Devices(ctx)
	if err != nil {
		m.log.Warn("list devices for kube clusters", "error", err)
		return names, apis
	}
	for _, d := range list {
		names[d.ID] = d.Name
		apis[d.ID] = d.Facts.KubeAPI
	}
	return names, apis
}

// listClusters: GET /api/v1/kube/clusters -> {"items": [Cluster], "total": n}.
func (m *Module) listClusters(w http.ResponseWriter, r *http.Request, _ auth.User) {
	rows, err := m.store.list(r.Context())
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	names, apis := m.deviceMaps(r.Context())
	items := make([]Cluster, 0, len(rows))
	for _, row := range rows {
		items = append(items, view(row, names, apis))
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

// validCA reports whether pem holds at least one certificate.
func validCA(pem string) bool {
	return x509.NewCertPool().AppendCertsFromPEM([]byte(pem))
}

// rowOf checks a Draft and turns it into the row to save; saved is the row being updated, nil on
// create. On failure it has written the error and returns false.
//
//   - name: trimmed, 1..maxNameLength.
//   - mode "direct": a Kubeconfig (parseKubeconfig; auth_type "kubeconfig", api_url from it), or
//     APIURL + Token (+ CA, which must hold at least one PEM certificate; auth_type "token").
//     With neither kubeconfig nor token on an update of a direct cluster whose address is
//     unchanged (kubeconfig type: Draft.APIURL empty or equal), the saved credentials, auth_type,
//     has_ca and tls_verify are kept; otherwise kube.secret_required. A kept token may get a new CA.
//     The credentials are sealed with m.box.Seal(sealPurpose, json). tls_verify is !creds.Insecure.
//   - mode "edge": DeviceID must name an existing device (m.devices.Devices); api_url "",
//     auth_type "", credentials nil.
//
// It also returns the opened credentials (zero for edge), for the caller to test with.
func (m *Module) rowOf(w http.ResponseWriter, r *http.Request, d Draft, saved *row) (row, credentials, bool) {
	bad := func(code, msg string) (row, credentials, bool) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, code, msg)
		return row{}, credentials{}, false
	}
	out := row{Name: strings.TrimSpace(d.Name), Mode: d.Mode, TLSVerify: true}
	if saved != nil {
		out.ID = saved.ID
	}
	if out.Name == "" || utf8.RuneCountInString(out.Name) > maxNameLength {
		return bad("kube.name_required", "请填写名称")
	}

	switch d.Mode {
	case "edge":
		if d.DeviceID <= 0 {
			return bad("kube.device_required", "请选择一台 Edge")
		}
		list, err := m.devices.Devices(r.Context())
		if err != nil {
			httpapi.Fail(m.log, w, r, err)
			return row{}, credentials{}, false
		}
		found := false
		for _, dev := range list {
			found = found || dev.ID == d.DeviceID
		}
		if !found {
			return bad("kube.device_missing", "这台 Edge 不存在")
		}
		id := d.DeviceID
		out.DeviceID = &id
		return out, credentials{}, true

	case "direct":
		if len(d.Kubeconfig) > maxKubeconfigLength || len(d.Token) > maxTokenLength || len(d.CA) > maxCALength {
			return bad("kube.too_long", "内容太长")
		}
		kubeconfig, token, ca := strings.TrimSpace(d.Kubeconfig), strings.TrimSpace(d.Token), strings.TrimSpace(d.CA)
		var creds credentials
		switch {
		case kubeconfig != "":
			apiURL, parsed, err := parseKubeconfig(kubeconfig, d.Context)
			if err != nil {
				m.writeSettingsError(w, r, err)
				return row{}, credentials{}, false
			}
			creds, out.APIURL, out.AuthType = parsed, apiURL, "kubeconfig"
		case token != "":
			apiURL, err := cleanAPIURL(d.APIURL)
			if err != nil {
				m.writeSettingsError(w, r, err)
				return row{}, credentials{}, false
			}
			if ca != "" && !validCA(ca) {
				return bad("kube.invalid_ca", "CA 证书不是有效的 PEM")
			}
			creds = credentials{Token: token}
			if ca != "" {
				creds.CA = []byte(ca)
			}
			out.APIURL, out.AuthType = apiURL, "token"
		default:
			if saved == nil || saved.Mode != "direct" || saved.Credentials == nil {
				return bad("kube.secret_required", "请填写 kubeconfig 或令牌")
			}
			sameAddress := false
			if apiURL, err := cleanAPIURL(d.APIURL); err == nil {
				sameAddress = apiURL == saved.APIURL
			} else if strings.TrimSpace(d.APIURL) == "" {
				sameAddress = saved.AuthType == "kubeconfig"
			}
			if !sameAddress {
				return bad("kube.secret_required", "请填写 kubeconfig 或令牌")
			}
			opened, err := m.openCredentials(saved.Credentials)
			if err != nil {
				m.writeSettingsError(w, r, err)
				return row{}, credentials{}, false
			}
			out.APIURL, out.AuthType, out.HasCA, out.TLSVerify = saved.APIURL, saved.AuthType, saved.HasCA, saved.TLSVerify
			if saved.AuthType == "token" && ca != "" {
				if !validCA(ca) {
					return bad("kube.invalid_ca", "CA 证书不是有效的 PEM")
				}
				opened.CA = []byte(ca)
				out.HasCA = true
				if out.Credentials, err = m.seal(opened); err != nil {
					httpapi.Fail(m.log, w, r, err)
					return row{}, credentials{}, false
				}
				return out, opened, true
			}
			out.Credentials = saved.Credentials
			return out, opened, true
		}
		sealed, err := m.seal(creds)
		if err != nil {
			httpapi.Fail(m.log, w, r, err)
			return row{}, credentials{}, false
		}
		out.Credentials = sealed
		out.HasCA = len(creds.CA) > 0
		out.TLSVerify = !creds.Insecure
		return out, creds, true
	}
	return bad("kube.invalid_mode", "接入方式必须是 direct 或 edge")
}

// seal encrypts credentials for kube_clusters.credentials.
func (m *Module) seal(creds credentials) ([]byte, error) {
	raw, err := json.Marshal(creds)
	if err != nil {
		return nil, err
	}
	return m.box.Seal(sealPurpose, raw)
}

// testSaved tests a saved cluster through its cached client and records the outcome; it returns
// the row as it now stands. A failure to record is logged: the test result still stands.
func (m *Module) testSaved(ctx context.Context, saved row) (TestResult, row) {
	var result TestResult
	if c, err := m.clients.of(saved); err != nil {
		result.Reason = reasonOf(err, "")
	} else {
		result = m.test(ctx, c)
	}
	if err := m.store.recordTest(ctx, saved.ID, result); err != nil {
		m.log.Error("record kube cluster test", "cluster", saved.ID, "error", err)
		return result, saved
	}
	if fresh, err := m.store.get(ctx, saved.ID); err == nil {
		saved = fresh
	}
	return result, saved
}

// writeSaveError answers a failed create or update.
func (m *Module) writeSaveError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, errNameTaken):
		httpapi.WriteErrorCode(w, http.StatusConflict, "kube.name_taken", "已有同名的集群")
	case errors.Is(err, errNotFound):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "kube.not_found", "没有这个集群")
	default:
		httpapi.Fail(m.log, w, r, err)
	}
}

// createCluster: POST /api/v1/kube/clusters, body Draft -> 201 Cluster. After saving it tests the
// connection once (testTimeout) and records the outcome, so the list shows a status straight away;
// a failed test does not fail the save.
func (m *Module) createCluster(w http.ResponseWriter, r *http.Request, actor auth.User) {
	var d Draft
	if !httpapi.ReadJSON(w, r, &d) {
		return
	}
	next, _, ok := m.rowOf(w, r, d, nil)
	if !ok {
		return
	}
	saved, err := m.store.create(r.Context(), actor, next)
	if err != nil {
		m.writeSaveError(w, r, err)
		return
	}
	_, saved = m.testSaved(r.Context(), saved)
	names, apis := m.deviceMaps(r.Context())
	httpapi.WriteJSON(w, http.StatusCreated, view(saved, names, apis))
}

// updateCluster: PUT /api/v1/kube/clusters/{id}, body Draft -> 200 Cluster. Like create; it also
// forgets the cached client and the cached lists of the cluster.
func (m *Module) updateCluster(w http.ResponseWriter, r *http.Request, actor auth.User) {
	current, ok := m.savedCluster(w, r)
	if !ok {
		return
	}
	var d Draft
	if !httpapi.ReadJSON(w, r, &d) {
		return
	}
	next, _, ok := m.rowOf(w, r, d, &current)
	if !ok {
		return
	}
	saved, err := m.store.update(r.Context(), actor, next)
	if err != nil {
		m.writeSaveError(w, r, err)
		return
	}
	m.clients.forget(saved.ID)
	m.cache.forget(saved.ID)
	_, saved = m.testSaved(r.Context(), saved)
	names, apis := m.deviceMaps(r.Context())
	httpapi.WriteJSON(w, http.StatusOK, view(saved, names, apis))
}

// deleteCluster: DELETE /api/v1/kube/clusters/{id} -> 204; forgets the client and the cache.
func (m *Module) deleteCluster(w http.ResponseWriter, r *http.Request, actor auth.User) {
	id, ok := clusterIDOf(w, r)
	if !ok {
		return
	}
	err := m.store.remove(r.Context(), actor, id)
	if errors.Is(err, errNotFound) {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "kube.not_found", "没有这个集群")
		return
	}
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	m.clients.forget(id)
	m.cache.forget(id)
	w.WriteHeader(http.StatusNoContent)
}

// testDraft: POST /api/v1/kube/clusters/test, body Draft plus an optional "id" (the cluster being
// edited, whose saved credentials stand in for an empty kubeconfig and token) -> 200 TestResult.
// Nothing is saved.
func (m *Module) testDraft(w http.ResponseWriter, r *http.Request, _ auth.User) {
	var body struct {
		Draft
		ID int64 `json:"id"`
	}
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	var saved *row
	if body.ID != 0 {
		current, err := m.store.get(r.Context(), body.ID)
		if errors.Is(err, errNotFound) {
			httpapi.WriteErrorCode(w, http.StatusNotFound, "kube.not_found", "没有这个集群")
			return
		}
		if err != nil {
			httpapi.Fail(m.log, w, r, err)
			return
		}
		saved = &current
	}
	draft, creds, ok := m.rowOf(w, r, body.Draft, saved)
	if !ok {
		return
	}
	var result TestResult
	if c, err := m.build(draft, creds); err != nil {
		result.Reason = reasonOf(err, "")
	} else {
		result = m.test(r.Context(), c)
	}
	httpapi.WriteJSON(w, http.StatusOK, result)
}

// testCluster: POST /api/v1/kube/clusters/{id}/test -> 200 TestResult; the outcome is recorded on
// the cluster.
func (m *Module) testCluster(w http.ResponseWriter, r *http.Request, _ auth.User) {
	saved, ok := m.savedCluster(w, r)
	if !ok {
		return
	}
	result, _ := m.testSaved(r.Context(), saved)
	httpapi.WriteJSON(w, http.StatusOK, result)
}

// rbacManifest: GET /api/v1/kube/rbac -> {"manifest": rbacYAML}.
func (m *Module) rbacManifest(w http.ResponseWriter, _ *http.Request, _ auth.User) {
	httpapi.WriteJSON(w, http.StatusOK, map[string]string{"manifest": rbacYAML})
}

// rbacYAML is the least a cluster has to grant: a ServiceAccount, a ClusterRole that may get and list
// exactly what the console shows (no secrets, no configmaps, no write verbs, no
// pods/exec), the binding, and a long-lived token Secret for the account.
const rbacYAML = `# Picus 只读接入所需的最小权限。
# 只有 get / list，不含 secrets、configmaps，也不含任何写权限（create / update / patch / delete / exec）。
# 需要集群级的 list（ClusterRole + ClusterRoleBinding）；只有命名空间权限的账号无法使用。
# pods/log 只用于查看 Pod 日志，不需要时可以删掉。
apiVersion: v1
kind: Namespace
metadata:
  name: picus
---
apiVersion: v1
kind: ServiceAccount
metadata:
  name: picus-reader
  namespace: picus
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: picus-reader
rules:
  - apiGroups: [""]
    resources: ["namespaces", "nodes", "pods", "pods/log", "services", "events"]
    verbs: ["get", "list"]
  - apiGroups: ["apps"]
    resources: ["deployments", "statefulsets", "daemonsets", "replicasets"]
    verbs: ["get", "list"]
  - apiGroups: ["batch"]
    resources: ["jobs", "cronjobs"]
    verbs: ["get", "list"]
  - apiGroups: ["networking.k8s.io"]
    resources: ["ingresses"]
    verbs: ["get", "list"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: picus-reader
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: picus-reader
subjects:
  - kind: ServiceAccount
    name: picus-reader
    namespace: picus
---
apiVersion: v1
kind: Secret
metadata:
  name: picus-reader-token
  namespace: picus
  annotations:
    kubernetes.io/service-account.name: picus-reader
type: kubernetes.io/service-account-token
`
