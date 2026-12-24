package actioncatalog

import (
	"fmt"
	"net"
	"strconv"
	"strings"
	"unicode"
)

// Scope is what the owner of a machine lets the platform do on it. The zero value allows nothing.
type Scope struct {
	Actions     bool     `json:"actions"`              // --allow-actions: the master switch for action.run
	Units       []string `json:"units"`                // restartable units; a trailing "*" is a wildcard ("app-*")
	Containers  []string `json:"containers,omitempty"` // restartable containers; a trailing "*" is a wildcard ("app-*")
	CleanDirs   []string `json:"clean_dirs"`           // roots files may be cleaned under
	CertTargets []string `json:"cert_targets"`         // host:port the certificate check may dial; loopback is always allowed

	// What the change actions may touch (scope_change.go); all empty unless the owner sets them.
	Packages    []string      `json:"packages"`                // --action-packages: package names package.switch_version may switch
	PackageDir  string        `json:"package_dir,omitempty"`   // --action-package-dir: the only place package files are taken from
	ConfigFiles []ConfigGrant `json:"config_files"`            // --action-config: files config.* may back up, change and restore
	BackupDir   string        `json:"backup_dir,omitempty"`    // --action-backup-dir: where config.backup keeps restore points
	BackupMaxMB int           `json:"backup_max_mb,omitempty"` // --action-backup-max-mb: total size of the restore points kept
}

// Reasons Scope.Check gives.
const (
	ReasonActionsDisabled = "actions_disabled"
	// ReasonUnitNotAllowed means the unit is absent from this Edge's restart allowlist
	// (--action-units at installation, reported in facts). The server rejects the proposal
	// without creating an approval; host authorization failures during execution are unit_not_authorized.
	ReasonUnitNotAllowed      = "unit_not_allowed"
	ReasonContainerNotAllowed = "container_not_allowed"
	ReasonDirNotAllowed       = "dir_not_allowed"
)

// ParseScope builds a Scope from comma-separated lists, validating every entry. Blank entries are skipped.
func ParseScope(allowActions bool, units, cleanDirs, certTargets string) (Scope, error) {
	s := Scope{Actions: allowActions, Units: []string{}, CleanDirs: []string{}, CertTargets: []string{}}
	for _, u := range splitList(units) {
		pattern, err := parseUnitPattern(u)
		if err != nil {
			return Scope{}, err
		}
		s.Units = append(s.Units, pattern)
	}
	for _, d := range splitList(cleanDirs) {
		if reason := checkDir(d); reason != "" {
			return Scope{}, fmt.Errorf("clean dir %q: %s", d, reason)
		}
		s.CleanDirs = append(s.CleanDirs, d)
	}
	for _, t := range splitList(certTargets) {
		if !validTarget(t) {
			return Scope{}, fmt.Errorf("cert target %q: want host:port", t)
		}
		s.CertTargets = append(s.CertTargets, t)
	}
	return s, nil
}

func splitList(list string) []string {
	var out []string
	for _, item := range strings.Split(list, ",") {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}

// parseUnitPattern accepts a service unit name, or a name prefix followed by "*". An exact name is
// stored completed with ".service".
func parseUnitPattern(raw string) (string, error) {
	if prefix, wildcard := strings.CutSuffix(raw, "*"); wildcard {
		if !unitPattern.MatchString(prefix) {
			return "", fmt.Errorf("unit pattern %q: want a name prefix followed by *", raw)
		}
		if DeniedUnit(prefix) {
			return "", fmt.Errorf("unit pattern %q: these units can never be restarted", raw)
		}
		return raw, nil
	}
	unit, ok := NormalizeUnit(raw)
	if !ok {
		return "", fmt.Errorf("unit %q: not a restartable service unit name", raw)
	}
	return unit, nil
}

func validTarget(target string) bool {
	for _, r := range target {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return false
		}
	}
	host, port, err := net.SplitHostPort(target)
	if err != nil || host == "" {
		return false
	}
	n, err := strconv.Atoi(port)
	return err == nil && strconv.Itoa(n) == port && n >= 1 && n <= 65535
}

