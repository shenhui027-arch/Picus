// Package config reads the server's settings from application.yaml.
//
// Runtime settings come from the file. Native installations supply their installation
// directory via PICUS_NATIVE_HOME to resolve the paths otherwise provided by the image.
// Keys are checked strictly, so a misspelt key is an error naming it instead of a silently ignored line.
// docs/部署.md lists every key with its default.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"picus/internal/catalog"
)

// DefaultPath is where the platform container finds the file.
const DefaultPath = "/etc/picus/application.yaml"

type Config struct {
	// Retired lists the keys of the file that an earlier version read and this one no longer does. They
	// are ignored, so a configuration written for the previous version still loads after an upgrade.
	Retired []string `yaml:"-"`

	Server      Server      `yaml:"server"`
	Logging     Logging     `yaml:"logging"`
	Database    Database    `yaml:"database"`
	Security    Security    `yaml:"security"`
	Datasources Datasources `yaml:"datasources"`
	APM         APM         `yaml:"apm"`
	Topology    Topology    `yaml:"topology"`
	Terminal    Terminal    `yaml:"terminal"`
	Retention   Retention   `yaml:"retention"`
	Changes     struct {
		RetentionDays int `yaml:"retention_days"`
		// DraftRetentionDays: change skill drafts not updated for this long are deleted.
		DraftRetentionDays int `yaml:"draft_retention_days"`
		// AuditRetentionDays: finished change runs and their steps are kept this
		// long; at least 365 (design §8 decision 5).
		AuditRetentionDays int `yaml:"audit_retention_days"`
		// BackupRetentionDays: how long a configuration restore point stays on the host; sent to the
		// Edge with every change step, which deletes the point at the expiry in its own receipt.
		BackupRetentionDays int `yaml:"backup_retention_days"`
	} `yaml:"changes"`
	Investigation Investigation `yaml:"investigation"`
	Pages         Pages         `yaml:"pages"`
	Notifications Notifications `yaml:"notifications"`
	Alerting      Alerting      `yaml:"alerting"`
	Fusion        Fusion        `yaml:"fusion"`
	Agent         Agent         `yaml:"agent"`
	Skills        Skills        `yaml:"skills"`
	Knowledge     Knowledge     `yaml:"knowledge"`
	Edge          Edge          `yaml:"edge"`
	Features      Features      `yaml:"features"`
	Deploy        Deploy        `yaml:"deploy"`
	Restarts      Restarts      `yaml:"restarts"`
	HostSecurity  HostSecurity  `yaml:"host_security"`
	Approval      Approval      `yaml:"approval"`
	Catalog       Catalog       `yaml:"catalog"`

	// Fixed by the platform image, not read from the file.
	Listen  string `yaml:"-"` // address the HTTP server binds to
	DataDir string `yaml:"-"` // files the server keeps between runs (the generated master key)
	EdgeDir string `yaml:"-"` // the picus-edge-linux-<arch> binaries served to new hosts

	// Worked out by Parse from the sections above.
	Components []Component `yaml:"-"`
	// Custom alert rules: the server writes them into RulesDir, which Prometheus loads, and asks
	// Prometheus to reload at PrometheusReloadURL. Set only with the bundled Prometheus.
	RulesDir              string `yaml:"-"`
	PrometheusReloadURL   string `yaml:"-"`
	AlertmanagerConfigDir string `yaml:"-"`
	AlertmanagerReloadURL string `yaml:"-"`
}

type Server struct {
	PublicURL       string `yaml:"public_url"` // address users open the console at, used for links in notifications
	SiteName        string `yaml:"site_name"`
	Timezone        string `yaml:"timezone"`         // IANA zone every timestamp in the console is shown in
	DefaultLanguage string `yaml:"default_language"` // site fallback for the console and unattended reports
	// ReportLanguage is what the model writes in when no person's language is at hand: automatic
	// investigations, and requests that did not say (zh-CN, zh-TW or en).
	ReportLanguage string `yaml:"report_language"`
	CookieSecure   bool   `yaml:"cookie_secure"` // set when the console is served over HTTPS
	// TrustedProxies lists proxy IPs or CIDRs whose X-Forwarded-For / X-Real-IP headers are trusted.
	TrustedProxies []string `yaml:"trusted_proxies"`
}

type Pages struct {
	RetentionDays int `yaml:"retention_days"`
	MaxVersions   int `yaml:"max_versions"`
}

type Database struct {
	Host     string `yaml:"host"`
	Port     int    `yaml:"port"`
	Name     string `yaml:"name"`
	User     string `yaml:"user"`
	Password string `yaml:"password"`
	SSLMode  string `yaml:"sslmode"`
	MaxConns int    `yaml:"max_conns"` // 0 leaves the pool size to the driver
}

// URL is the connection string for the pool.
func (d Database) URL() string {
	q := url.Values{"sslmode": {d.SSLMode}}
	if d.MaxConns > 0 {
		q.Set("pool_max_conns", strconv.Itoa(d.MaxConns))
	}
	u := url.URL{Scheme: "postgres", User: url.UserPassword(d.User, d.Password),
		Host: net.JoinHostPort(d.Host, strconv.Itoa(d.Port)), Path: "/" + d.Name, RawQuery: q.Encode()}
	return u.String()
}

type Security struct {
	MasterKey            string `yaml:"master_key"`             // encrypts stored credentials; generated into DataDir when empty
	InitialAdminPassword string `yaml:"initial_admin_password"` // the first admin's password; empty means "123456", flagged as initial
	AlertWebhookToken    string `yaml:"alert_webhook_token"`    // Alertmanager presents it to the alert webhook; empty refuses every call
}

// Datasources are the defaults for the observability sources; what an administrator saves in the
// console takes their place.
type Datasources struct {
	Prometheus   Source        `yaml:"prometheus"`
	Loki         LokiSource    `yaml:"loki"`
	Tempo        Source        `yaml:"tempo"`
	Alertmanager Source        `yaml:"alertmanager"`
	Grafana      GrafanaSource `yaml:"grafana"`
}

type Source struct {
	URL string `yaml:"url"`
}

type LokiSource struct {
	URL           string   `yaml:"url"`
	ServiceLabels []string `yaml:"service_labels"`
}

func DefaultLokiServiceLabels() []string {
	return []string{"service_name", "app", "application", "container", "job"}
}

var lokiLabelName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

const DefaultApdexThreshold = 500 * time.Millisecond

type APM struct {
	ApdexThreshold time.Duration `yaml:"apdex_threshold"`
	// OTLPEndpoint is the OTLP/HTTP address programs send traces to (SDK, agent or OBI); empty
	// derives it from the bundled collector's published port.
	OTLPEndpoint string   `yaml:"otlp_endpoint"`
	Profiles     Profiles `yaml:"profiles"`
}

