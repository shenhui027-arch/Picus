package alertrules

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	v1 "github.com/prometheus/client_golang/api/prometheus/v1"
	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/model/rulefmt"
	"gopkg.in/yaml.v3"

	"picus/internal/alertmanager"
	"picus/internal/alertpolicy"
	"picus/internal/amconfig"
	"picus/internal/anomaly"
	"picus/internal/catalog"
	"picus/internal/catalogedit"
	"picus/internal/config"
	"picus/internal/incidents"
)

type anomalyRuleReader func(context.Context) ([]v1.RuleGroup, error)

func (f anomalyRuleReader) AlertRules(ctx context.Context) ([]v1.RuleGroup, error) { return f(ctx) }

type fakeShadowRouting func(context.Context) (*alertmanager.Routing, error)

func (f fakeShadowRouting) Routing(ctx context.Context) (*alertmanager.Routing, error) { return f(ctx) }

func loadedGroup(group rulefmt.RuleGroup) v1.RuleGroup {
	loaded := v1.RuleGroup{Name: group.Name, File: "/rules/" + fileName}
	labelSet := func(values map[string]string) model.LabelSet {
		result := make(model.LabelSet, len(values))
		for k, v := range values {
			result[model.LabelName(k)] = model.LabelValue(v)
		}
		return result
	}
	for _, rule := range group.Rules {
		if rule.Alert != "" {
			loaded.Rules = append(loaded.Rules, v1.AlertingRule{
				Name: rule.Alert, Query: rule.Expr, Duration: time.Duration(rule.For).Seconds(),
				Labels: labelSet(rule.Labels), Annotations: labelSet(rule.Annotations),
			})
		} else {
			loaded.Rules = append(loaded.Rules, v1.RecordingRule{Name: rule.Record, Query: rule.Expr})
		}
	}
	return loaded
}

func readRuleGroups(content []byte) ([]rulefmt.RuleGroup, error) {
	groups, errs := rulefmt.Parse(content, false)
	if len(errs) > 0 {
		return nil, errs[0]
	}
	return groups.Groups, nil
}

// keepPackageState restores every package-level hook New replaces when the test ends.
func keepPackageState(t *testing.T) {
	t.Helper()
	before := activeService.Load()
	t.Cleanup(func() {
		activeService.Store(before)
		// The publisher is installed alongside activeService by New.
		if before == nil {
			anomaly.UsePublisher(nil)
		} else {
			anomaly.UsePublisher(before.publish)
		}
	})
}