// AllowsUnit says whether unit (already normalized) is in the owner's list. Patterns match with or
// without ".service"; a DeniedUnit is never allowed.
func (s Scope) AllowsUnit(unit string) bool {
	if DeniedUnit(unit) {
		return false
	}
	for _, p := range s.Units {
		if prefix, wildcard := strings.CutSuffix(p, "*"); wildcard {
			if strings.HasPrefix(unit, prefix) {
				return true
			}
			continue
		}
		// Only add the suffix to bare names: app.service must not allow app.service.service.
		if unit == p || !strings.HasSuffix(p, serviceSuffix) && unit == p+serviceSuffix {
			return true
		}
	}
	return false
}

// ParseContainerScope parses a comma-separated list of allowed Docker container names or prefix
// patterns (ending with "*") into s.Containers. DeniedContainer prefixes/names are rejected.
func ParseContainerScope(s *Scope, containers string) error {
	var out []string
	for _, item := range splitList(containers) {
		if prefix, wildcard := strings.CutSuffix(item, "*"); wildcard {
			if !containerPattern.MatchString(prefix) {
				return fmt.Errorf("container pattern %q: want a name prefix followed by *", item)
			}
			if DeniedContainer(prefix) {
				return fmt.Errorf("container pattern %q: these containers can never be restarted", item)
			}
			out = append(out, item)
			continue
		}
		name, ok := NormalizeContainer(item)
		if !ok {
			return fmt.Errorf("container %q: not a restartable container name", item)
		}
		out = append(out, name)
	}
	s.Containers = out
	return nil
}

// AllowsContainer says whether container (already validated) is in the owner's list; a
// DeniedContainer is never allowed.
func (s Scope) AllowsContainer(container string) bool {
	if _, ok := NormalizeContainer(container); !ok {
		return false
	}
	for _, p := range s.Containers {
		if prefix, wildcard := strings.CutSuffix(p, "*"); wildcard {
			if strings.HasPrefix(container, prefix) {
				return true
			}
			continue
		}
		if container == p {
			return true
		}
	}
	return false
}

// CleanRoot returns the longest of the owner's clean dirs that dir is, or is below.
func (s Scope) CleanRoot(dir string) (string, bool) {
	best := ""
	for _, root := range s.CleanDirs {
		if (dir == root || strings.HasPrefix(dir, root+"/")) && len(root) > len(best) {
			best = root
		}
	}
	return best, best != ""
}

// AllowsDir says whether dir is one of the owner's clean dirs or below one.
func (s Scope) AllowsDir(dir string) bool {
	_, ok := s.CleanRoot(dir)
	return ok
}

// AllowsCertTarget says whether the certificate check may dial target: it is listed, or its host is
// loopback (localhost, 127.0.0.0/8, ::1).
func (s Scope) AllowsCertTarget(target string) bool {
	host, _, err := net.SplitHostPort(target)
	if err != nil {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return true
	}
	for _, t := range s.CertTargets {
		if strings.EqualFold(t, target) {
			return true
		}
	}
	return false
}

// Check says why the scope refuses an action, or "": "actions_disabled", "unit_not_allowed", "dir_not_allowed".
// It looks only at the scope; the parameters themselves are validated by Steps.
func (s Scope) Check(actionID string, params map[string]string) string {
	if !s.Actions {
		return ReasonActionsDisabled
	}
	switch actionID {
	case "service.restart":
		unit, ok := NormalizeUnit(params["unit"])
		if !ok || !s.AllowsUnit(unit) {
			return ReasonUnitNotAllowed
		}
	case "files.cleanup":
		if checkDir(params["dir"]) != "" || !s.AllowsDir(params["dir"]) {
			return ReasonDirNotAllowed
		}
	case "docker.restart":
		container, ok := NormalizeContainer(params["container"])
		if !ok || !s.AllowsContainer(container) {
			return ReasonContainerNotAllowed
		}
	default:
		return s.checkChange(actionID, params)
	}
	return ""
}
