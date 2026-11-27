package anomaly

// Rule modes (Rule.Mode).
const (
	ModeActive = "active" // the default: alerts open incidents like any other rule
	ModeShadow = "shadow" // alerts are only counted (see LabelShadow)
)

// validMode reports whether a rule's mode is one this package knows ("" means ModeActive).
// TODO(codex): use it in rule validation (catalog.go) with a zh-CN message like the other checks,
// and set Resolved.Shadow when resolving a rule.
func validMode(mode string) bool { return mode == "" || mode == ModeActive || mode == ModeShadow }
