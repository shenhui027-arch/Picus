package alertrules

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/prometheus/model/rulefmt"
	"gopkg.in/yaml.v3"

	"picus/internal/alertmanager"
	"picus/internal/anomaly"
	"picus/internal/catalog"
	"picus/internal/textutil"
)

// The anomaly rule pack (package anomaly) rides the same managed path as the custom rules: one more
// group, anomaly.GroupName, beside picus-custom.
//
//   - bundled: both groups in the one file picus-custom.yml under RulesDir, then reload and confirm;
//   - file (an Edge writes picus-custom.yml for an external Prometheus): ManagedContent is that same
//     two-group file, so nothing changes on the Edge side;
//   - ruler: one more POST <ruler>/<namespace> with the anomaly group (DELETE .../picus-anomaly when
//     the pack has no enabled rule), confirmed and rolled back like picus-custom.
//
// Keeping a single file avoids a second managed kind and a second rule_files entry on every
// external Prometheus; keeping a second group gives the pack its own evaluation interval
// (anomaly.EvalInterval) and lets drift and the console tell the two apart.

// anomalyGroup is the pack's group as it is to be delivered now, and how many alerting rules it has
// (confirmLoaded counts them beside the custom ones), plus the sorted names of blocked shadow rules.
func (s *Service) anomalyGroup(ctx context.Context) (group rulefmt.RuleGroup, alerts int, blocked []string, err error) {
	pack := anomaly.Active()
	group, err = anomaly.Generate(pack)
	if err != nil {
		detail := textutil.ClipRunes(err.Error(), 300)
		return group, 0, nil, refuse(http.StatusBadRequest, "anomaly_invalid", "异常检测规则无法生成："+detail, map[string]any{"detail": detail})
	}
	blocked = s.blockedShadowRules(ctx, pack)
	kept := group.Rules[:0]
	for _, rule := range group.Rules {
		if rule.Alert != "" {
			if _, found := slices.BinarySearch(blocked, rule.Labels[anomaly.LabelAnomaly]); found {
				continue
			}
			alerts++
		}
		kept = append(kept, rule)
	}
	group.Rules = kept
	return group, alerts, blocked, nil
}

func enabledShadow(rule anomaly.Resolved) bool { return rule.Enabled && rule.Shadow }

func (s *Service) blockedShadowRules(ctx context.Context, pack *anomaly.Pack) []string {
	if pack == nil {
		return nil
	}
	var blocked []string
	for _, rule := range pack.Rules {
		if enabledShadow(rule) && !s.shadowIsolation(ctx, rule).OK {
			blocked = append(blocked, rule.Rule.Name)
		}
	}
	slices.Sort(blocked)
	return blocked
}

// WatchShadowIsolation republishes the managed rules when Alertmanager routing changes which shadow rules can run.
func (s *Service) WatchShadowIsolation(ctx context.Context, interval time.Duration, onChange func()) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			changed, err := s.reconcileShadowIsolation(ctx)
			if err != nil && ctx.Err() == nil {
				s.log.Warn("republish rules after shadow isolation change", "error", err)
			}
			if changed && onChange != nil {
				onChange()
			}
		}
	}
}

