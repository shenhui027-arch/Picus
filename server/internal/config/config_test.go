package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestLokiServiceLabelConfiguration(t *testing.T) {
	cfg, err := Parse([]byte("datasources:\n  loki:\n    service_labels: [job, app]\n"))
	if err != nil {
		t.Fatal(err)
	}
	labels := cfg.Datasources.Loki.ServiceLabels
	if len(labels) != 2 || labels[0] != "job" || labels[1] != "app" {
		t.Fatalf("label priority = %v", labels)
	}
	for _, invalid := range []string{"[]", "[not-valid]", "[app, app]", "[__name__]"} {
		if _, err := Parse([]byte("datasources:\n  loki:\n    service_labels: " + invalid)); err == nil {
			t.Errorf("invalid service labels accepted: %s", invalid)
		}
	}
}

func TestLogStoreConfigurationValidation(t *testing.T) {
	cfg, err := Parse([]byte(`
datasources:
  elasticsearch:
    url: https://es.prod.internal:9200/
    environment: prod
    indices: [logs-prod-*, app-orders-2026.*]
    fields:
      timestamp: "@timestamp"
      service: service.name
      level: log.level
  opensearch:
    url: https://os.staging.internal:9200
    environment: staging
    indices: [logs-staging-*]
`))
	if err != nil {
		t.Fatal(err)
	}
	es := cfg.Component("Elasticsearch")
	if es.URL != "https://es.prod.internal:9200" || es.LogSource == nil || es.LogSource.Environment != "prod" || len(es.LogSource.Indices) != 2 {
		t.Fatalf("es component = %+v", es)
	}
	osComp := cfg.Component("OpenSearch")
	if osComp.URL != "https://os.staging.internal:9200" || osComp.LogSource == nil || osComp.LogSource.Engine != "opensearch" {
		t.Fatalf("os component = %+v", osComp)
	}
	for _, badYAML := range []string{
		"datasources:\n  elasticsearch:\n    indices: ['*']\n",
		"datasources:\n  elasticsearch:\n    indices: [_all]\n",
		"datasources:\n  elasticsearch:\n    environment: 'bad env'\n",
		"datasources:\n  opensearch:\n    fields:\n      message: '../bad'\n",
	} {
		if _, err := Parse([]byte(badYAML)); err == nil {
			t.Errorf("expected error for invalid log store config: %s", badYAML)
		}
	}
}

func TestEmptyFileGivesDefaults(t *testing.T) {
	cfg, err := Parse(nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.Timezone != "Asia/Shanghai" || cfg.Server.ReportLanguage != "zh-CN" || cfg.Topology.Interval != time.Minute ||
		cfg.Terminal.IdleTimeout != 10*time.Minute || cfg.Knowledge.Embedding.Batch != 16 ||
		cfg.Knowledge.VectorOnlyMinSimilarity != 0 || cfg.Deploy.Ports.HTTP != "5280" {
		t.Fatalf("defaults not applied: %+v", cfg)
	}
	if got := cfg.Database.URL(); got != "postgres://picus:@postgres:5432/picus?sslmode=disable" {
		t.Fatalf("database url = %s", got)
	}
	// The bundled stack is the default, so the sources point at it and custom alert rules are on.
	if cfg.Component("Prometheus").URL != "http://prometheus:9090" || cfg.RulesDir != "/rules" {
		t.Fatalf("bundled defaults missing: %+v", cfg.Components)
	}
}

func TestVectorOnlyMinSimilarityConfiguration(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  float32
	}{{"0", 0}, {"0.6", 0.6}, {"1", 1}} {
		cfg, err := Parse([]byte("knowledge:\n  vector_only_min_similarity: " + tc.value + "\n"))
		if err != nil || cfg.Knowledge.VectorOnlyMinSimilarity != tc.want {
			t.Errorf("configured value %q: got %g, error %v", tc.value, cfg.Knowledge.VectorOnlyMinSimilarity, err)
		}
	}
}