type Profiles struct {
	Provider     string `yaml:"provider"`
	URL          string `yaml:"url"`
	ServiceLabel string `yaml:"service_label"`
	ProfileType  string `yaml:"profile_type"`
}

type GrafanaSource struct {
	URL       string `yaml:"url"`
	PublicURL string `yaml:"public_url"` // the address the browser can reach; URL is what the server probes
}

const DefaultTCPRTTMaxRows = 500000

// Topology discovery. Interval paces the traces, devices, Edge and cluster sources; 0 turns background
// discovery off. Nodes and non-traffic relations follow the freshness windows: Freshness[source]
// when set, else FreshnessFactor runs of the source.
type Topology struct {
	TCPRTTMaxRows    int           `yaml:"tcp_rtt_max_rows"`
	Interval         time.Duration `yaml:"interval"`
	SNMPInterval     time.Duration `yaml:"snmp_interval"`
	FreshnessFactor  int           `yaml:"freshness_factor"`
	Freshness        Freshness     `yaml:"freshness"`
	EdgeIdleAfter    time.Duration `yaml:"edge_idle_after"`
	EdgeRetention    time.Duration `yaml:"edge_retention"`
	TraceOnlySilence time.Duration `yaml:"trace_only_silence"`
	AgentMaxNodes    int           `yaml:"agent_max_nodes"`
	AgentMaxEdges    int           `yaml:"agent_max_edges"`
}

// Freshness sets a source's freshness window outright; 0 leaves it at FreshnessFactor runs.
type Freshness struct {
	Edge    time.Duration `yaml:"edge"`
	Traces  time.Duration `yaml:"traces"`
	Kube    time.Duration `yaml:"kube"`
	SNMP    time.Duration `yaml:"snmp"`
	Devices time.Duration `yaml:"devices"`
}

// BySource is the windows set, by source name.
func (f Freshness) BySource() map[string]time.Duration {
	out := map[string]time.Duration{}
	for source, window := range map[string]time.Duration{"edge": f.Edge, "traces": f.Traces, "kube": f.Kube, "snmp": f.SNMP, "devices": f.Devices} {
		if window > 0 {
			out[source] = window
		}
	}
	return out
}

// Restart records of services, containers, pods and bare processes, kept RetentionDays days. An
// abnormal restart (a crash, a signal, OOM, a watchdog timeout) opens an incident even when the
// object came straight back: Single for one, resolved at once since it is up again; Loop when
// LoopCount happen within LoopWindow or the service manager gives up, left open. Notify false keeps
// that incident off the notification channels. A restart a person asked for opens none.
type Restarts struct {
	RetentionDays int             `yaml:"retention_days"`
	Single        RestartIncident `yaml:"single"`
	Loop          RestartIncident `yaml:"loop"`
	LoopCount     int             `yaml:"loop_count"`
	LoopWindow    time.Duration   `yaml:"loop_window"`
}

// Host scans: the scan tasks, their schedules and which rules are on live in the database (the
// console sets them); Enabled false stops every scan. Incident says, per finding level, at which
// severity (P1–P4) a finding opens an incident; empty opens none. Notify false keeps those incidents
// off the notification channels. Closed findings and finished scan runs are kept RetentionDays days.
type HostSecurity struct {
	Enabled       bool                 `yaml:"enabled"`
	RetentionDays int                  `yaml:"retention_days"`
	Incident      HostSecurityIncident `yaml:"incident"`
	Notify        bool                 `yaml:"notify"`
}

type HostSecurityIncident struct {
	Critical string `yaml:"critical"`
	High     string `yaml:"high"`
	Medium   string `yaml:"medium"`
	Low      string `yaml:"low"`
}

// Severity is the incident severity for a finding level, empty when that level opens none.
func (i HostSecurityIncident) Severity(level string) string {
	return map[string]string{"critical": i.Critical, "high": i.High, "medium": i.Medium, "low": i.Low}[level]
}

type RestartIncident struct {
	Severity string `yaml:"severity"` // P1 (most severe) to P4
	Notify   bool   `yaml:"notify"`
}

// Remote terminal: a session ends after IdleTimeout without keystrokes, its recording keeps at most
// RecordingMaxMB of output and is deleted RecordingRetentionDays days after the session ended.
// Approval is who may decide a request. AllowSelfApproval lets the requester (or the author of the
// workflow that proposed it) decide it too, for a site with one operator; off by default.
type Approval struct {
	AllowSelfApproval bool `yaml:"allow_self_approval"`
}

type Terminal struct {
	IdleTimeout            time.Duration `yaml:"idle_timeout"`
	RecordingMaxMB         int           `yaml:"recording_max_mb"`
	RecordingRetentionDays int           `yaml:"recording_retention_days"`
}

// The steps of a finished investigation are deleted ProcessRetentionDays days after it finished;
// the report stays, with the calls its evidence and candidates point at.
type Investigation struct {
	ProcessRetentionDays int `yaml:"process_retention_days"`
	// An investigation that fails because the model could not be reached for a passing reason (down,
	// a server error, throttled, an answer cut off or timed out) is queued again ModelRetries times at
	// most, ModelRetryBackoff later, doubling each time. 0 retries fails it at once.
	ModelRetries      int           `yaml:"model_retries"`
	ModelRetryBackoff time.Duration `yaml:"model_retry_backoff"`
	// ChangeLookback is how far before an incident episode its platform changes are read.
	ChangeLookback time.Duration `yaml:"change_lookback"`
	// MaxReportRejections is how many submitted reports may be sent back by validation before the
	// investigation stops with what it has; the same report sent back twice in a row stops it at once.
	MaxReportRejections int `yaml:"max_report_rejections"`
	// TokenBudget is the soft budget of the input tokens of one investigation, cached input, the
	// specialists and retries included: near it the investigation
	// concludes with the evidence it has (agent.Limits.MaxInputTokens). 0: no budget.
	TokenBudget int `yaml:"token_budget"`
	// An automatic investigation of a fault group waits ConvergenceWait (ConvergenceWaitP1 when the
	// group holds a P1) before it starts, so the related alerts arriving meanwhile are in it.
	ConvergenceWait   time.Duration `yaml:"convergence_wait"`
	ConvergenceWaitP1 time.Duration `yaml:"convergence_wait_p1"`
	// A fault group spanning at least ImpactObjects distinct objects is investigated automatically
	// whatever its severity (0: severity alone decides).
	ImpactObjects int `yaml:"impact_objects"`
	// A fault group that reaches its users (an entry service is among its objects, or depends on one of
	// them within fusion.hops) is investigated automatically as if it were ImpactSeverity, when its own
	// severity is lower ("": severity and impact_objects alone decide).
	ImpactSeverity string `yaml:"impact_severity"`
	// A low-severity incident a fault group was skipped for (below every severity automatic investigation
	// is on for, P4 aside) that stays unresolved PersistAfter gets the group investigated automatically,
	// once (0: off).
	PersistAfter time.Duration `yaml:"persist_after"`
}

