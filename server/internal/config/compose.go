package config

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// What tools/release.sh builds: SemVer, whose pre-release identifiers may themselves hold hyphens.
var releaseVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+([-.][0-9A-Za-z.-]+)?$`)

// ComposeEnv renders what the compose files themselves need, as an env file for docker compose
// --env-file: the project and its files, image names, published ports, data directory, and the secrets
// the bundled PostgreSQL, Grafana and Alertmanager start with. install.sh writes it next to
// application.yaml; nothing else is meant to edit it.
func (c Config) ComposeEnv(version string) (string, error) {
	var errs []string
	if !releaseVersion.MatchString(version) {
		errs = append(errs, fmt.Sprintf("版本号格式不正确：%q", version))
	}
	if c.Database.Password == "" {
		errs = append(errs, "database.password 不能为空：自带的 PostgreSQL 用它初始化")
	}
	obs := c.Deploy.Observability
	if obs.Bundled && obs.GrafanaAdminPassword == "" {
		errs = append(errs, "deploy.observability.grafana_admin_password 不能为空：自带的 Grafana 用它初始化管理员")
	}
	files := "compose.yaml:compose.release.yaml"
	if !obs.Bundled {
		files += ":compose.external-observability.yaml"
	}
	if c.Deploy.DataDir != "" {
		files += ":compose.datadir.yaml"
	}
	vars := []struct{ name, value, key string }{
		{"COMPOSE_PROJECT_NAME", c.Deploy.Project, "deploy.project"},
		{"COMPOSE_FILE", files, ""},
		{"IMAGE_REGISTRY", c.Deploy.Registry, "deploy.registry"},
		{"IMAGE_TAG", version, ""},
		{"DATA_ROOT", c.Deploy.DataDir, "deploy.data_dir"},
		{"HTTP_PORT", c.Deploy.Ports.HTTP, "deploy.ports.http"},
		{"GRAFANA_PORT", c.Deploy.Ports.Grafana, "deploy.ports.grafana"},
		{"OTLP_GRPC_PORT", c.Deploy.Ports.OTLPGRPC, "deploy.ports.otlp_grpc"},
		{"OTLP_HTTP_PORT", c.Deploy.Ports.OTLPHTTP, "deploy.ports.otlp_http"},
		{"METRICS_RETENTION", obs.MetricsRetention, "deploy.observability.metrics_retention"},
		{"POSTGRES_USER", c.Database.User, "database.user"},
		{"POSTGRES_DB", c.Database.Name, "database.name"},
		{"POSTGRES_PASSWORD", c.Database.Password, "database.password"},
		{"GRAFANA_ADMIN_PASSWORD", obs.GrafanaAdminPassword, "deploy.observability.grafana_admin_password"},
		{"ALERT_WEBHOOK_TOKEN", c.Security.AlertWebhookToken, "security.alert_webhook_token"},
	}
	var b strings.Builder
	b.WriteString("# 自动生成，勿改：改 application.yaml 后执行 sh install.sh apply。\n")
	for _, v := range vars {
		// Values are single-quoted, which compose takes literally; a quote or a line break cannot be written.
		if strings.ContainsAny(v.value, "'\r\n") {
			errs = append(errs, fmt.Sprintf("%s 不能含单引号或换行", v.key))
		}
		fmt.Fprintf(&b, "%s='%s'\n", v.name, v.value)
	}
	if len(errs) > 0 {
		slices.Sort(errs)
		return "", errors.New(strings.Join(errs, "；"))
	}
	return b.String(), nil
}

// Lookup gives one value of the configuration, defaults applied, by its dotted path.
func (c Config) Lookup(path string) (string, error) {
	data, err := yaml.Marshal(c)
	if err != nil {
		return "", err
	}
	var cur any
	if err := yaml.Unmarshal(data, &cur); err != nil {
		return "", err
	}
	for _, key := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return "", fmt.Errorf("未知的配置项 %s", path)
		}
		if cur, ok = m[key]; !ok {
			return "", fmt.Errorf("未知的配置项 %s", path)
		}
	}
	if _, ok := cur.(map[string]any); ok {
		return "", fmt.Errorf("%s 是一组配置项，不是单个值", path)
	}
	return fmt.Sprint(cur), nil
}