func newBundledAnomalyService(t *testing.T, reader Rules, reload http.HandlerFunc, dir string) *Service {
	t.Helper()
	server := httptest.NewServer(reload)
	t.Cleanup(server.Close)
	keepPackageState(t)
	cfg := config.Config{RulesDir: dir, PrometheusReloadURL: server.URL + "/-/reload"}
	s := New(nil, reader, nil, nil, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	s.UseSources(fixedSource(server.URL))
	return s
}

// Bundled: the one rule file holds picus-custom and picus-anomaly; the reload is confirmed against
// the alerts of both.
func TestAnomalyBundledWritesBothGroups(t *testing.T) {
	root := t.TempDir()
	writeAnomalyOverride(t, root, "shadow.yaml", "name: host_load_per_core\nmode: shadow\n")
	activateTestAnomalies(t, root)
	dir := t.TempDir()
	path := filepath.Join(dir, fileName)
	var dropAnomalies, refuseReload atomic.Bool
	var reloads atomic.Int32
	reader := anomalyRuleReader(func(context.Context) ([]v1.RuleGroup, error) {
		data, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		groups, err := readRuleGroups(data)
		var loaded []v1.RuleGroup
		for _, group := range groups {
			if group.Name == anomaly.GroupName && dropAnomalies.Load() {
				continue
			}
			loaded = append(loaded, loadedGroup(group))
		}
		return loaded, err
	})
	s := newBundledAnomalyService(t, reader, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/-/reload" {
			t.Errorf("reload = %s %s", r.Method, r.URL.Path)
		}
		reloads.Add(1)
		if refuseReload.Swap(false) {
			http.Error(w, "reload rejected", http.StatusBadRequest)
		}
	}, dir)
	read := func(names ...string) []byte {
		t.Helper()
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		groups, err := readRuleGroups(content)
		if err != nil || len(groups) != len(names) {
			t.Fatalf("expected groups %v, got %d (%v)", names, len(groups), err)
		}
		for i, name := range names {
			if groups[i].Name != name {
				t.Fatalf("group %d = %s, want %s", i, groups[i].Name, name)
			}
		}
		return content
	}
	setTestRuleCatalog(t, nil)
	if err := s.publish(t.Context()); err != nil {
		t.Fatal(err)
	}
	read(anomaly.GroupName)
	value := rulerTestCatalog(t, true)
	setTestRuleCatalog(t, value)
	if err := s.publish(t.Context()); err != nil {
		t.Fatal(err)
	}
	before := read(groupName, anomaly.GroupName)
	changed := rulerTestCatalog(t, true)
	changed.group.Rules[0].Expr = "up == 1"
	setTestRuleCatalog(t, changed)
	anomalies, count, _, err := s.anomalyGroup(t.Context())
	if err != nil || len(anomalies.Rules) <= count {
		t.Fatalf("group %s: rules=%d alerts=%d, %v", anomalies.Name, len(anomalies.Rules), count, err)
	}

	dropAnomalies.Store(true)
	failure := requireRulePublishCode(t, s.publish(t.Context()), "alertrules.not_loaded")
	if failure.Params["expected"] != 1+count || failure.Params["loaded"] != 1 {
		t.Fatalf("confirmLoaded counts = %v", failure.Params)
	}
	dropAnomalies.Store(false)
	if !bytes.Equal(before, read(groupName, anomaly.GroupName)) {
		t.Fatal("incomplete reload did not restore the entire file")
	}
	refuseReload.Store(true)
	requireRulePublishCode(t, s.publish(t.Context()), "alertrules.reload_failed")
	if !bytes.Equal(before, read(groupName, anomaly.GroupName)) || reloads.Load() != 6 {
		t.Fatalf("file restore or reload count incorrect: reloads=%d", reloads.Load())
	}
}