type Retention struct {
	IncidentsDays         int `yaml:"incidents_days"`
	NotifyDeliveriesDays  int `yaml:"notify_deliveries_days"`
	AuditDays             int `yaml:"audit_days"`
	TopologyChangesDays   int `yaml:"topology_changes_days"`
	LocalAlertsDays       int `yaml:"local_alerts_days"`
	ManagedDeliveriesDays int `yaml:"managed_deliveries_days"`
}

// Notifications controls when recovered alerts are settled and which notifications Picus sends.
type Notifications struct {
	ResolveStabilityWindow time.Duration `yaml:"resolve_stability_window"`
	// Mode is NotifyFull (Picus sends every alert card; Alertmanager routes only to Picus) or
	// NotifyConclusionsOnly (Alertmanager keeps notifying people itself; Picus sends only the
	// conclusions of its investigations).
	Mode  string             `yaml:"mode"`
	Email EmailNotifications `yaml:"email"`
}

// The notification modes (notifications.mode).
const (
	NotifyFull            = "full"
	NotifyConclusionsOnly = "conclusions_only"
)

// Fusion decides which incidents belong to one fault group (package incidents, fusion.go). A new or
// reopened incident joins the group of the most related incident that is going on or recovered less
// than Window ago, when the score of their relation reaches Threshold; otherwise it is a group of its own.
type Fusion struct {
	// Window is how long a recovered incident can reopen or draw related ones, and what "close in
	// time" is: a topology or peer relation between incidents that started further apart counts half.
	Window    time.Duration `yaml:"window"`
	MaxAge    time.Duration `yaml:"max_age"`   // zero lets old episodes attract new incidents
	Hops      int           `yaml:"hops"`      // topology hops within which two objects count as related
	Threshold int           `yaml:"threshold"` // the score at which two incidents are one fault
	// MergeThreshold is the score at which an incident related to more than one group merges the others
	// into the one it joins; under Threshold it acts as Threshold.
	MergeThreshold int `yaml:"merge_threshold"`
	// The rule name globs of host faults and the peer and shared labels are a catalog of package
	// incidents (fusioncatalog/ plus the site's catalog.d/fusion/), not configuration.
	Weights FusionWeights `yaml:"weights"`
	// An incident is flapping if at least FlappingCount episodes of its rule and object started within
	// FlappingLookback and recovered by alert in less than FlappingDuration each.
	FlappingLookback time.Duration `yaml:"flapping_lookback"`
	FlappingCount    int           `yaml:"flapping_count"`
	FlappingDuration time.Duration `yaml:"flapping_duration"`
}

// FusionWeights are the scores of the signals. Of the object and topology signals the strongest
// counts; the shared labels and closeness in time are added to it.
type FusionWeights struct {
	SameObject  int `yaml:"same_object"`  // the same object (rule aside)
	SameNode    int `yaml:"same_node"`    // two objects that are one topology node (an instance and its host)
	RunsOn      int `yaml:"runs_on"`      // one runs on or is part of the other (a service and its host)
	Calls       int `yaml:"calls"`        // one calls or depends on the other
	CoLocated   int `yaml:"co_located"`   // both run on one host
	Network     int `yaml:"network"`      // linked over the network (a host and its switch)
	SameService int `yaml:"same_service"` // service-wide and component incidents of the same service
	PeerLabel   int `yaml:"peer_label"`   // members of one group by a peer label
	SharedLabel int `yaml:"shared_label"` // per shared label
	SharedMax   int `yaml:"shared_max"`   // at most, over all shared labels
	CloseInTime int `yaml:"close_in_time"`
	PerHop      int `yaml:"per_hop"` // taken off per hop beyond the first
}

// Agent tunes the tool-calling loop shared by the assistant, the investigations and the workflows.
// The redaction of what tools return is chosen in catalog.d/redaction/ (package redact).
type Agent struct {
	// ToolConcurrency read-only tool calls of one model turn run at once, at most; 1 runs them in turn.
	ToolConcurrency int `yaml:"tool_concurrency"`
	// MCPConcurrentReads lets the read-only tools of external MCP servers run at once like the built-in
	// ones; false runs each of their calls alone, for a server or a data source behind it that does not
	// take several queries at once.
	MCPConcurrentReads bool `yaml:"mcp_concurrent_reads"`
	// Verdicts are the rules by which a query that found nothing wrong is given to the model as one
	// sentence instead of its whole result.
	Verdicts AgentVerdicts `yaml:"verdicts"`
}

type AgentVerdicts struct {
	Enabled bool `yaml:"enabled"`
	// A metric series is steady when no point strays further than this percentage from its median.
	MetricDeviationPercent int `yaml:"metric_deviation_percent"`
	// Log lines at warn or worse (or reading like an error) tolerated before a result is not normal.
	LogWarnLines int `yaml:"log_warn_lines"`
	// Failed traces tolerated before a result is not normal.
	TraceErrors int `yaml:"trace_errors"`
}

// Skills are the directories the troubleshooting skills are read from (package skills).
type Skills struct {
	// BuiltinDir holds the skills shipped with the product; an upgrade replaces it.
	BuiltinDir string `yaml:"builtin_dir"`
	// UserDirs hold the site's own skills. A skill here replaces one of the same name in BuiltinDir,
	// and a later directory replaces an earlier one.
	UserDirs []string `yaml:"user_dirs"`
	// RescanInterval is how often the directories are read again for added, changed and removed skills.
	RescanInterval time.Duration `yaml:"rescan_interval"`
	// Tools configures the read-only skill tools run by the Edge.
	Tools SkillTools `yaml:"tools"`
}

type SkillTools struct {
	// Enabled is the master switch; off, no skill tool is listed or can be called.
	Enabled bool `yaml:"enabled"`
	// Diagnostic permits model-written, policy-checked diagnostic requests.
	Diagnostic bool `yaml:"diagnostic"`
	// MaxCallsPerRun bounds the calls of one run of the assistant or an investigation.
	MaxCallsPerRun int `yaml:"max_calls_per_run"`
}

// Dirs lists the directories in the order they are read: the built-in one, then the user ones.
func (s Skills) Dirs() []string {
	return append([]string{s.BuiltinDir}, s.UserDirs...)
}

