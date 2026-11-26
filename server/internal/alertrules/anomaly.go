package alertrules

import (
	"github.com/prometheus/prometheus/model/rulefmt"

	"picus/internal/anomaly"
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
	// TODO(codex): group, err = anomaly.Generate(anomaly.Active())；alerts = group.Rules 里 Alert != "" 的条数。
	//   出错返回 refuse(http.StatusBadRequest, "anomaly_invalid", "异常检测规则无法生成："+detail, {"detail": detail})，
	//   并把 "anomaly_invalid" 加进 ErrorCodes()（前端翻译键 alertrules.errors.anomaly_invalid 已加）。
	return rulefmt.RuleGroup{Name: anomaly.GroupName}, 0, nil
}

// renderFile is the rule file of the bundled and file modes: picus-custom (when it has rules) and
// the anomaly group (when it has rules), checked the way Prometheus loads it.
func renderFile(custom rulefmt.RuleGroup, anomalyRules rulefmt.RuleGroup) ([]byte, error) {
	// TODO(codex): 把现有 renderRules 的"组装 RuleGroups → yaml.Marshal → rulefmt.Parse 回读"拆出来复用：
	//   groups 依次放 custom（len(Rules)>0 时）与 anomalyRules（len(Rules)>0 时）；两组都空时与现在一样输出
	//   "groups: []"。renderRules 仍返回 picus-custom 自己的 group（compareGroup/Ruler 用），buildRules 里
	//   value.content 改为 renderFile(value.group, anomalyGroup()) 的结果。
	//   注意：anomaly 目录变化时 alert-rules 目录的 Build 不会重跑，所以文件内容不能只在 buildRules 里算一次——
	//   改为在 publish 与 fileContent() 里按当前 activeRules + anomaly.Active() 现算（或在 anomaly 激活时
	//   重算缓存），保证两个目录任一变化后下发的都是最新的两组。
	return nil, nil
}

// isPicusGroup says whether a loaded group is one Picus writes (custom or anomaly): checkNames
// skips them, drift and the list read them.
func isPicusGroup(name string) bool {
	return name == groupName || name == anomaly.GroupName
}
