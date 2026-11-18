package topology

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/edgeproto"
	"picus/internal/httpapi"
	"picus/internal/topology/discover"
)

const (
	secretPurpose     = "topology/snmp"
	maxProfileName    = 100
	maxTargets        = 50
	maxCIDRHostBits   = 10 // a /22 of IPv4, the most one probe expands to
	maxCredentialSize = 256
)

var hostnameRE = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*$`)

// profile is an SNMP profile as stored, without its opened secret.
type profile struct {
	ID           int64
	Name         string
	EdgeDeviceID int64
	Targets      []string
	Responders   []string
	ProbedAt     *time.Time
	ProbeDue     bool
	Version      string
	Username     string
	AuthProtocol string
	PrivProtocol string
	HasSecret    bool
	Enabled      bool
	secret       []byte
}

// profileSecret is the sealed part of a profile.
type profileSecret struct {
	Community    string `json:"community,omitempty"`
	AuthPassword string `json:"auth_password,omitempty"`
	PrivPassword string `json:"priv_password,omitempty"`
}

func (s profileSecret) any() bool {
	return s.Community != "" || s.AuthPassword != "" || s.PrivPassword != ""
}

// profiles lists every profile, or only the one with the given id when it is not zero.
func (s *store) profiles(ctx context.Context, id int64) ([]profile, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, name, edge_device_id, targets, version, username, auth_protocol, priv_protocol, has_secret, enabled, secret,
		        responders, probed_at, probed_at IS NULL OR probed_at < now() - $2::double precision * interval '1 second'
		   FROM topology_snmp_profiles WHERE $1 = 0 OR id = $1 ORDER BY name, id`, id, probeEvery.Seconds())
	if err != nil {
		return nil, fmt.Errorf("list snmp profiles: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (profile, error) {
		var p profile
		err := row.Scan(&p.ID, &p.Name, &p.EdgeDeviceID, &p.Targets, &p.Version, &p.Username, &p.AuthProtocol, &p.PrivProtocol,
			&p.HasSecret, &p.Enabled, &p.secret, &p.Responders, &p.ProbedAt, &p.ProbeDue)
		return p, err
	})
}

func (s *store) saveResponders(ctx context.Context, profileID int64, responders []string) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE topology_snmp_profiles SET responders = $2, probed_at = now() WHERE id = $1`, profileID, responders)
	return err
}

func (s *store) saveProfile(ctx context.Context, actor string, p profile) (int64, error) {
	id := p.ID
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		action := "topology.snmp_profile.update"
		if id == 0 {
			action = "topology.snmp_profile.create"
			if err := tx.QueryRow(ctx,
				`INSERT INTO topology_snmp_profiles (name, edge_device_id, targets, version, username, auth_protocol, priv_protocol, has_secret, secret, enabled, probed_at)
				 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, NULL) RETURNING id`,
				p.Name, p.EdgeDeviceID, p.Targets, p.Version, p.Username, p.AuthProtocol, p.PrivProtocol, p.HasSecret, p.secret, p.Enabled,
			).Scan(&id); err != nil {
				return err
			}
		} else {
			tag, err := tx.Exec(ctx,
				`UPDATE topology_snmp_profiles
				    SET name = $2, edge_device_id = $3, targets = $4, version = $5, username = $6, auth_protocol = $7, priv_protocol = $8,
				        has_secret = $9, secret = $10, enabled = $11, probed_at = NULL, updated_at = now()
				  WHERE id = $1`,
				id, p.Name, p.EdgeDeviceID, p.Targets, p.Version, p.Username, p.AuthProtocol, p.PrivProtocol, p.HasSecret, p.secret, p.Enabled)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return errNotFound
			}
		}
		return auth.AuditIn(ctx, tx, actor, action, fmt.Sprintf("topology_snmp_profile/%d %s", id, p.Name))
	})
	if isUniqueViolation(err) {
		return 0, errNameTaken
	}
	return id, err
}

func (s *store) deleteProfile(ctx context.Context, actor string, id int64) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var name string
		err := tx.QueryRow(ctx, `DELETE FROM topology_snmp_profiles WHERE id = $1 RETURNING name`, id).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM topology_runs WHERE source = 'snmp' AND scope = $1`, strconv.FormatInt(id, 10)); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			`UPDATE topology_nodes SET attrs = jsonb_set(attrs, '{snmp}', (attrs->'snmp') - $1::text)
			 WHERE attrs->'snmp' ? $1`, strconv.FormatInt(id, 10)); err != nil {
			return err
		}
		return auth.AuditIn(ctx, tx, actor, "topology.snmp_profile.delete", fmt.Sprintf("topology_snmp_profile/%d %s", id, name))
	})
}

