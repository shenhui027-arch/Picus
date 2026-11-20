package config

const removedFusionHint = "该项已移除，内置值不变；改过的值写进现场补充目录 catalog.d/fusion/"

// removedKeys are keys earlier versions accepted and this one no longer does, with where their
// setting went. They are still rejected; the hint only tells an upgrade what to do instead.
var removedKeys = map[string]string{
	"topology.stale_after": "该项已移除，新鲜度窗口改按来源设置：topology.freshness.<来源>（edge、traces、kube、snmp、devices），不写则为 topology.freshness_factor 倍的运行间隔",
	"fusion.host_rules":    removedFusionHint,
	"fusion.peer_labels":   removedFusionHint,
	"fusion.shared_labels": removedFusionHint,
	"agent.redaction":      "该段已移除，内置脱敏规则默认全部启用；追加的正则、停用的内置规则写进现场补充目录 catalog.d/redaction/",
}