type Knowledge struct {
	Embedding               IndexConfig     `yaml:"embedding"`
	VectorOnlyMinSimilarity float32         `yaml:"vector_only_min_similarity"` // 0 disables the floor
	TraceIntervals          int             `yaml:"trace_intervals"`            // release intervals read by one trace call
	RepoCache               RepoCacheConfig `yaml:"repo_cache"`
}

type RepoCacheConfig struct {
	PerSourceMB int `yaml:"per_source_mb"`
	TotalMB     int `yaml:"total_mb"`
}

// IndexConfig bounds the work sent to the embedding service by one indexing round.
type IndexConfig struct {
	Batch           int           `yaml:"batch"`
	Concurrency     int           `yaml:"concurrency"`
	TokensPerMinute int           `yaml:"tokens_per_minute"` // 0 leaves the token budget unlimited
	RequestTimeout  time.Duration `yaml:"-"`
	RoundTimeout    time.Duration `yaml:"-"`
}

type Edge struct {
	// Image is the Edge image in the Kubernetes DaemonSet manifest. Empty means the image shipped with
	// this version, under deploy.registry.
	Image string `yaml:"image"`
}

type Features struct {
	// MCPAllowStdio lets administrators add MCP servers that run as a process: the same as letting
	// them run any command in the platform's container.
	MCPAllowStdio bool `yaml:"mcp_allow_stdio"`
	// IMBotAllowHTTP lets the IM bot call a platform API address over plain http. Only for checking
	// against the local fake platforms: the application secret travels to that address.
	IMBotAllowHTTP bool `yaml:"imbot_allow_http"`
}

// Deploy is read by install.sh (through ComposeEnv), not by the running server, except Registry and
// Observability.Bundled, which decide defaults above.
type Deploy struct {
	Project       string        `yaml:"project"`
	Registry      string        `yaml:"registry"`
	DataDir       string        `yaml:"data_dir"`
	Ports         Ports         `yaml:"ports"`
	Observability Observability `yaml:"observability"`
}

// Ports are published on the host: a port, or IP:port to bind one address.
type Ports struct {
	HTTP     string `yaml:"http"`
	Grafana  string `yaml:"grafana"`
	OTLPGRPC string `yaml:"otlp_grpc"`
	OTLPHTTP string `yaml:"otlp_http"`
}

type Observability struct {
	Bundled              bool   `yaml:"bundled"`
	MetricsRetention     string `yaml:"metrics_retention"`
	GrafanaAdminPassword string `yaml:"grafana_admin_password"`
}

// Component is one observability source and the read that checks it.
type Component struct {
	Name string
	Role string
	URL  string // empty when not configured
	// AutoDiscover marks a fallback address with no declared stack or source. Its first
	// successful probe confirms this dependency exists before outages can raise alerts.
	AutoDiscover bool   `json:"-"`
	Discovered   bool   `json:"-"` // this fallback previously answered a live probe
	Disabled     bool   `json:"-"` // an administrator saved an empty address
	Revision     uint64 `json:"-"` // invalidates probes still in flight during a settings change
	// ProbePath is a real, cheap read the status checks send rather than a readiness endpoint: a
	// compatible backend or a Grafana proxy answers queries without having one.
	ProbePath string
	// PublicURL is the address the browser can reach; only Grafana has one.
	PublicURL string
	// AuthHeader is the Authorization header value sent to the component; empty sends none.
	// The configuration file never carries one, administrators add it in the console.
	AuthHeader string
	// Label names the source in query results and evidence: "Grafana · <data source name>" for a
	// source reached through Grafana, else the address's host. Set by the data source settings.
	Label string
	// Explore is how Grafana Explore opens this source; nil when the configured Grafana cannot show it.
	Explore *ExploreRef
}

// ExploreRef identifies a data source inside Grafana, for Explore links.
type ExploreRef struct {
	UID   string `json:"uid"`
	Type  string `json:"type"`
	OrgID int64  `json:"org_id"`
}

// Component returns the named component with its address cleaned of a trailing slash.
// An unknown name gives the zero value.
func (c Config) Component(name string) Component {
	for _, component := range c.Components {
		if component.Name == name {
			component.URL = strings.TrimRight(component.URL, "/")
			return component
		}
	}
	return Component{}
}

// Defaults is the configuration of an empty file.
func Defaults() Config {
	cfg := Config{
		Datasources: Datasources{Loki: LokiSource{ServiceLabels: DefaultLokiServiceLabels()}},
		APM:         APM{ApdexThreshold: DefaultApdexThreshold, Profiles: Profiles{ServiceLabel: "service_name"}},
		Server:      Server{Timezone: "Asia/Shanghai", DefaultLanguage: "zh-CN", ReportLanguage: "zh-CN"},
		Logging:     defaultLogging(),
		Database:    Database{Host: "postgres", Port: 5432, Name: "picus", User: "picus", SSLMode: "disable"},
		Topology: Topology{Interval: time.Minute, SNMPInterval: 5 * time.Minute, FreshnessFactor: 3, TCPRTTMaxRows: DefaultTCPRTTMaxRows,
			EdgeIdleAfter: 168 * time.Hour, EdgeRetention: 720 * time.Hour, TraceOnlySilence: 30 * time.Minute,
			AgentMaxNodes: 30, AgentMaxEdges: 60},
		Terminal: Terminal{IdleTimeout: 10 * time.Minute, RecordingMaxMB: 16, RecordingRetentionDays: 90},
		Pages:    Pages{RetentionDays: 180, MaxVersions: 20},
		Retention: Retention{IncidentsDays: 365, NotifyDeliveriesDays: 90, AuditDays: 365,
			TopologyChangesDays: 90, LocalAlertsDays: 90, ManagedDeliveriesDays: 180},

		Investigation: Investigation{ProcessRetentionDays: 90, ModelRetries: 2, ModelRetryBackoff: 2 * time.Minute, ChangeLookback: 6 * time.Hour, MaxReportRejections: 5,
			TokenBudget: 500000, ConvergenceWait: 45 * time.Second, ConvergenceWaitP1: 20 * time.Second, ImpactObjects: 3, ImpactSeverity: "P2", PersistAfter: 15 * time.Minute},
		Notifications: Notifications{ResolveStabilityWindow: 10 * time.Minute, Mode: NotifyFull, Email: defaultEmailNotifications()},
		Alerting:      defaultAlerting(),
		Fusion: Fusion{Window: 10 * time.Minute, MaxAge: 6 * time.Hour, Hops: 2, Threshold: 50, MergeThreshold: 70,
			Weights: FusionWeights{SameObject: 100, SameNode: 100, RunsOn: 80, Calls: 70, CoLocated: 60, Network: 60, SameService: 60,
				PeerLabel: 40, SharedLabel: 10, SharedMax: 20, CloseInTime: 10, PerHop: 15},
			FlappingLookback: 24 * time.Hour, FlappingCount: 3, FlappingDuration: 2 * time.Minute},
		Agent: Agent{ToolConcurrency: 4, MCPConcurrentReads: true, Verdicts: AgentVerdicts{Enabled: true, MetricDeviationPercent: 50}},
		Skills: Skills{BuiltinDir: "/usr/local/share/picus/skills", UserDirs: []string{"/data/skills"}, RescanInterval: 10 * time.Second,
			Tools: SkillTools{Enabled: true, Diagnostic: true, MaxCallsPerRun: 30}},
		// CPU bge-m3 handles about one input per second: start at batch 16, concurrency 1;
		// lower the batch when a request times out but the service still answers a short probe.
		Knowledge: Knowledge{Embedding: IndexConfig{Batch: 16, Concurrency: 1}, TraceIntervals: 5,
			RepoCache: RepoCacheConfig{PerSourceMB: 1024, TotalMB: 4096}},
		Deploy: Deploy{Project: "picus", Ports: Ports{HTTP: "5280", Grafana: "5281", OTLPGRPC: "4317", OTLPHTTP: "4318"},
			Observability: Observability{Bundled: true, MetricsRetention: "30d"}},
		Restarts: Restarts{RetentionDays: 90, Single: RestartIncident{Severity: "P4"}, Loop: RestartIncident{Severity: "P3", Notify: true},
			LoopCount: 3, LoopWindow: 10 * time.Minute},
		HostSecurity: HostSecurity{Enabled: true, RetentionDays: 90, Notify: true,
			Incident: HostSecurityIncident{Critical: "P2", High: "P3"}},

		Catalog: Catalog{Dir: catalog.DefaultDir},

		Listen: ":8080", DataDir: "/data", EdgeDir: "/usr/local/share/picus/edge",
	}
	cfg.Changes.RetentionDays = 90
	cfg.Changes.DraftRetentionDays = 30
	cfg.Changes.AuditRetentionDays = 365
	cfg.Changes.BackupRetentionDays = 7
	return cfg
}