func (m *Module) openSecret(sealed []byte) (profileSecret, error) {
	var sec profileSecret
	plain, err := m.box.Open(secretPurpose, sealed)
	if err != nil {
		return sec, err
	}
	err = json.Unmarshal(plain, &sec)
	return sec, err
}

func (m *Module) sealSecret(sec profileSecret) ([]byte, error) {
	plain, err := json.Marshal(sec)
	if err != nil {
		return nil, err
	}
	return m.box.Seal(secretPurpose, plain)
}

// credential is what the Edge is sent for one scan; it lives only in that request.
func (m *Module) credential(p profile) (edgeproto.SNMPCredential, error) {
	sec, err := m.openSecret(p.secret)
	if err != nil {
		return edgeproto.SNMPCredential{}, fail("snmp_credentials_lost", "")
	}
	return edgeproto.SNMPCredential{
		Version: p.Version, Community: sec.Community, Username: p.Username,
		AuthProtocol: p.AuthProtocol, AuthPassword: sec.AuthPassword, PrivProtocol: p.PrivProtocol, PrivPassword: sec.PrivPassword,
	}, nil
}

// profileView is a profile as the API shows it: credentials are never part of it.
type profileView struct {
	ID             int64    `json:"id"`
	Name           string   `json:"name"`
	EdgeDeviceID   int64    `json:"edge_device_id"`
	EdgeDeviceName string   `json:"edge_device_name"`
	Targets        []string `json:"targets"`
	Version        string   `json:"version"`
	Username       string   `json:"username"`
	AuthProtocol   string   `json:"auth_protocol"`
	PrivProtocol   string   `json:"priv_protocol"`
	HasSecret      bool     `json:"has_secret"`
	Enabled        bool     `json:"enabled"`
	LastRun        *run     `json:"last_run"`
}

func (m *Module) profileViews(ctx context.Context, id int64) ([]profileView, error) {
	list, err := m.store.profiles(ctx, id)
	if err != nil {
		return nil, err
	}
	runs, err := m.store.runs(ctx)
	if err != nil {
		return nil, err
	}
	names := map[int64]string{}
	if devs, err := m.devices.Devices(ctx); err == nil {
		for _, d := range devs {
			names[d.ID] = d.Name
		}
	} else {
		m.log.Warn("list devices for snmp profiles", "error", err)
	}
	lastRun := map[string]*run{}
	for i := range runs {
		if runs[i].Source == string(discover.SourceSNMP) {
			lastRun[runs[i].Scope] = &runs[i]
		}
	}
	out := make([]profileView, 0, len(list))
	for _, p := range list {
		out = append(out, profileView{
			ID: p.ID, Name: p.Name, EdgeDeviceID: p.EdgeDeviceID, EdgeDeviceName: names[p.EdgeDeviceID], Targets: p.Targets,
			Version: p.Version, Username: p.Username, AuthProtocol: p.AuthProtocol, PrivProtocol: p.PrivProtocol,
			HasSecret: p.HasSecret, Enabled: p.Enabled, LastRun: lastRun[strconv.FormatInt(p.ID, 10)],
		})
	}
	return out, nil
}

type profileRequest struct {
	Name         string   `json:"name"`
	EdgeDeviceID int64    `json:"edge_device_id"`
	Targets      []string `json:"targets"`
	Version      string   `json:"version"`
	Community    string   `json:"community"`
	Username     string   `json:"username"`
	AuthProtocol string   `json:"auth_protocol"`
	AuthPassword string   `json:"auth_password"`
	PrivProtocol string   `json:"priv_protocol"`
	PrivPassword string   `json:"priv_password"`
	Enabled      *bool    `json:"enabled"`
}

func (m *Module) listProfilesHandler(w http.ResponseWriter, r *http.Request, _ auth.User) {
	items, err := m.profileViews(r.Context(), 0)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (m *Module) createProfileHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	m.saveProfileHandler(w, r, user, 0)
}

