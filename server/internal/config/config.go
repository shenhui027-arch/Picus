// Package config reads the server's settings from PICUS_* environment variables.
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Listen        string // address the HTTP server binds to
	DatabaseURL   string // PostgreSQL connection string
	DataDir       string // holds files the server keeps between runs (the generated master key)
	AdminPassword string // password the first admin is created with; empty means "123456", flagged as initial
	EdgeDir       string // directory holding the picus-edge-linux-<arch> binaries served to new hosts
	EdgeImage     string // Edge image reference used in the DaemonSet manifest; optional
	SiteName      string
	SiteTimezone  string // IANA zone every timestamp in the console is shown in
	// ReportLanguage is what the model writes in when no person's language is at hand: automatic
	// investigations, and requests that did not say (zh-CN, zh-TW or en).
	ReportLanguage string
	CookieSecure   bool // set when the console is served over HTTPS
	Components     []Component
	// GrafanaPublicURL is the Grafana address the browser can reach; it may differ from the
	// in-network PICUS_GRAFANA_URL the server probes.
	GrafanaPublicURL string

	AlertWebhookToken string // shared secret Alertmanager presents to the alert webhook; the webhook refuses every call while empty
	SecretKey         string // master key that encrypts stored credentials; generated into DataDir when empty
	PublicURL         string // address users open the console at, used for links in notifications; optional

	// Topology discovery. TopologyInterval paces the traces, devices and Edge sources; 0 turns
	// background discovery off. A source's observations go stale after the larger of
	// TopologyStaleAfter and three of its intervals.
	TopologyInterval     time.Duration
	TopologySNMPInterval time.Duration
	TopologyStaleAfter   time.Duration
	// MCPAllowStdio lets administrators add MCP servers that run as a process. Off unless set: turning
	// it on is the same as letting administrators run any command in the platform's container.
	MCPAllowStdio bool
	// IMBotAllowHTTP lets the IM bot call a platform API address over plain http. Only for checking
	// against the local fake platforms: the application secret travels to that address.
	IMBotAllowHTTP bool

	// Remote terminal: a session ends after TerminalIdleTimeout without keystrokes, its recording
	// keeps at most TerminalRecordingMaxMB of output and is deleted TerminalRecordingRetentionDays
	// days after the session ended.
	TerminalIdleTimeout            time.Duration
	TerminalRecordingMaxMB         int
	TerminalRecordingRetentionDays int

	// The steps of a finished investigation are deleted InvestigationProcessRetentionDays days after it
	// finished; the report stays, with the calls its evidence and candidates point at.
	InvestigationProcessRetentionDays int

	// Custom alert rules: the server writes them into RulesDir, which Prometheus loads, and asks
	// Prometheus to reload at PrometheusReloadURL. Rules are editable only with both set.
	RulesDir            string
	PrometheusReloadURL string

	KnowledgeIndex IndexConfig
	TraceIntervals int // release intervals read by one trace call
}

// IndexConfig bounds the work sent to the embedding service by one indexing round.
type IndexConfig struct {
	Batch           int
	Concurrency     int
	TokensPerMinute int
	RequestTimeout  time.Duration
	RoundTimeout    time.Duration
}

// Component is one part of the bundled observability stack and the path that reports its readiness.
type Component struct {
	Name      string
	Role      string
	URL       string // empty when not configured
	ReadyPath string
	// PublicURL is the address the browser can reach; only Grafana has one.
	PublicURL string
	// AuthHeader is the Authorization header value sent to the component; empty sends none.
	// Environment settings never carry one, administrators add it in the console.
	AuthHeader string
}

// Component returns the named component with its address cleaned of a trailing slash.
// An unknown name gives the zero value.
func (c Config) Component(name string) Component {
	for _, component := range c.Components {
		if component.Name == name {
			component.URL = strings.TrimRight(component.URL, "/")
			if name == "Grafana" {
				component.PublicURL = c.GrafanaPublicURL
			}
			return component
		}
	}
	return Component{}
}