func TestRetentionConfig(t *testing.T) {
	cfg, err := Parse([]byte("retention:\n  incidents_days: 0\n  audit_days: 45\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := Retention{IncidentsDays: 0, NotifyDeliveriesDays: 90, AuditDays: 45,
		TopologyChangesDays: 90, LocalAlertsDays: 90, ManagedDeliveriesDays: 180}
	if cfg.Retention != want || Defaults().Retention.IncidentsDays != 365 || Defaults().Retention.AuditDays != 365 {
		t.Fatalf("retention = %+v, defaults = %+v", cfg.Retention, Defaults().Retention)
	}
	_, err = Parse([]byte("retention:\n  managed_deliveries_days: -1\n"))
	if err == nil || !strings.Contains(err.Error(), "retention.managed_deliveries_days") {
		t.Fatalf("negative retention error = %v", err)
	}
}

func TestReportLanguageFollowsSiteDefault(t *testing.T) {
	for _, tc := range []struct{ site, override, want string }{
		{"en", "", "en"},
		{"zh-TW", "", "zh-TW"},
		{"en", "zh-CN", "zh-CN"},
		{"zh-CN", "en", "en"},
	} {
		t.Run(tc.site+"/"+tc.override, func(t *testing.T) {
			data := "server:\n  default_language: " + tc.site + "\n"
			if tc.override != "" {
				data += "  report_language: " + tc.override + "\n"
			}
			cfg, err := Parse([]byte(data))
			if err != nil || cfg.Server.DefaultLanguage != tc.site || cfg.Server.ReportLanguage != tc.want {
				t.Fatalf("server = %+v, error = %v; want site %s, report %s", cfg.Server, err, tc.site, tc.want)
			}
		})
	}
}

func TestFusionMaxAge(t *testing.T) {
	for _, tc := range []struct {
		yaml string
		want time.Duration
	}{
		{"", 6 * time.Hour},
		{"fusion:\n  max_age: 2h\n", 2 * time.Hour},
		{"fusion:\n  max_age: 0\n", 0},
	} {
		cfg, err := Parse([]byte(tc.yaml))
		if err != nil || cfg.Fusion.MaxAge != tc.want {
			t.Errorf("%q: max_age = %s, err = %v; want %s", tc.yaml, cfg.Fusion.MaxAge, err, tc.want)
		}
	}
	if _, err := Parse([]byte("fusion:\n  max_age: -1h\n")); err == nil || !strings.Contains(err.Error(), "fusion.max_age") {
		t.Fatalf("negative max_age: %v", err)
	}
}

func TestSetKeysOverrideDefaultsAndOthersStay(t *testing.T) {
	cfg, err := Parse([]byte(`
server:
  public_url: https://picus.example.com/
database:
  password: "p@ss word"
  max_conns: 8
topology:
  interval: 0
deploy:
  registry: registry.example.com
  ports:
    http: 127.0.0.1:8443
  observability:
    bundled: false
datasources:
  grafana:
    url: http://grafana.example.com:3000
    public_url: https://grafana.example.com
`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.PublicURL != "https://picus.example.com" || cfg.Server.SiteName != "" {
		t.Fatalf("server = %+v", cfg.Server)
	}
	if cfg.Topology.Interval != 0 || cfg.Topology.SNMPInterval != 5*time.Minute {
		t.Fatalf("an explicit 0 must stay 0 while unset keys keep their defaults: %+v", cfg.Topology)
	}
	if got := cfg.Database.URL(); got != "postgres://picus:p%40ss%20word@postgres:5432/picus?pool_max_conns=8&sslmode=disable" {
		t.Fatalf("database url = %s", got)
	}
	if cfg.Deploy.Registry != "registry.example.com/" {
		t.Fatalf("registry = %q", cfg.Deploy.Registry)
	}
	// Without the bundled stack only what the file names is configured, and rules cannot be written.
	if cfg.Component("Prometheus").URL != "" || cfg.RulesDir != "" ||
		cfg.Component("Grafana").PublicURL != "https://grafana.example.com" {
		t.Fatalf("external sources = %+v, rules %q", cfg.Components, cfg.RulesDir)
	}
}

func TestUnknownKeyNamesItsPath(t *testing.T) {
	_, err := Parse([]byte("server:\n  site_name: x\n  timezon: UTC\n"))
	if err == nil || !strings.Contains(err.Error(), "server.timezon") || !strings.Contains(err.Error(), "第 3 行") {
		t.Fatalf("err = %v", err)
	}
	_, err = Parse([]byte("listen: :9090\n"))
	if err == nil || !strings.Contains(err.Error(), "未知的配置项 listen") {
		t.Fatalf("a field fixed by the image must not be settable: %v", err)
	}
}

// A key the previous release shipped in its template and this one dropped does not stop an upgrade:
// it is ignored and named, while a key that never existed is still an error.
func TestRetiredKeyIsIgnoredAndNamed(t *testing.T) {
	cfg, err := Parse([]byte("investigation:\n  # 调查结束后又有关联事件加入……\n  max_followups: 2\n  model_retries: 3\n"))
	if err != nil {
		t.Fatalf("a retired key stopped the configuration: %v", err)
	}
	if len(cfg.Retired) != 1 || cfg.Retired[0] != "investigation.max_followups" {
		t.Fatalf("retired = %v", cfg.Retired)
	}
	if cfg.Investigation.ModelRetries != 3 {
		t.Fatalf("the keys beside the retired one were lost: %+v", cfg.Investigation)
	}
	if _, err := Parse([]byte("investigation:\n  max_followup: 2\n")); err == nil || !strings.Contains(err.Error(), "未知的配置项 investigation.max_followup") {
		t.Fatalf("a misspelt key must stay an error: %v", err)
	}
}

func TestBadValuesNameTheirPath(t *testing.T) {
	for _, tc := range []struct{ yaml, want string }{
		{"database:\n  port: 70000\n", "database.port 应在 1–65535 之间"},
		{"database:\n  port: abc\n", "database.port 应为整数"},
		{"terminal:\n  idle_timeout: soon\n", "terminal.idle_timeout 应为时长"},
		{"features:\n  mcp_allow_stdio: yes please\n", "features.mcp_allow_stdio 应为 true 或 false"},
		{"server:\n  timezone: Mars/Base\n", "server.timezone"},
		{"server:\n  default_language: fr\n", "server.default_language"},
		{"server:\n  report_language: fr\n", "server.report_language"},
		{"server:\n  report_language: \"\"\n", "server.report_language"},
		{"deploy:\n  ports:\n    grafana: \"[::1]:3000\"\n", "deploy.ports.grafana"},
		{"deploy:\n  data_dir: relative/dir\n", "deploy.data_dir"},
		{"deploy:\n  project: Picus\n", "deploy.project"},
		{"knowledge:\n  embedding:\n    batch: 500\n", "knowledge.embedding.batch 应在 1–128 之间"},
		{"knowledge:\n  vector_only_min_similarity: .nan\n", "knowledge.vector_only_min_similarity"},
		{"knowledge:\n  vector_only_min_similarity: -0.01\n", "knowledge.vector_only_min_similarity"},
		{"knowledge:\n  vector_only_min_similarity: 1.01\n", "knowledge.vector_only_min_similarity"},
		{"datasources:\n  loki:\n    url: loki:3100\n", "datasources.loki.url"},
		{"server: [a, b]\n", "server 应为一组键值"},
	} {
		if _, err := Parse([]byte(tc.yaml)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q: err = %v, want %q", tc.yaml, err, tc.want)
		}
	}
}

func TestAlertRuleTenant(t *testing.T) {
	for _, tc := range []struct {
		name   string
		tenant string
		valid  bool
	}{
		{"empty", "", true},
		{"all allowed punctuation", "A9!-_.*'()", true},
		{"one character", "a", true},
		{"maximum length", strings.Repeat("a", 150), true},
		{"too long", strings.Repeat("a", 151), false},
		{"dot", ".", false},
		{"dot dot", "..", false},
		{"federated", "a|b", false},
		{"space", " a", false},
		{"slash", "a/b", false},
		{"non-ASCII", "租户", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := Parse([]byte("alerting:\n  rules:\n    tenant: \"" + tc.tenant + "\"\n"))
			if tc.valid {
				if err != nil || cfg.Alerting.Rules.Tenant != tc.tenant {
					t.Fatalf("tenant = %q, error = %v", cfg.Alerting.Rules.Tenant, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), "alerting.rules.tenant") {
				t.Fatalf("expected an alerting.rules.tenant error, got %v", err)
			}
		})
	}
}

func TestComposeEnv(t *testing.T) {
	cfg, err := Parse([]byte(`
database:
  password: dbpass
security:
  alert_webhook_token: tok
deploy:
  project: ops
  data_dir: /srv/picus/
  ports:
    http: 80
  observability:
    grafana_admin_password: gpass
`))
	if err != nil {
		t.Fatal(err)
	}
	env, err := cfg.ComposeEnv("0.1.0")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"COMPOSE_PROJECT_NAME='ops'", "COMPOSE_FILE='compose.yaml:compose.release.yaml:compose.datadir.yaml'",
		"IMAGE_TAG='0.1.0'", "DATA_ROOT='/srv/picus'", "HTTP_PORT='80'", "POSTGRES_PASSWORD='dbpass'",
		"GRAFANA_ADMIN_PASSWORD='gpass'", "ALERT_WEBHOOK_TOKEN='tok'", "POSTGRES_USER='picus'"} {
		if !strings.Contains(env, line+"\n") {
			t.Errorf("missing %s in\n%s", line, env)
		}
	}

	cfg.Database.Password = "it's"
	cfg.Deploy.Observability.GrafanaAdminPassword = ""
	_, err = cfg.ComposeEnv("latest")
	for _, want := range []string{"database.password 不能含单引号", "grafana_admin_password 不能为空", "版本号格式不正确"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want %q", err, want)
		}
	}
	cfg.Deploy.Observability.Bundled = false
	cfg.Database.Password = "x"
	env, err = cfg.ComposeEnv("0.1.0")
	if err != nil || !strings.Contains(env, "compose.external-observability.yaml") {
		t.Fatalf("without the bundled stack: %v\n%s", err, env)
	}
}

func TestLookup(t *testing.T) {
	cfg, err := Parse([]byte("security:\n  master_key: k\n"))
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{"security.master_key": "k", "terminal.idle_timeout": "10m0s", "deploy.observability.bundled": "true"} {
		if got, err := cfg.Lookup(path); err != nil || got != want {
			t.Errorf("%s = %q, %v; want %q", path, got, err, want)
		}
	}
	if _, err := cfg.Lookup("security"); err == nil {
		t.Error("a section is not a value")
	}
	if _, err := cfg.Lookup("security.nope"); err == nil {
		t.Error("unknown key must fail")
	}
}

func TestOTLPEndpoint(t *testing.T) {
	for _, value := range []string{"", "http://collector:4318", "https://otel.example.com/otlp"} {
		cfg, err := Parse([]byte("apm:\n  otlp_endpoint: \"" + value + "\"\n"))
		if err != nil {
			t.Fatal(err)
		}
		if got, err := cfg.Lookup("apm.otlp_endpoint"); err != nil || got != value || cfg.APM.OTLPEndpoint != value {
			t.Errorf("apm.otlp_endpoint = %q, lookup = %q, err = %v, want %q", cfg.APM.OTLPEndpoint, got, err, value)
		}
	}
	for _, value := range []string{"collector:4318", "ftp://collector:4318", "https://"} {
		_, err := Parse([]byte("apm:\n  otlp_endpoint: " + value + "\n"))
		if err == nil || !strings.Contains(err.Error(), "apm.otlp_endpoint") {
			t.Errorf("apm.otlp_endpoint = %q: expected a validation error, got %v", value, err)
		}
	}
}

// The files the product ships must parse: the template install.sh fills (with every key), filled the
// way it fills it, and the development stack's.
func TestShippedFilesParse(t *testing.T) {
	_, here, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(here), "..", "..", "..")
	fill := strings.NewReplacer("@DB_PASSWORD@", "0a1b", "@MASTER_KEY@", strings.Repeat("ab", 32), "@ALERT_WEBHOOK_TOKEN@", "c2d3",
		"@PROJECT@", "picus", "@REGISTRY@", "", "@DATA_DIR@", "/data/picus", "@HTTP_PORT@", "5280", "@GRAFANA_PORT@", "127.0.0.1:5281",
		"@OTLP_GRPC_PORT@", "4317", "@OTLP_HTTP_PORT@", "4318", "@GRAFANA_ADMIN_PASSWORD@", "e4f5")
	for _, name := range []string{"deploy/application.template.yaml", "deploy/config/dev/application.yaml"} {
		data, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		filled := fill.Replace(string(data))
		if strings.Contains(filled, "@") {
			t.Fatalf("%s: a placeholder install.sh does not fill is left", name)
		}
		cfg, err := Parse([]byte(filled))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if _, err := cfg.ComposeEnv("0.1.0"); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

// The lists that moved to the catalogs are no longer keys of application.yaml: an old file that
// still has them is named, not silently ignored.
func TestMovedCatalogKeysAreUnknown(t *testing.T) {
	for _, yaml := range []string{
		"agent:\n  redaction:\n    builtin_rules: true\n",
		"fusion:\n  host_rules: [\"Host*\"]\n",
		"fusion:\n  peer_labels: [deployment]\n",
		"fusion:\n  shared_labels: [job]\n",
	} {
		if _, err := Parse([]byte(yaml)); err == nil {
			t.Errorf("%q was accepted", yaml)
		}
	}
}

// Every version tools/release.sh agrees to build must be one install.sh can install.
func TestReleaseVersion(t *testing.T) {
	for _, version := range []string{"0.1.0", "0.1.0-rc.1", "0.1.3-rc.6", "0.0.1-verify-ab12cd34", "1.2.3-hotfix-2.build"} {
		if !releaseVersion.MatchString(version) {
			t.Errorf("%q is refused", version)
		}
	}
	for _, version := range []string{"latest", "0.1", "0.1.0-", "0.1.0+build", "0.1.0-rc 1", "0.1.0-rc_1", "v0.1.0"} {
		if releaseVersion.MatchString(version) {
			t.Errorf("%q is accepted", version)
		}
	}
}