func (m *Module) updateProfileHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	m.saveProfileHandler(w, r, user, id)
}

// saveProfileHandler creates (id 0) or updates a profile. On update a credential field left out or
// empty keeps the stored value.
func (m *Module) saveProfileHandler(w http.ResponseWriter, r *http.Request, user auth.User, id int64) {
	var body profileRequest
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	p := profile{ID: id, Enabled: true}
	var sec profileSecret
	if id != 0 {
		list, err := m.store.profiles(r.Context(), id)
		if err != nil {
			httpapi.Fail(m.log, w, r, err)
			return
		}
		if len(list) == 0 {
			httpapi.WriteErrorCode(w, http.StatusNotFound, "topology.snmp_profile_not_found", "SNMP 配置不存在")
			return
		}
		p = list[0]
		if opened, err := m.openSecret(p.secret); err == nil {
			sec = opened
		} // else: the master key changed; the request has to bring the credentials again
	}
	if body.Enabled != nil {
		p.Enabled = *body.Enabled
	}
	p.Name = strings.TrimSpace(body.Name)
	p.EdgeDeviceID = body.EdgeDeviceID
	p.Version = body.Version
	p.Username = strings.TrimSpace(body.Username)
	p.AuthProtocol, p.PrivProtocol = strings.ToUpper(body.AuthProtocol), strings.ToUpper(body.PrivProtocol)
	for field, value := range map[*string]string{&sec.Community: body.Community, &sec.AuthPassword: body.AuthPassword, &sec.PrivPassword: body.PrivPassword} {
		if value != "" {
			*field = value
		}
	}
	targets, problem := cleanTargets(body.Targets)
	if problem == nil {
		problem = validateProfile(p, sec, body)
	}
	if problem != nil {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, problem.code, problem.message)
		return
	}
	p.Targets = targets
	// Credentials another version needs are dropped, so a stale secret is not kept around unseen.
	if p.Version == "2c" {
		p.Username, p.AuthProtocol, p.PrivProtocol = "", "", ""
		sec = profileSecret{Community: sec.Community}
	} else {
		sec.Community = ""
		if p.AuthProtocol == "" {
			sec.AuthPassword = ""
		}
		if p.PrivProtocol == "" {
			sec.PrivPassword = ""
		}
	}
	devs, err := m.devices.Devices(r.Context())
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	found := false
	for _, d := range devs {
		found = found || d.ID == p.EdgeDeviceID
	}
	if !found {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "topology.snmp_edge_unavailable", "请选择一台已接入的 Edge 执行扫描")
		return
	}
	sealed, err := m.sealSecret(sec)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	p.secret, p.HasSecret = sealed, sec.any()
	saved, err := m.store.saveProfile(r.Context(), user.Username, p)
	switch {
	case errors.Is(err, errNameTaken):
		httpapi.WriteErrorCode(w, http.StatusConflict, "topology.snmp_name_taken", "已有同名的 SNMP 配置")
		return
	case errors.Is(err, errNotFound):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "topology.snmp_profile_not_found", "SNMP 配置不存在")
		return
	case err != nil:
		httpapi.Fail(m.log, w, r, err)
		return
	}
	items, err := m.profileViews(r.Context(), saved)
	if err != nil || len(items) == 0 {
		httpapi.Fail(m.log, w, r, fmt.Errorf("reload snmp profile %d: %w", saved, err))
		return
	}
	status := http.StatusOK
	if id == 0 {
		status = http.StatusCreated
	}
	httpapi.WriteJSON(w, status, items[0])
}