// File (Edge-managed): ManagedContent is the same two-group file.
func TestAnomalyManagedContentIncludesPack(t *testing.T) {
	setTestRuleCatalog(t, rulerTestCatalog(t, true))
	content, err := (&Service{}).ManagedContent(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	groups, err := readRuleGroups(content)
	if err != nil || len(groups) != 2 || groups[0].Name != groupName || groups[1].Name != anomaly.GroupName {
		t.Fatalf("managed file groups = %v, %v", groups, err)
	}
	setTestAnomaliesDisabled(t)
	setTestRuleCatalog(t, nil)
	content, err = (&Service{}).ManagedContent(t.Context())
	if err != nil || string(content) != "groups: []\n" {
		t.Fatalf("empty managed file = %q, %v", content, err)
	}
}

func TestAnomalyShadowIsolation(t *testing.T) {
	const rule = "host_load_per_core"
	root := t.TempDir()
	writeAnomalyOverride(t, root, "shadow.yaml", "name: "+rule+"\nmode: shadow\nseverity: warning\n")
	activateTestAnomalies(t, root)
	setTestRuleCatalog(t, nil)
	pack := anomaly.Active()
	name := anomaly.AlertName(rule)
	fullGroup, err := anomaly.Generate(pack)
	if err != nil {
		t.Fatal(err)
	}
	fullCount := 0
	for _, generated := range fullGroup.Rules {
		if generated.Alert != "" {
			fullCount++
		}
	}
	var shadowNames []string
	for _, resolved := range pack.Rules {
		if resolved.Enabled && resolved.Shadow {
			shadowNames = append(shadowNames, resolved.Rule.Name)
		}
	}
	const counter = `- name: counter
  webhook_configs:
  - url: http://counter.test/alerts
`
	isolated, err := amconfig.Generate(amconfig.GenerateInput{
		WebhookURL: "http://picus:8080" + alertmanager.PicusWebhookPath,
		Policies:   &alertpolicy.Policies{Entries: []alertpolicy.PolicyEntry{{Name: "default", Passthrough: "counter"}}},
		Residual:   "receivers:\n" + counter,
	})
	if err != nil {
		t.Fatal(err)
	}
	const shared = `route:
  receiver: picus
  routes:
  - receiver: picus
    continue: true
  - receiver: counter
    matchers:
    - alertname="AnomalyHostLoadPerCore"
    - picus_shadow="true"
    - picus_rule_pack="anomaly"
    - picus_anomaly="host_load_per_core"
    - severity="warning"
receivers:
- name: picus
  webhook_configs:
  - url: http://picus:8080/api/v1/incidents/alertmanager
` + counter
	// The issue #573 configuration: one instance of the rule is routed apart, so a sample alert
	// without that instance says nothing about it.
	const picusReceiver = `receivers:
- name: picus
  webhook_configs:
  - url: http://picus:8080/api/v1/incidents/alertmanager
` + counter
	const perInstance = `route:
  receiver: picus
  routes:
  - receiver: counter
    matchers: [instance="special:9100"]
` + picusReceiver
	const shadowFirst = `route:
  receiver: picus
  routes:
  - receiver: picus
    matchers: [picus_shadow="true"]
  - receiver: counter
    matchers: [instance="special:9100"]
` + picusReceiver
	for _, tc := range []struct {
		name, config, reason string
		receivers            []string
		blocked              []string
	}{
		{name: "generated", config: isolated},
		{name: "shared", config: shared, reason: "影子告警命中非 Picus 接收器：counter", receivers: []string{"counter"}, blocked: []string{rule}},
		{name: "read failure", reason: "无法读取 Alertmanager 运行配置", blocked: shadowNames},
		{name: "per instance", config: perInstance, blocked: shadowNames,
			reason: "路由按 instance 分流，无法证明这条规则的每条影子告警都只到 Picus；在最前面加一条只匹配 picus_shadow=\"true\"、只到 picus 的路由"},
		{name: "shadow route first", config: shadowFirst},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reads atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/api/v2/status" {
					t.Errorf("unexpected Alertmanager request: %s %s", r.Method, r.URL.Path)
				}
				reads.Add(1)
				if tc.config == "" {
					http.Error(w, "unavailable", http.StatusServiceUnavailable)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"config": map[string]string{"original": tc.config}})
			}))
			defer server.Close()
			s := &Service{am: alertmanager.New(fixedSource(server.URL), nil)}
			ctx := t.Context()
			wantOK := tc.reason == ""
			group, count, blocked, err := s.anomalyGroup(ctx)
			wantCount, wantRules := fullCount-len(tc.blocked), len(fullGroup.Rules)-len(tc.blocked)
			if err != nil || count != wantCount || len(group.Rules) != wantRules || !slices.Equal(blocked, tc.blocked) {
				t.Fatalf("group has %d alerts and %d rules, blocked %v; want %d and %d, blocked %v (%v)",
					count, len(group.Rules), blocked, wantCount, wantRules, tc.blocked, err)
			}
			content, err := s.ManagedContent(ctx)
			if err != nil {
				t.Fatal(err)
			}
			groups, err := readRuleGroups(content)
			if err != nil || len(groups) != 1 || groups[0].Name != anomaly.GroupName {
				t.Fatalf("managed groups = %v (%v)", groups, err)
			}
			if slices.ContainsFunc(groups[0].Rules, func(r rulefmt.Rule) bool { return r.Alert == name }) != wantOK ||
				!slices.ContainsFunc(groups[0].Rules, func(r rulefmt.Rule) bool { return r.Record == anomaly.RecordName(rule, anomaly.PartValue) }) {
				t.Fatalf("unexpected alert or recording rule in managed file for %s", rule)
			}
			items, err := s.listedAnomalies(ctx, pack, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			item := slices.IndexFunc(items, func(item Rule) bool { return item.Name == name })
			if item < 0 {
				t.Fatalf("rule list is missing %s", name)
			}
			got := items[item].Anomaly.ShadowIsolation
			if got == nil || got.OK != wantOK || got.Reason != tc.reason || got.Receivers == nil || !slices.Equal(got.Receivers, tc.receivers) {
				t.Fatalf("shadow isolation = %+v, want ok=%t, reason=%q, receivers=%v", got, wantOK, tc.reason, tc.receivers)
			}
			if got := reads.Load(); got != 1 {
				t.Fatalf("Alertmanager configuration read %d times, want 1", got)
			}
		})
	}
}

