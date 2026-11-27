package anomaly

// Rule modes (Rule.Mode).
const (
	ModeActive = "active" // the default: alerts open incidents like any other rule
	ModeShadow = "shadow" // alerts are only counted (see LabelShadow)
)

// validMode reports whether a rule's mode is one this package knows ("" means ModeActive).
func validMode(mode string) bool { return mode == "" || mode == ModeActive || mode == ModeShadow }