func (m *Module) deleteProfileHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	err := m.store.deleteProfile(r.Context(), user.Username, id)
	if errors.Is(err, errNotFound) {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "topology.snmp_profile_not_found", "SNMP 配置不存在")
		return
	}
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// validateProfile checks a profile after the request was laid over the stored one; sec holds the
// credentials it will have.
func validateProfile(p profile, sec profileSecret, body profileRequest) *apiProblem {
	switch {
	case p.Name == "" || utf8.RuneCountInString(p.Name) > maxProfileName:
		return &apiProblem{"topology.invalid_name", fmt.Sprintf("名称不能为空，且不超过 %d 个字", maxProfileName)}
	case p.EdgeDeviceID <= 0:
		return &apiProblem{"topology.snmp_edge_unavailable", "请选择执行扫描的 Edge"}
	case p.Version != "2c" && p.Version != "3":
		return &apiProblem{"topology.snmp_version_invalid", "SNMP 版本只能是 2c 或 3"}
	case len(body.Community) > maxCredentialSize || len(body.AuthPassword) > maxCredentialSize || len(body.PrivPassword) > maxCredentialSize ||
		len(p.Username) > maxCredentialSize:
		return &apiProblem{"topology.snmp_credential_too_long", "凭据太长"}
	case p.Version == "2c" && sec.Community == "":
		return &apiProblem{"topology.snmp_community_required", "SNMP v2c 需要填写 community"}
	case p.Version == "3" && p.Username == "":
		return &apiProblem{"topology.snmp_username_required", "SNMP v3 需要填写用户名"}
	case p.Version == "3" && p.AuthProtocol != "" && sec.AuthPassword == "":
		return &apiProblem{"topology.snmp_auth_password_required", "SNMP v3 设置了认证协议但没有认证密码"}
	case p.Version == "3" && p.PrivProtocol != "" && p.AuthProtocol == "":
		return &apiProblem{"topology.snmp_priv_requires_auth", "SNMP v3 启用加密时需要设置认证协议"}
	case p.Version == "3" && p.PrivProtocol != "" && sec.PrivPassword == "":
		return &apiProblem{"topology.snmp_priv_password_required", "SNMP v3 设置了加密协议但没有加密密码"}
	}
	return nil
}

// cleanTargets trims and checks the targets: each an IP, "ip:port", a host name (optionally with a
// port) or a CIDR block no larger than a /22.
func cleanTargets(raw []string) ([]string, *apiProblem) {
	var out []string
	seen := map[string]bool{}
	for _, t := range raw {
		t = strings.TrimSpace(t)
		if t == "" || seen[t] {
			continue
		}
		if problem := checkTarget(t); problem != nil {
			return nil, problem
		}
		seen[t] = true
		out = append(out, t)
	}
	if len(out) == 0 || len(out) > maxTargets {
		return nil, &apiProblem{"topology.snmp_target_count", fmt.Sprintf("扫描目标要有 1 到 %d 条", maxTargets)}
	}
	return out, nil
}

func checkTarget(t string) *apiProblem {
	if strings.Contains(t, "/") {
		prefix, err := netip.ParsePrefix(t)
		if err != nil {
			return &apiProblem{"topology.snmp_target_invalid", "无法识别的网段：" + t}
		}
		if prefix.Addr().BitLen()-prefix.Bits() > maxCIDRHostBits {
			return &apiProblem{"topology.snmp_target_too_large", "网段太大：" + t + "（IPv4 最大 /22）"}
		}
		if !prefix.Masked().Addr().Unmap().IsPrivate() {
			return &apiProblem{"topology.snmp_target_not_private", "扫描目标只允许私网地址：" + t}
		}
		return nil
	}
	if ip, err := netip.ParseAddr(t); err == nil {
		if !ip.Unmap().IsPrivate() {
			return &apiProblem{"topology.snmp_target_not_private", "扫描目标只允许私网地址：" + t}
		}
		return nil
	}
	host := t
	if ap, err := netip.ParseAddrPort(t); err == nil {
		if ap.Port() == 0 {
			return &apiProblem{"topology.snmp_target_invalid", "端口不正确：" + t}
		}
		if !ap.Addr().Unmap().IsPrivate() {
			return &apiProblem{"topology.snmp_target_not_private", "扫描目标只允许私网地址：" + t}
		}
		return nil
	}
	if i := strings.LastIndex(t, ":"); i > 0 && !strings.Contains(t[:i], ":") {
		port, err := strconv.Atoi(t[i+1:])
		if err != nil || port < 1 || port > 65535 {
			return &apiProblem{"topology.snmp_target_invalid", "端口不正确：" + t}
		}
		host = t[:i]
	}
	if len(host) > 253 || !hostnameRE.MatchString(host) {
		return &apiProblem{"topology.snmp_target_invalid", "无法识别的扫描目标：" + t}
	}
	return nil
}

// apiProblem is a validation failure: the error code the UI translates and the Chinese fallback text.
type apiProblem struct {
	code, message string
}