func TestWatchShadowIsolationRepublishesOnChange(t *testing.T) {
	root := t.TempDir()
	writeAnomalyOverride(t, root, "shadow.yaml", `- {name: host_load_per_core, mode: shadow}
- {name: container_cpu_throttling, mode: shadow}
`)
	activateTestAnomalies(t, root)
	setTestRuleCatalog(t, nil)

	const receivers = `receivers:
- name: picus
  webhook_configs:
  - url: http://picus:8080/api/v1/incidents/alertmanager
- name: counter
`
	shared, err := alertmanager.ParseRouting(`route:
  receiver: picus
  routes:
  - receiver: picus
    continue: true
  - receiver: counter
` + receivers)
	if err != nil {
		t.Fatal(err)
	}
	isolated, err := alertmanager.ParseRouting("route: {receiver: picus}\n" + receivers)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var reads, publishes int
	s := &Service{
		am: fakeShadowRouting(func(context.Context) (*alertmanager.Routing, error) {
			reads++
			if reads <= 2 { // Startup publish, then the first watch tick with the same routing.
				return shared, nil
			}
			if reads == 5 { // Let the change and one unchanged tick finish before stopping.
				cancel()
			}
			return isolated, nil
		}),
		rules: anomalyRuleReader(func(context.Context) ([]v1.RuleGroup, error) {
			publishes++
			return nil, nil
		}),
		log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	prometheus := httptest.NewServer(http.NotFoundHandler())
	defer prometheus.Close()
	s.client = prometheus.Client()
	s.UseSources(fixedSource(prometheus.URL))
	if err := s.publish(ctx); err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, resolved := range anomaly.Active().Rules {
		if resolved.Enabled && resolved.Shadow {
			want = append(want, resolved.Rule.Name)
		}
	}
	if last := s.publishedBlocked.Load(); last == nil || !slices.Equal(*last, want) {
		t.Fatalf("initial published set = %v, want %v", last, want)
	}
	var notifiedAt []int
	s.WatchShadowIsolation(ctx, time.Millisecond, func() { notifiedAt = append(notifiedAt, reads) })
	if reads != 5 || publishes != 2 || !slices.Equal(notifiedAt, []int{3}) {
		t.Fatalf("routing reads = %d, publishes = %d, changes after reads %v", reads, publishes, notifiedAt)
	}
	if last := s.publishedBlocked.Load(); last == nil || len(*last) != 0 {
		t.Fatalf("published blocked set after isolation = %v, want empty", last)
	}
}

// Ruler: the anomaly group is posted as its own group in the namespace, deleted when nothing is
// enabled, and both groups are restored when either fails.
func TestAnomalyRulerPostsSecondGroup(t *testing.T) {
	mimir := &fakeMimir{}
	var rejectAnomaly atomic.Bool
	var posts, anomalyReads, anomalyDeletes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == testRulerPath && r.Method == http.MethodPost:
			posts.Add(1)
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Errorf("read rule group: %v", err)
			}
			var group rulefmt.RuleGroup
			if err := yaml.Unmarshal(body, &group); err != nil {
				t.Errorf("parse posted group: %v", err)
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			if group.Name == anomaly.GroupName && rejectAnomaly.Swap(false) {
				mimir.mu.Lock()
				mimir.anomalies = string(body) // The write took effect before the rejection.
				mimir.mu.Unlock()
				http.Error(w, "anomaly update failed", http.StatusInternalServerError)
				return
			}
		case r.URL.Path == testAnomalyGroupPath && r.Method == http.MethodGet:
			anomalyReads.Add(1)
		case r.URL.Path == testAnomalyGroupPath && r.Method == http.MethodDelete:
			anomalyDeletes.Add(1)
		}
		mimir.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	s := newExternalRuleTestService(t, config.Component{URL: server.URL + "/prometheus"}, nil)
	setTestRuleCatalog(t, rulerTestCatalog(t, true))
	if err := s.publish(t.Context()); err != nil {
		t.Fatal(err)
	}
	mimir.mu.Lock()
	customBefore, anomalyBefore := mimir.group, mimir.anomalies
	mimir.mu.Unlock()
	if !strings.Contains(customBefore, "HighLoad") || !strings.Contains(anomalyBefore, "AnomalyHostLoadPerCore") ||
		posts.Load() != 2 || anomalyReads.Load() != 2 {
		t.Fatalf("did not post and confirm both groups: posts=%d, anomaly reads=%d", posts.Load(), anomalyReads.Load())
	}
	root := t.TempDir()
	writeAnomalyOverride(t, root, "site.yaml", "name: host_load_per_core\ndetect: {absolute_min: 2}\n")
	activateTestAnomalies(t, root)
	changed := rulerTestCatalog(t, true)
	changed.group.Rules[0].Expr = "up == 1"
	setTestRuleCatalog(t, changed)
	rejectAnomaly.Store(true)
	requireRulePublishCode(t, s.publish(t.Context()), "alertrules.ruler_rejected")
	mimir.mu.Lock()
	restored := mimir.group == customBefore && mimir.anomalies == anomalyBefore
	mimir.mu.Unlock()
	if !restored {
		t.Fatal("did not restore both Ruler groups")
	}
	if got := s.drift(t.Context(), s.delivery(t.Context())); got.State != "drifted" ||
		!slices.Contains(got.Differences, "异常规则 AnomalyHostLoadPerCore 的表达式不同") {
		t.Fatalf("restored old group was not detected as drift: %+v", got)
	}
	setTestAnomaliesDisabled(t)
	if err := s.publish(t.Context()); err != nil {
		t.Fatal(err)
	}
	mimir.mu.Lock()
	deleted := mimir.anomalies == "" && strings.Contains(mimir.group, "up == 1")
	mimir.mu.Unlock()
	if !deleted || anomalyDeletes.Load() != 1 {
		t.Fatalf("empty anomaly group not deleted independently: deletes=%d", anomalyDeletes.Load())
	}
}

