package alertrules

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/prometheus/prometheus/model/rulefmt"
	"gopkg.in/yaml.v3"

	"picus/internal/anomaly"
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
// (confirmLoaded counts them beside the custom ones). An empty group is not delivered.
func anomalyGroup() (group rulefmt.RuleGroup, alerts int, err error) {
	group, err = anomaly.Generate(anomaly.Active())
	if err != nil {
		detail := textutil.ClipRunes(err.Error(), 300)
		return group, 0, refuse(http.StatusBadRequest, "anomaly_invalid", "异常检测规则无法生成："+detail, map[string]any{"detail": detail})
	}
	for _, rule := range group.Rules {
		if rule.Alert != "" {
			alerts++
		}
	}
	return group, alerts, nil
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