// Load reads and checks the file at path.
func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("读取配置文件失败：%w", err)
	}
	cfg, err := Parse(data)
	if err == nil {
		err = configureNative(&cfg, os.Getenv("PICUS_NATIVE_HOME"))
	}
	if err != nil {
		return Config{}, fmt.Errorf("配置文件 %s：%w", path, err)
	}
	return cfg, nil
}

// Parse reads a configuration: unset keys take their defaults; an unknown key or a bad value is an
// error naming the key.
func Parse(data []byte) (Config, error) {
	cfg := Defaults()
	cfg.Server.ReportLanguage = "" // A missing override follows the decoded site default.
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return cfg, fmt.Errorf("不是有效的 YAML：%w", err)
	}
	var keys fileKeys
	if len(doc.Content) > 0 {
		if err := checkNode(doc.Content[0], reflect.TypeOf(cfg), "", &keys); err != nil {
			return cfg, err
		}
		// checkNode may have normalised values; decode what it left.
		checked, err := yaml.Marshal(&doc)
		if err != nil {
			return cfg, err
		}
		dec := yaml.NewDecoder(bytes.NewReader(checked))
		dec.KnownFields(true)
		if err := dec.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
			return cfg, err
		}
	}
	cfg.Retired = keys.retired
	if err := cfg.finish(keys.bundled); err != nil {
		return cfg, err
	}
	return cfg, nil
}

// retiredKeys are keys earlier releases shipped in their template that this one no longer reads. Keep a
// key here for as long as an installation may still carry it; a key that never shipped stays unknown.
var retiredKeys = map[string]bool{
	"investigation.max_followups": true, // follow-up investigations after the end: replaced by live notes
}

var durationType = reflect.TypeOf(time.Duration(0))

type fileKeys struct {
	retired []string
	bundled bool // deploy.observability.bundled was explicitly set
}

// checkNode walks the document against the struct, so an unknown key or a value of the wrong type is
// reported with its full path, which the decoder's own errors do not give.
func checkNode(n *yaml.Node, t reflect.Type, path string, keys *fileKeys) error {
	if t.Kind() == reflect.Slice {
		if n.Kind == yaml.ScalarNode && n.Tag == "!!null" {
			return nil
		}
		if n.Kind != yaml.SequenceNode {
			return fmt.Errorf("%s 应为一组值，如 [a, b]（第 %d 行）", path, n.Line)
		}
		for i, item := range n.Content {
			if path == "skills.user_dirs" && item.Tag == "!!null" {
				return fmt.Errorf("%s[%d] 应为非空的绝对路径（第 %d 行）", path, i, item.Line)
			}
			if err := checkNode(item, t.Elem(), fmt.Sprintf("%s[%d]", path, i), keys); err != nil {
				return err
			}
		}
		return nil
	}
	if t.Kind() != reflect.Struct {
		if n.Kind != yaml.ScalarNode {
			return fmt.Errorf("%s 应为单个值（第 %d 行）", path, n.Line)
		}
		if n.Tag == "!!null" {
			return nil
		}
		if path == "deploy.observability.bundled" {
			keys.bundled = true
		}
		if path == "server.report_language" && n.Value == "" {
			return fmt.Errorf("%s 应为 zh-CN、zh-TW 或 en：%q", path, n.Value)
		}
		// A bare 0 is the natural way to write "off"; the decoder takes only a duration string.
		if t == durationType && n.Tag == "!!int" && n.Value == "0" {
			n.Tag, n.Value = "!!str", "0s"
		}
		if err := n.Decode(reflect.New(t).Interface()); err != nil {
			return fmt.Errorf("%s 应为%s，现在是 %q（第 %d 行）", path, kindName(t), n.Value, n.Line)
		}
		return nil
	}
	if n.Kind == yaml.ScalarNode && n.Tag == "!!null" {
		return nil
	}
	if n.Kind != yaml.MappingNode {
		where := path
		if where == "" {
			where = "配置文件的顶层"
		}
		return fmt.Errorf("%s 应为一组键值（第 %d 行）", where, n.Line)
	}
	fields := map[string]reflect.Type{}
	for i := 0; i < t.NumField(); i++ {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("yaml"), ",")
		if name != "" && name != "-" {
			fields[name] = t.Field(i).Type
		}
	}
	kept := n.Content[:0:0]
	for i := 0; i+1 < len(n.Content); i += 2 {
		key := n.Content[i].Value
		p := key
		if path != "" {
			p = path + "." + key
		}
		ft, ok := fields[key]
		if !ok && retiredKeys[p] {
			keys.retired = append(keys.retired, p)
			continue
		}
		if !ok {
			return fmt.Errorf("未知的配置项 %s（第 %d 行）", p, n.Content[i].Line)
		}
		if err := checkNode(n.Content[i+1], ft, p, keys); err != nil {
			return err
		}
		kept = append(kept, n.Content[i], n.Content[i+1])
	}
	n.Content = kept
	return nil
}