// Drift tells the anomaly group apart: its recording rules are not "extra rules" of picus-custom.
func TestAnomalyDriftComparedSeparately(t *testing.T) {
	custom := rulerTestCatalog(t, true)
	s := &Service{}
	anomalies, _, _, err := s.anomalyGroup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	groups := []v1.RuleGroup{loadedGroup(custom.group), loadedGroup(anomalies)}
	if got := s.fileDrift(t.Context(), custom, groups); got.State != "in_sync" || len(got.Differences) != 0 {
		t.Fatalf("both groups match: %+v", got)
	}
	var changed string
	for i, rule := range groups[1].Rules {
		if record, ok := rule.(v1.RecordingRule); ok {
			changed = record.Name
			record.Query = "vector(0)"
			groups[1].Rules[i] = record
			break
		}
	}
	got := s.fileDrift(t.Context(), custom, groups)
	if changed == "" || got.State != "drifted" || !slices.Equal(got.Differences, []string{"异常规则 " + changed + " 的表达式不同"}) {
		t.Fatalf("recording-rule drift = %+v", got)
	}
}

// An anomaly alert name that a built-in rule already uses is refused; a custom rule cannot take an
// anomaly alert name either.
func TestAnomalyNameConflicts(t *testing.T) {
	setTestRuleCatalog(t, nil)
	name := anomaly.AlertName("host_load_per_core")
	if _, err := validate(Input{Name: name, Expr: "up == 0", Severity: "warning"}); err == nil || err.Code != "alertrules.name_conflict" {
		t.Fatalf("custom rule took reserved name: %v", err)
	}
	dir := t.TempDir()
	reader := anomalyRuleReader(func(context.Context) ([]v1.RuleGroup, error) {
		return []v1.RuleGroup{{Name: "site-defaults", File: "/rules/site.yml", Rules: v1.Rules{v1.AlertingRule{Name: name}}}}, nil
	})
	s := newBundledAnomalyService(t, reader, func(w http.ResponseWriter, _ *http.Request) {
		t.Error("conflicting pack reached reload")
	}, dir)
	requireRulePublishCode(t, s.publish(t.Context()), "alertrules.name_conflict")
	if _, err := os.Stat(filepath.Join(dir, fileName)); !os.IsNotExist(err) {
		t.Fatalf("conflicting pack wrote a file: %v", err)
	}
}