func (s *Service) reconcileShadowIsolation(ctx context.Context) (bool, error) {
	if pack := anomaly.Active(); pack == nil || !slices.ContainsFunc(pack.Rules, enabledShadow) {
		return false, nil
	}
	// Share this fresh routing with publish and leave the catalog locks free during the read.
	_, _ = s.shadowRouting(ctx, true)
	if ctx.Err() != nil {
		return false, nil
	}
	// A catalog editor can activate a tentative value before publishing it and committing.
	// Wait for all the catalogs feeding this publication to settle before reading their values.
	unlockCustom := catalog.Lock(Dir)
	defer unlockCustom()
	unlockProfiles := catalog.Lock(anomaly.ProfilesDir)
	defer unlockProfiles()
	unlockRules := catalog.Lock(anomaly.RulesDir)
	defer unlockRules()
	pack := anomaly.Active()
	if pack == nil || !slices.ContainsFunc(pack.Rules, enabledShadow) {
		return false, nil
	}
	blocked := s.blockedShadowRules(ctx, pack)
	if last := s.publishedBlocked.Load(); last != nil && slices.Equal(*last, blocked) {
		return false, nil
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := s.publish(ctx); err != nil {
		return false, err
	}
	return true, nil
}

type alertmanagerRouting interface {
	Routing(context.Context) (*alertmanager.Routing, error)
}

type shadowRoutingCache struct {
	mu      sync.Mutex
	routing *alertmanager.Routing
	err     error
	until   time.Time
	gen     uint64
}

const shadowRoutingTTL = time.Minute

func (s *Service) shadowRouting(ctx context.Context, refresh bool) (*alertmanager.Routing, error) {
	if s.am == nil {
		return nil, alertmanager.ErrNotConfigured
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cache := &s.shadowRoutes
	cache.mu.Lock()
	if !refresh && time.Now().Before(cache.until) {
		routing, err := cache.routing, cache.err
		cache.mu.Unlock()
		return routing, err
	}
	gen := cache.gen
	cache.mu.Unlock()

	routing, err := s.am.Routing(ctx)
	if ctx.Err() == nil {
		cache.mu.Lock()
		if refresh || cache.gen == gen || !time.Now().Before(cache.until) {
			cache.routing, cache.err, cache.until = routing, err, time.Now().Add(shadowRoutingTTL)
			cache.gen++
		}
		cache.mu.Unlock()
	}
	return routing, err
}

// ShadowIsolation is the running routing configuration's verdict for every alert of the rule.
type ShadowIsolation struct {
	OK        bool     `json:"ok"`
	Reason    string   `json:"reason"`
	Receivers []string `json:"receivers"`
}

func (s *Service) shadowIsolation(ctx context.Context, rule anomaly.Resolved) *ShadowIsolation {
	result := &ShadowIsolation{Receivers: []string{}}
	routing, err := s.shadowRouting(ctx, false)
	switch {
	case errors.Is(err, alertmanager.ErrNotConfigured):
		result.Reason = "未配置 Alertmanager"
		return result
	case err != nil:
		result.Reason = "无法读取 Alertmanager 运行配置"
		return result
	}
	// Only the labels every alert of the rule carries with the same value are known; the routing must
	// not read any other (instance, service, …), or one sample would not stand for every alert.
	labels := anomaly.AlertLabels(rule)
	labels["alertname"] = anomaly.AlertName(rule.Rule.Name)
	hits, varying := routing.MatchFixed(labels)
	if len(varying) > 0 {
		result.Reason = "路由按 " + strings.Join(varying, "、") + " 分流，无法证明这条规则的每条影子告警都只到 Picus；在最前面加一条只匹配 picus_shadow=\"true\"、只到 picus 的路由"
		return result
	}
	for _, hit := range hits {
		// Stricter than routing checks: a hidden URL counts as Picus only with Picus's token file.
		if !hit.SurePicus && !slices.Contains(result.Receivers, hit.Receiver) {
			result.Receivers = append(result.Receivers, hit.Receiver)
		}
	}
	switch {
	case len(hits) == 0:
		result.Reason = "影子告警未命中任何接收器"
	case len(result.Receivers) > 0:
		result.Reason = "影子告警命中非 Picus 接收器：" + strings.Join(result.Receivers, "、")
	default:
		result.OK = true
	}
	return result
}

// renderFile is the rule file of the bundled and file modes: picus-custom (when it has rules) and
// the anomaly group (when it has rules), checked the way Prometheus loads it.
func renderFile(custom rulefmt.RuleGroup, anomalyRules rulefmt.RuleGroup) ([]byte, error) {
	groups := rulefmt.RuleGroups{Groups: []rulefmt.RuleGroup{}}
	for _, group := range []rulefmt.RuleGroup{custom, anomalyRules} {
		if len(group.Rules) > 0 {
			groups.Groups = append(groups.Groups, group)
		}
	}
	content, err := yaml.Marshal(groups)
	if err != nil {
		return nil, fmt.Errorf("render rule file: %w", err)
	}
	if _, errs := rulefmt.Parse(content, false); len(errs) > 0 {
		detail := textutil.ClipRunes(errors.Join(errs...).Error(), 300)
		return nil, refuse(http.StatusBadRequest, "rule_invalid", "规则无法被 Prometheus 加载："+detail, map[string]any{"detail": detail})
	}
	return content, nil
}

// isPicusGroup says whether a loaded group is one Picus writes (custom or anomaly): checkNames
// skips them, drift and the list read them.
func isPicusGroup(name string) bool {
	return name == groupName || name == anomaly.GroupName
}