func kindName(t reflect.Type) string {
	switch {
	case t == durationType:
		return "时长（如 30s、10m、1h）"
	case t.Kind() == reflect.Bool:
		return " true 或 false"
	case t.Kind() == reflect.Int:
		return "整数"
	case t.Kind() == reflect.Float32 || t.Kind() == reflect.Float64:
		return "数字"
	}
	return "字符串"
}

var (
	projectName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
	retention   = regexp.MustCompile(`^([0-9]+(ms|s|m|h|d|w|y))+$`)
)

// finish checks the values and works out the derived settings.
func (c *Config) finish(bundledDeclared bool) error {
	var errs []string
	bad := func(format string, args ...any) { errs = append(errs, fmt.Sprintf(format, args...)) }
	c.Logging.check(bad)
	c.Catalog.check(bad)
	c.Alerting.check(bad)
	c.Notifications.Email.check(bad)
	if !path.IsAbs(c.Skills.BuiltinDir) {
		bad("skills.builtin_dir 应为非空的绝对路径：%q", c.Skills.BuiltinDir)
	}
	separator := string(filepath.Separator)
	builtinDir := filepath.Clean(c.Skills.BuiltinDir)
	builtinPrefix := strings.TrimSuffix(builtinDir, separator) + separator
	for i, dir := range c.Skills.UserDirs {
		if !path.IsAbs(dir) {
			bad("skills.user_dirs[%d] 应为非空的绝对路径：%q", i, dir)
			continue
		}
		userDir := filepath.Clean(dir)
		userPrefix := strings.TrimSuffix(userDir, separator) + separator
		if strings.HasPrefix(userPrefix, builtinPrefix) || strings.HasPrefix(builtinPrefix, userPrefix) {
			bad("skills.user_dirs[%d] 不能和 skills.builtin_dir 重合或互相包含：%q", i, dir)
		}
	}
	if c.Skills.RescanInterval < time.Second {
		bad("skills.rescan_interval 不能小于 1s：%s", c.Skills.RescanInterval)
	}
	if n := c.Skills.Tools.MaxCallsPerRun; n < 1 || n > 200 {
		bad("skills.tools.max_calls_per_run 必须在 1 到 200 之间：%d", n)
	}

	if c.Server.PublicURL != "" {
		u, err := url.Parse(c.Server.PublicURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
			u.User != nil || u.ForceQuery || u.RawQuery != "" || strings.Contains(c.Server.PublicURL, "#") {
			bad("server.public_url 应为不含用户信息、查询串或片段的 http:// 或 https:// 地址")
		} else {
			c.Server.PublicURL = strings.TrimRight(u.String(), "/")
		}
	}
	if _, err := time.LoadLocation(c.Server.Timezone); err != nil || c.Server.Timezone == "" {
		bad("server.timezone %q 不是已知的时区（如 Asia/Shanghai）", c.Server.Timezone)
	}
	switch c.Server.DefaultLanguage {
	case "zh-CN", "zh-TW", "en":
	default:
		bad("server.default_language 应为 zh-CN、zh-TW 或 en：%q", c.Server.DefaultLanguage)
	}
	switch c.Server.ReportLanguage {
	case "":
		c.Server.ReportLanguage = c.Server.DefaultLanguage
	case "zh-CN", "zh-TW", "en":
	default:
		bad("server.report_language 应为 zh-CN、zh-TW 或 en：%q", c.Server.ReportLanguage)
	}
	for i, raw := range c.Server.TrustedProxies {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			bad("server.trusted_proxies[%d] 不能为空", i)
			continue
		}
		if _, err := netip.ParsePrefix(raw); err != nil {
			if _, err := netip.ParseAddr(raw); err != nil {
				bad("server.trusted_proxies[%d] 应为有效的 IP 或 CIDR：%q", i, raw)
			}
		}
	}

	for key, value := range map[string]string{"database.host": c.Database.Host, "database.name": c.Database.Name, "database.user": c.Database.User} {
		if value == "" {
			bad("%s 不能为空", key)
		}
	}
	if c.Database.Port < 1 || c.Database.Port > 65535 {
		bad("database.port 应在 1–65535 之间：%d", c.Database.Port)
	}
	switch c.Database.SSLMode {
	case "disable", "allow", "prefer", "require", "verify-ca", "verify-full":
	default:
		bad("database.sslmode 应为 disable、allow、prefer、require、verify-ca 或 verify-full：%q", c.Database.SSLMode)
	}
	if c.Database.MaxConns < 0 {
		bad("database.max_conns 不能小于 0：%d", c.Database.MaxConns)
	}

	for key, value := range map[string]*string{"datasources.prometheus.url": &c.Datasources.Prometheus.URL,
		"datasources.loki.url": &c.Datasources.Loki.URL, "datasources.tempo.url": &c.Datasources.Tempo.URL,
		"datasources.alertmanager.url": &c.Datasources.Alertmanager.URL, "datasources.grafana.url": &c.Datasources.Grafana.URL,
		"datasources.grafana.public_url": &c.Datasources.Grafana.PublicURL} {
		*value = strings.TrimRight(*value, "/")
		if !httpURL(*value) {
			bad("%s 应为 http:// 或 https:// 开头的地址：%q", key, *value)
		}
	}
	if len(c.Datasources.Loki.ServiceLabels) == 0 {
		bad("datasources.loki.service_labels 至少需要一个标签名")
	}
	seenLokiLabels := make(map[string]bool)
	for _, label := range c.Datasources.Loki.ServiceLabels {
		if !lokiLabelName.MatchString(label) || strings.HasPrefix(label, "__") || seenLokiLabels[label] {
			bad("datasources.loki.service_labels 包含无效或重复的标签名：%q", label)
		}
		seenLokiLabels[label] = true
	}
	if c.APM.ApdexThreshold < time.Millisecond || c.APM.ApdexThreshold > time.Hour {
		bad("apm.apdex_threshold 应在 1ms–1h 之间：%s", c.APM.ApdexThreshold)
	}
	if !httpURL(c.APM.OTLPEndpoint) {
		bad("apm.otlp_endpoint 应为 http:// 或 https:// 开头的地址")
	}
	p := &c.APM.Profiles
	p.URL = strings.TrimRight(strings.TrimSpace(p.URL), "/")
	if p.URL != "" || p.Provider != "" {
		if p.Provider != "pyroscope" && p.Provider != "parca" {
			bad("apm.profiles.provider 应为 pyroscope 或 parca")
		}
		u, err := url.Parse(p.URL)
		if p.URL == "" || !httpURL(p.URL) || err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			bad("apm.profiles.url 应为不含凭据、查询参数和片段的 HTTP(S) 地址")
		}
		if !regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`).MatchString(p.ServiceLabel) || p.ServiceLabel == "__name__" {
			bad("apm.profiles.service_label 应为服务名对应的 Prometheus 标签")
		}
		if p.ProfileType == "" {
			p.ProfileType = "process_cpu:cpu:nanoseconds:cpu:nanoseconds"
		}
		if !regexp.MustCompile(`^[a-zA-Z0-9_.-]+(?::[a-zA-Z0-9_.-]+){4,5}$`).MatchString(p.ProfileType) || len(p.ProfileType) > 256 {
			bad("apm.profiles.profile_type 格式不对")
		}
	}

	for key, value := range map[string]time.Duration{"topology.interval": c.Topology.Interval,
		"topology.snmp_interval": c.Topology.SNMPInterval} {
		if value < 0 {
			bad("%s 不能为负：%s", key, value)
		}
	}
	for key, value := range map[string]time.Duration{
		"topology.edge_idle_after":    c.Topology.EdgeIdleAfter,
		"topology.edge_retention":     c.Topology.EdgeRetention,
		"topology.trace_only_silence": c.Topology.TraceOnlySilence,
	} {
		if value <= 0 {
			bad("%s 应大于 0：%s", key, value)
		}
	}
	if c.Topology.FreshnessFactor < 1 {
		bad("topology.freshness_factor 至少为 1：%d", c.Topology.FreshnessFactor)
	}
	if c.Topology.TCPRTTMaxRows < 1 {
		bad("topology.tcp_rtt_max_rows 至少为 1：%d", c.Topology.TCPRTTMaxRows)
	}
	f := c.Topology.Freshness
	for source, window := range map[string]time.Duration{"edge": f.Edge, "traces": f.Traces, "kube": f.Kube, "snmp": f.SNMP, "devices": f.Devices} {
		if window < 0 {
			bad("topology.freshness.%s 不能为负：%s", source, window)
		}
	}
	if c.Notifications.ResolveStabilityWindow <= 0 {
		bad("notifications.resolve_stability_window 应大于 0：%s", c.Notifications.ResolveStabilityWindow)
	}
	if c.Notifications.Mode != NotifyFull && c.Notifications.Mode != NotifyConclusionsOnly {
		bad("notifications.mode 应为 full 或 conclusions_only：%q", c.Notifications.Mode)
	}
	if c.Terminal.IdleTimeout <= 0 {
		bad("terminal.idle_timeout 应大于 0：%s", c.Terminal.IdleTimeout)
	}
	for key, value := range map[string]int{"terminal.recording_max_mb": c.Terminal.RecordingMaxMB,
		"terminal.recording_retention_days":    c.Terminal.RecordingRetentionDays,
		"changes.retention_days":               c.Changes.RetentionDays,
		"changes.draft_retention_days":         c.Changes.DraftRetentionDays,
		"investigation.process_retention_days": c.Investigation.ProcessRetentionDays} {
		if value < 1 {
			bad("%s 应为正整数：%d", key, value)
		}
	}
	for key, value := range map[string]time.Duration{"fusion.window": c.Fusion.Window,
		"fusion.flapping_lookback": c.Fusion.FlappingLookback, "fusion.flapping_duration": c.Fusion.FlappingDuration} {
		if value <= 0 {
			bad("%s 应大于 0：%s", key, value)
		}
	}
	if c.Fusion.MaxAge < 0 {
		bad("fusion.max_age 不能为负：%s", c.Fusion.MaxAge)
	}
	if c.Investigation.ConvergenceWait < 0 || c.Investigation.ConvergenceWaitP1 < 0 {
		bad("investigation.convergence_wait 与 convergence_wait_p1 不能为负")
	}
	if d := c.Investigation.PersistAfter; d != 0 && (d < time.Minute || d > 24*time.Hour) {
		bad("investigation.persist_after 应为 0（关闭）或 1m–24h：%s", c.Investigation.PersistAfter)
	}
	if c.Investigation.ModelRetryBackoff < 0 {
		bad("investigation.model_retry_backoff 不能为负：%s", c.Investigation.ModelRetryBackoff)
	}
	if c.Investigation.ChangeLookback <= 0 {
		bad("investigation.change_lookback 必须大于 0：%s", c.Investigation.ChangeLookback)
	}
	switch c.Investigation.ImpactSeverity {
	case "", "P1", "P2", "P3", "P4":
	default:
		bad("investigation.impact_severity 只能是 P1–P4 或留空：%q", c.Investigation.ImpactSeverity)
	}
	for _, n := range []struct {
		key           string
		value, lo, hi int
	}{
		{"investigation.model_retries", c.Investigation.ModelRetries, 0, 10},
		{"investigation.max_report_rejections", c.Investigation.MaxReportRejections, 1, 20},
		{"investigation.token_budget", c.Investigation.TokenBudget, 0, 100000000},
		{"investigation.impact_objects", c.Investigation.ImpactObjects, 0, 100},
		{"pages.retention_days", c.Pages.RetentionDays, 1, 3650},
		{"pages.max_versions", c.Pages.MaxVersions, 1, 1000},
		{"topology.agent_max_nodes", c.Topology.AgentMaxNodes, 1, 200},
		{"topology.agent_max_edges", c.Topology.AgentMaxEdges, 1, 200},
		{"agent.tool_concurrency", c.Agent.ToolConcurrency, 1, 16},
		{"fusion.hops", c.Fusion.Hops, 1, 4},
		{"fusion.threshold", c.Fusion.Threshold, 1, 1000},
		{"fusion.merge_threshold", c.Fusion.MergeThreshold, 1, 1000},
		{"fusion.flapping_count", c.Fusion.FlappingCount, 2, 1000},
		{"agent.verdicts.metric_deviation_percent", c.Agent.Verdicts.MetricDeviationPercent, 1, 1000},
		{"agent.verdicts.log_warn_lines", c.Agent.Verdicts.LogWarnLines, 0, 1000000},
		{"agent.verdicts.trace_errors", c.Agent.Verdicts.TraceErrors, 0, 1000000},
		{"knowledge.embedding.batch", c.Knowledge.Embedding.Batch, 1, 128},
		{"knowledge.embedding.concurrency", c.Knowledge.Embedding.Concurrency, 1, 4},
		{"knowledge.trace_intervals", c.Knowledge.TraceIntervals, 1, 40},
		{"knowledge.repo_cache.per_source_mb", c.Knowledge.RepoCache.PerSourceMB, 64, 65536},
		{"restarts.retention_days", c.Restarts.RetentionDays, 1, 3650},
		{"restarts.loop_count", c.Restarts.LoopCount, 2, 100},
		{"host_security.retention_days", c.HostSecurity.RetentionDays, 1, 3650},
		{"changes.audit_retention_days", c.Changes.AuditRetentionDays, 365, 3650},
		{"changes.backup_retention_days", c.Changes.BackupRetentionDays, 1, 365},
		{"retention.incidents_days", c.Retention.IncidentsDays, 0, 36500},
		{"retention.notify_deliveries_days", c.Retention.NotifyDeliveriesDays, 0, 36500},
		{"retention.audit_days", c.Retention.AuditDays, 0, 36500},
		{"retention.topology_changes_days", c.Retention.TopologyChangesDays, 0, 36500},
		{"retention.local_alerts_days", c.Retention.LocalAlertsDays, 0, 36500},
		{"retention.managed_deliveries_days", c.Retention.ManagedDeliveriesDays, 0, 36500},
	} {
		if n.value < n.lo || n.value > n.hi {
			bad("%s 应在 %d–%d 之间：%d", n.key, n.lo, n.hi, n.value)
		}
	}
	if c.Knowledge.Embedding.TokensPerMinute < 0 {
		bad("knowledge.embedding.tokens_per_minute 不能小于 0：%d", c.Knowledge.Embedding.TokensPerMinute)
	}
	if s := c.Knowledge.VectorOnlyMinSimilarity; !(s >= 0 && s <= 1) {
		bad("knowledge.vector_only_min_similarity 应在 0 到 1 之间：%g", s)
	}
	if c.Knowledge.RepoCache.TotalMB < c.Knowledge.RepoCache.PerSourceMB {
		bad("knowledge.repo_cache.total_mb 不能小于 per_source_mb：%d", c.Knowledge.RepoCache.TotalMB)
	}
	if int64(c.Knowledge.RepoCache.TotalMB) > math.MaxInt64>>20 {
		bad("knowledge.repo_cache.total_mb 换算成字节后超出范围：%d", c.Knowledge.RepoCache.TotalMB)
	}
	if c.Restarts.LoopWindow <= 0 {
		bad("restarts.loop_window 应大于 0：%s", c.Restarts.LoopWindow)
	}
	for key, value := range map[string]string{"restarts.single.severity": c.Restarts.Single.Severity, "restarts.loop.severity": c.Restarts.Loop.Severity} {
		switch value {
		case "P1", "P2", "P3", "P4":
		default:
			bad("%s 应为 P1、P2、P3 或 P4：%q", key, value)
		}
	}

	for key, value := range map[string]string{"critical": c.HostSecurity.Incident.Critical, "high": c.HostSecurity.Incident.High,
		"medium": c.HostSecurity.Incident.Medium, "low": c.HostSecurity.Incident.Low} {
		switch value {
		case "", "P1", "P2", "P3", "P4":
		default:
			bad("host_security.incident.%s 应为 P1、P2、P3、P4 或留空：%q", key, value)
		}
	}

	d := &c.Deploy
	if !projectName.MatchString(d.Project) {
		bad("deploy.project 只能用小写字母、数字、- 和 _，并以字母或数字开头：%q", d.Project)
	}
	if d.Registry = strings.TrimRight(d.Registry, "/"); d.Registry != "" {
		d.Registry += "/"
	}
	if d.DataDir != "" {
		d.DataDir = strings.TrimRight(d.DataDir, "/")
		if !strings.HasPrefix(d.DataDir, "/") {
			bad("deploy.data_dir 应为 / 以外的绝对路径，或留空用 Docker 卷：%q", d.DataDir)
		}
	}
	for key, value := range map[string]string{"deploy.ports.http": d.Ports.HTTP, "deploy.ports.grafana": d.Ports.Grafana,
		"deploy.ports.otlp_grpc": d.Ports.OTLPGRPC, "deploy.ports.otlp_http": d.Ports.OTLPHTTP} {
		if !validBind(value) {
			bad("%s 应为 1–65535 的端口号，或 IP:端口（不支持 IPv6 地址）：%q", key, value)
		}
	}
	if !retention.MatchString(d.Observability.MetricsRetention) {
		bad("deploy.observability.metrics_retention 应为 Prometheus 时长（如 30d、12h）：%q", d.Observability.MetricsRetention)
	}
	if len(errs) > 0 {
		// The checks range over maps: sorted, the same file always gives the same text.
		slices.Sort(errs)
		return errors.New(strings.Join(errs, "；"))
	}

	if d.Observability.Bundled {
		c.RulesDir, c.PrometheusReloadURL = "/rules", "http://prometheus:9090/-/reload"
		c.AlertmanagerConfigDir = "/alertmanager-config"
		c.AlertmanagerReloadURL = "http://alertmanager:9093/-/reload"
	}
	// Older Compose configurations may omit bundled. ComposeEnv requires the Grafana
	// admin password for a bundled stack, so these sources are still expected at startup.
	discover := !bundledDeclared && d.Observability.GrafanaAdminPassword == ""
	source := func(name, role string, address *string, fallback, probe string) Component {
		component := Component{Name: name, Role: role, ProbePath: probe}
		if d.Observability.Bundled && *address == "" {
			*address = fallback
			component.AutoDiscover = discover
		}
		component.URL = *address
		return component
	}
	grafana := source("Grafana", "看板与深入分析", &c.Datasources.Grafana.URL, "http://grafana:3000", "/api/health")
	grafana.PublicURL = c.Datasources.Grafana.PublicURL
	c.Components = []Component{
		source("Prometheus", "指标与告警规则", &c.Datasources.Prometheus.URL, "http://prometheus:9090", "/api/v1/query?query=vector(1)"),
		source("Loki", "日志", &c.Datasources.Loki.URL, "http://loki:3100", "/loki/api/v1/labels"),
		source("Tempo", "调用链", &c.Datasources.Tempo.URL, "http://tempo:3200", "/api/v2/search/tags"),
		source("Alertmanager", "告警路由", &c.Datasources.Alertmanager.URL, "http://alertmanager:9093", "/api/v2/status"),
		grafana,
	}
	return nil
}

func httpURL(s string) bool {
	if s == "" {
		return true
	}
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// validBind accepts a port or IP:port; an IPv6 literal would be ambiguous in a compose port mapping.
func validBind(s string) bool {
	port := s
	if i := strings.LastIndex(s, ":"); i >= 0 {
		host := s[:i]
		if ip := net.ParseIP(host); ip == nil || ip.To4() == nil {
			return false
		}
		port = s[i+1:]
	}
	n, err := strconv.Atoi(port)
	return err == nil && n >= 1 && n <= 65535 && port == strconv.Itoa(n)
}