// The list shows anomaly rules with source "anomaly", their parameters and live state, and does not
// list the picus-anomaly group's alerts a second time as builtin or external.
func TestAnomalyListed(t *testing.T) {
	root := t.TempDir()
	const disabled = "container_cpu_throttling"
	writeAnomalyOverride(t, root, "site.yaml", "name: "+disabled+"\ntitle: 现场限流比例\n")
	writeAnomalyOverride(t, root, filepath.Join("ui", catalog.FileName(disabled)+".yaml"), "name: "+disabled+"\nenabled: false\nmode: shadow\n")
	activateTestAnomalies(t, root)
	const ruleName = "service_entry_latency_p99"
	name := anomaly.AlertName(ruleName)
	at := time.Now()
	groups := []v1.RuleGroup{{
		Name: anomaly.GroupName, File: "/rules/" + fileName, Rules: v1.Rules{
			v1.AlertingRule{Name: name, Query: "up", State: "firing", Health: v1.RuleHealthGood, LastEvaluation: at,
				Alerts: []*v1.Alert{{State: v1.AlertStateFiring}, {State: v1.AlertStatePending}}},
			v1.AlertingRule{Name: anomaly.AlertName(disabled), State: "firing"},
		},
	}}
	actor := "ops"
	items, err := (&Service{}).listedAnomalies(t.Context(), anomaly.Active(), groups, map[string]catalogedit.VersionInfo{ruleName: {Version: 3, UpdatedAt: &at, UpdatedBy: &actor}})
	if err != nil {
		t.Fatal(err)
	}
	items = merge(groups, nil, items, nil, "file", map[string][]incidents.IncidentRef{name: {{ID: 42}}})
	if len(items) != len(anomaly.Active().Rules) || items[0].Name != name {
		t.Fatalf("list duplicated or misplaced alerts: %+v", items)
	}
	item := items[0]
	if item.Key != "anomaly:"+ruleName || item.Source != "anomaly" || !item.Enabled || item.State != "firing" ||
		item.Health != string(v1.RuleHealthGood) || item.FiringCount != 1 || item.PendingCount != 1 ||
		item.LastEvaluation == nil || !item.LastEvaluation.Equal(at) || len(item.Incidents) != 1 || item.Incidents[0].ID != 42 ||
		item.Version != 3 || item.UpdatedBy == nil || *item.UpdatedBy != actor || item.CatalogSource != "builtin" ||
		item.For != "2m" || item.Expr == "up" || item.Anomaly == nil || !item.Anomaly.Weekly || item.Anomaly.Mode != anomaly.ModeActive ||
		item.Anomaly.ShadowIsolation != nil || item.Anomaly.Growth != nil ||
		item.Anomaly.Records[anomaly.PartUpper] != anomaly.RecordName(ruleName, anomaly.PartUpper) {
		t.Fatalf("listed anomaly = %+v", item)
	}
	const growthRule = "process_resident_memory_growth"
	growthIndex := slices.IndexFunc(items, func(item Rule) bool { return item.Key == "anomaly:"+growthRule })
	if growthIndex < 0 {
		t.Fatalf("list is missing %s", growthRule)
	}
	growth := items[growthIndex].Anomaly
	wantGrowth := AnomalyGrowth{Window: "6h", StartWindow: "15m", DayWindow: "1h", MaxGap: "1d12h", MinRiseRatio: 0.2}
	if growth == nil || growth.Category != "growth" || growth.Mode != anomaly.ModeShadow || growth.Growth == nil || *growth.Growth != wantGrowth {
		t.Fatalf("listed growth rule = %+v, want growth params %+v", growth, wantGrowth)
	}
	parts := []string{anomaly.PartValue, anomaly.PartBaseline, anomaly.PartCoverage, anomaly.PartStart,
		anomaly.PartSlope, anomaly.PartRise, anomaly.PartYesterday, anomaly.PartUpper}
	if len(growth.Records) != len(parts) {
		t.Fatalf("listed growth records = %v, want parts %v", growth.Records, parts)
	}
	for _, part := range parts {
		if want := anomaly.RecordName(growthRule, part); growth.Records[part] != want {
			t.Errorf("listed growth record %s = %s, want %s", part, growth.Records[part], want)
		}
	}
	for _, item := range items {
		if item.Key == "anomaly:"+disabled && item.State == "disabled" && !item.Enabled &&
			item.CatalogSource == "ui" && slices.Equal(item.CatalogLayers, []string{"builtin", "file", "ui"}) &&
			item.Anomaly.Title == "现场限流比例" && item.Anomaly.Mode == anomaly.ModeShadow && item.Expr != "" && item.FiringCount == 0 &&
			item.Anomaly.ShadowIsolation != nil && !item.Anomaly.ShadowIsolation.OK && item.Anomaly.ShadowIsolation.Reason == "未配置 Alertmanager" {
			return
		}
	}
	t.Fatal("disabled layered rule missing or reported firing")
}