func Load() (Config, error) {
	cfg := Config{
		Listen:         env("PICUS_LISTEN", ":8080"),
		DatabaseURL:    os.Getenv("PICUS_DATABASE_URL"),
		DataDir:        env("PICUS_DATA_DIR", "/data"),
		AdminPassword:  os.Getenv("PICUS_ADMIN_PASSWORD"),
		EdgeDir:        env("PICUS_EDGE_DIR", "/usr/local/share/picus/edge"),
		EdgeImage:      os.Getenv("PICUS_EDGE_IMAGE"),
		SiteName:       env("PICUS_SITE_NAME", "默认站点"),
		SiteTimezone:   env("PICUS_SITE_TIMEZONE", "Asia/Shanghai"),
		ReportLanguage: env("PICUS_REPORT_LANGUAGE", "zh-CN"),
		CookieSecure:   os.Getenv("PICUS_COOKIE_SECURE") == "true",

		AlertWebhookToken: os.Getenv("PICUS_ALERT_WEBHOOK_TOKEN"),
		SecretKey:         os.Getenv("PICUS_SECRET_KEY"),
		PublicURL:         strings.TrimRight(os.Getenv("PICUS_PUBLIC_URL"), "/"),
		MCPAllowStdio:     os.Getenv("PICUS_MCP_ALLOW_STDIO") == "true",
		IMBotAllowHTTP:    os.Getenv("PICUS_IMBOT_ALLOW_HTTP") == "true",

		RulesDir:            os.Getenv("PICUS_RULES_DIR"),
		PrometheusReloadURL: os.Getenv("PICUS_PROMETHEUS_RELOAD_URL"),
		Components: []Component{
			{Name: "Prometheus", Role: "指标与告警规则", URL: os.Getenv("PICUS_PROMETHEUS_URL"), ReadyPath: "/-/ready"},
			{Name: "Loki", Role: "日志", URL: os.Getenv("PICUS_LOKI_URL"), ReadyPath: "/ready"},
			{Name: "Tempo", Role: "调用链", URL: os.Getenv("PICUS_TEMPO_URL"), ReadyPath: "/ready"},
			{Name: "Alertmanager", Role: "告警路由", URL: os.Getenv("PICUS_ALERTMANAGER_URL"), ReadyPath: "/-/ready"},
			{Name: "Grafana", Role: "看板与深入分析", URL: os.Getenv("PICUS_GRAFANA_URL"), ReadyPath: "/api/health"},
		},
	}
	cfg.GrafanaPublicURL = strings.TrimRight(os.Getenv("PICUS_GRAFANA_PUBLIC_URL"), "/")
	if cfg.DatabaseURL == "" {
		return cfg, fmt.Errorf("PICUS_DATABASE_URL is required")
	}
	if _, err := time.LoadLocation(cfg.SiteTimezone); err != nil {
		return cfg, fmt.Errorf("PICUS_SITE_TIMEZONE %q is not a known time zone: %w", cfg.SiteTimezone, err)
	}
	if cfg.ReportLanguage != "zh-CN" && cfg.ReportLanguage != "zh-TW" && cfg.ReportLanguage != "en" {
		return cfg, fmt.Errorf("PICUS_REPORT_LANGUAGE %q is not one of zh-CN, zh-TW, en", cfg.ReportLanguage)
	}
	for _, d := range []struct {
		key, fallback string
		into          *time.Duration
	}{
		{"PICUS_TOPOLOGY_INTERVAL", "1m", &cfg.TopologyInterval},
		{"PICUS_TOPOLOGY_SNMP_INTERVAL", "5m", &cfg.TopologySNMPInterval},
		{"PICUS_TOPOLOGY_STALE_AFTER", "10m", &cfg.TopologyStaleAfter},
	} {
		value, err := time.ParseDuration(env(d.key, d.fallback))
		if err != nil || value < 0 {
			return cfg, fmt.Errorf("%s must be a non-negative duration such as 1m: %q", d.key, os.Getenv(d.key))
		}
		*d.into = value
	}
	idle, err := time.ParseDuration(env("PICUS_TERMINAL_IDLE_TIMEOUT", "10m"))
	if err != nil || idle <= 0 {
		return cfg, fmt.Errorf("PICUS_TERMINAL_IDLE_TIMEOUT must be a positive duration such as 10m: %q", os.Getenv("PICUS_TERMINAL_IDLE_TIMEOUT"))
	}
	cfg.TerminalIdleTimeout = idle
	for _, n := range []struct {
		key, fallback string
		into          *int
	}{
		{"PICUS_TERMINAL_RECORDING_MAX_MB", "16", &cfg.TerminalRecordingMaxMB},
		{"PICUS_TERMINAL_RECORDING_RETENTION_DAYS", "90", &cfg.TerminalRecordingRetentionDays},
		{"PICUS_INVESTIGATION_PROCESS_RETENTION_DAYS", "90", &cfg.InvestigationProcessRetentionDays},
	} {
		value, err := strconv.Atoi(env(n.key, n.fallback))
		if err != nil || value < 1 {
			return cfg, fmt.Errorf("%s must be a positive whole number: %q", n.key, os.Getenv(n.key))
		}
		*n.into = value
	}
	for _, n := range []struct {
		key, fallback string
		min, max      int
		into          *int
	}{
		// CPU bge-m3 handles about one input per second: start at batch 16, concurrency 1;
		// lower the batch when a request times out but the service still answers a short probe.
		{"PICUS_KNOWLEDGE_EMBED_BATCH", "16", 1, 128, &cfg.KnowledgeIndex.Batch},
		{"PICUS_KNOWLEDGE_EMBED_CONCURRENCY", "1", 1, 4, &cfg.KnowledgeIndex.Concurrency},
		{"PICUS_KNOWLEDGE_EMBED_TOKENS_PER_MINUTE", "0", 0, 0, &cfg.KnowledgeIndex.TokensPerMinute},
		{"PICUS_TRACE_INTERVALS", "5", 1, 40, &cfg.TraceIntervals},
	} {
		value, err := strconv.Atoi(env(n.key, n.fallback))
		if err != nil || value < n.min || (n.max != 0 && value > n.max) {
			if n.max != 0 {
				return cfg, fmt.Errorf("%s must be a whole number between %d and %d", n.key, n.min, n.max)
			}
			return cfg, fmt.Errorf("%s must be a non-negative whole number", n.key)
		}
		*n.into = value
	}
	return cfg, nil
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