// A change of the anomaly catalogs is delivered through the publisher alertrules registers.
func TestAnomalyCatalogPublishes(t *testing.T) {
	mimir := &fakeMimir{}
	server := httptest.NewServer(mimir)
	t.Cleanup(server.Close)
	s := newExternalRuleTestService(t, config.Component{URL: server.URL + "/prometheus"}, nil)
	setTestRuleCatalog(t, nil)
	restoreTestAnomalies(t)
	root := t.TempDir()
	writeAnomalyOverride(t, root, "site.yaml", "name: host_load_per_core\ndetect: {absolute_min: 2}\n")
	if _, err := catalog.Reload(root, anomaly.RulesDir); err != nil {
		t.Fatal(err)
	}
	mimir.mu.Lock()
	content := mimir.anomalies
	mimir.mu.Unlock()
	if !strings.Contains(content, anomaly.RecordName("host_load_per_core", anomaly.PartValue)+" > 2") {
		t.Fatalf("changed anomaly floor not published: %s", content)
	}
	if got := s.drift(t.Context(), s.delivery(t.Context())); got.State != "in_sync" {
		t.Fatalf("catalog activation drift = %+v", got)
	}
	writeAnomalyOverride(t, root, "invalid.yaml", `name: process_queue
category: backlog
form: process
title: 进程队列
source: {kind: dialect, name: missing_dialect}
signal: {expr: process_queue, by: [instance], unit: number}
detect: {absolute_min: 5}
`)
	if _, err := catalog.Reload(root, anomaly.RulesDir); err == nil || !strings.Contains(err.Error(), "source.name") {
		t.Fatalf("missing dialect validation = %v", err)
	}
	writeAnomalyOverride(t, root, "invalid.yaml", "name: service_entry_error_ratio\nsummary: '{{'\n")
	_, err := catalog.Reload(root, anomaly.RulesDir)
	requireRulePublishCode(t, err, "alertrules.anomaly_invalid")
	mimir.mu.Lock()
	unchanged := mimir.anomalies == content
	mimir.mu.Unlock()
	if !unchanged {
		t.Fatal("invalid pack replaced the Ruler group")
	}
}

func TestKeepPackageStateRestoresNewHooks(t *testing.T) {
	mimir := &fakeMimir{}
	server := httptest.NewServer(mimir)
	t.Cleanup(server.Close)
	setTestRuleCatalog(t, nil)
	previous := newExternalRuleTestService(t, config.Component{URL: server.URL + "/prometheus"}, nil)
	t.Run("replace", func(t *testing.T) {
		keepPackageState(t)
		replacement := New(nil, nil, nil, nil, config.Config{}, previous.log)
		if activeService.Load() != replacement {
			t.Fatal("New did not install the replacement service")
		}
	})
	if activeService.Load() != previous {
		t.Fatal("cleanup did not restore the previous service")
	}
	dir, _ := catalog.Lookup(anomaly.RulesDir)
	if err := dir.PublishActive(t.Context()); err != nil {
		t.Fatalf("PublishActive after cleanup: %v", err)
	}
	mimir.mu.Lock()
	defer mimir.mu.Unlock()
	if mimir.anomalies == "" {
		t.Fatal("cleanup did not restore the previous anomaly publisher")
	}
}

func writeAnomalyOverride(t *testing.T, root, file, content string) {
	t.Helper()
	path := filepath.Join(root, anomaly.RulesDir, file)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func setTestAnomaliesDisabled(t *testing.T) {
	t.Helper()
	root := t.TempDir()
	var content strings.Builder
	for _, r := range anomaly.Active().Rules {
		content.WriteString("- {name: " + r.Rule.Name + ", enabled: false}\n")
	}
	writeAnomalyOverride(t, root, "disabled.yaml", content.String())
	activateTestAnomalies(t, root)
}

func restoreTestAnomalies(t *testing.T) {
	t.Helper()
	dir, _ := catalog.Lookup(anomaly.RulesDir)
	restore, err := dir.Build(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(restore)
}

func activateTestAnomalies(t *testing.T, root string) {
	t.Helper()
	restoreTestAnomalies(t)
	dir, _ := catalog.Lookup(anomaly.RulesDir)
	activate, err := dir.Build(root)
	if err != nil {
		t.Fatal(err)
	}
	activate()
}
