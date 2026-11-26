package actioncatalog

import (
	"fmt"
	"path"
	"slices"
	"strings"
)

// ConfigGrant is one configuration file the machine's owner lets the change actions back up,
// change and restore, with the fields config.apply may set. Flag syntax (--action-config, entries
// separated by commas):
//
//	<format>:<absolute file path>=<field>|<field>...
//	nginx:/etc/nginx/nginx.conf=worker_processes|worker_connections
//	redis:/etc/redis/redis.conf=maxmemory|maxmemory-policy
//	properties:/opt/kafka/config/server.properties=num.network.threads|log.retention.hours
//
// A field ending in "*" is a prefix ("log.retention.*"). No DeniedConfigField can be granted.
type ConfigGrant struct {
	Format string   `json:"format"` // Format* constant
	Path   string   `json:"path"`   // clean absolute path of a regular file
	Fields []string `json:"fields"` // exact names, or a prefix followed by "*"
}

// ParseChangeScope adds the change actions' grants to s, validating every entry: package names
// (KindPackage), the package and backup directories (checkDir, not "/"), the config grants
// (ParseConfigGrants), backupMaxMB 0 (default 512) or 1..65536. Blank lists grant nothing.
func ParseChangeScope(s *Scope, packages, packageDir, configFiles, backupDir string, backupMaxMB int) error {
	names := splitList(packages)
	for _, name := range names {
		if _, reason := checkChangeKind(Param{Kind: KindPackage}, name); reason != "" {
			return fmt.Errorf("package %q: %s", name, reason)
		}
	}
	for _, arg := range []struct{ name, value string }{
		{"action-package-dir", packageDir}, {"action-backup-dir", backupDir},
	} {
		if arg.value != "" {
			if reason := checkDir(arg.value); reason != "" {
				return fmt.Errorf("%s: %s", arg.name, reason)
			}
		}
	}
	grants, err := ParseConfigGrants(configFiles)
	if err != nil {
		return err
	}
	if backupMaxMB < 0 || backupMaxMB > 65536 {
		return fmt.Errorf("action-backup-max-mb: must be between 0 and 65536")
	}
	if backupMaxMB == 0 {
		backupMaxMB = 512
	}
	s.Packages = append([]string{}, names...)
	s.PackageDir, s.ConfigFiles, s.BackupDir, s.BackupMaxMB = packageDir, grants, backupDir, backupMaxMB
	return nil
}

// ParseConfigGrants parses the --action-config list (syntax on ConfigGrant).
func ParseConfigGrants(list string) ([]ConfigGrant, error) {
	grants := []ConfigGrant{}
	seen := map[string]bool{}
	for _, entry := range splitList(list) {
		format, rest, _ := strings.Cut(entry, ":")
		_, known := deniedConfigNames[format]
		eq := strings.LastIndexByte(rest, '=')
		if !known || eq == -1 {
			return nil, fmt.Errorf("config grant %q: expected format:absolute-file=fields", entry)
		}
		file := rest[:eq]
		if reason := checkDir(file); reason != "" {
			return nil, fmt.Errorf("config grant %q: %s", entry, reason)
		}
		if seen[file] {
			return nil, fmt.Errorf("config grant %q: duplicate file", entry)
		}
		fields := strings.Split(rest[eq+1:], "|")
		if len(fields) > 64 {
			return nil, fmt.Errorf("config grant %q: too many fields", entry)
		}
		for _, field := range fields {
			name, prefix := strings.CutSuffix(field, "*")
			if !configFieldPattern.MatchString(name) || DeniedConfigField(format, name) {
				return nil, fmt.Errorf("config grant %q: invalid or denied field %q", entry, field)
			}
			if prefix {
				lower := strings.ToLower(name)
				for _, names := range [][]string{deniedConfigNames[format], deniedConfigPrefixes[format]} {
					for _, denied := range names {
						if strings.HasPrefix(denied, lower) {
							return nil, fmt.Errorf("config grant %q: field prefix %q includes denied fields", entry, field)
						}
					}
				}
			}
		}
		seen[file] = true
		grants = append(grants, ConfigGrant{Format: format, Path: file, Fields: fields})
	}
	return grants, nil
}

// AllowsPackage says whether the owner lists the package and set a package directory.
func (s Scope) AllowsPackage(name string) bool {
	return s.PackageDir != "" && slices.Contains(s.Packages, name)
}

// ConfigGrantsUnder returns the grants whose file is root or below root (root is a directory).
func (s Scope) ConfigGrantsUnder(root string) []ConfigGrant {
	if checkDir(root) != "" {
		return nil
	}
	var grants []ConfigGrant
	for _, grant := range s.ConfigFiles {
		if grant.Path == root || strings.HasPrefix(grant.Path, root+"/") {
			grants = append(grants, grant)
		}
	}
	return grants
}

// ConfigGrantFor returns the grant of root joined with file (KindRelFile), false when there is none.
func (s Scope) ConfigGrantFor(root, file string) (ConfigGrant, bool) {
	if _, reason := checkChangeKind(Param{Kind: KindRelFile}, file); reason != "" {
		return ConfigGrant{}, false
	}
	joined := path.Join(root, file)
	for _, grant := range s.ConfigGrantsUnder(root) {
		if grant.Path == joined {
			return grant, true
		}
	}
	return ConfigGrant{}, false
}

// AllowsField says whether the grant lets config.apply set field.
func (g ConfigGrant) AllowsField(field string) bool {
	if DeniedConfigField(g.Format, field) {
		return false
	}
	for _, pattern := range g.Fields {
		prefix, wildcard := strings.CutSuffix(pattern, "*")
		if field == pattern || wildcard && strings.HasPrefix(field, prefix) {
			return true
		}
	}
	return false
}

// checkChange is Scope.Check for the change actions; "" when allowed or not a change action.
func (s Scope) checkChange(actionID string, params map[string]string) string {
	switch actionID {
	case "service.reload":
		unit, ok := NormalizeUnit(params["unit"])
		if !ok || !s.AllowsUnit(unit) {
			return ReasonUnitNotAllowed
		}
	case "package.switch_version":
		if !s.AllowsPackage(params["package"]) {
			return ReasonPackageNotAllowed
		}
	case "config.backup", "config.restore":
		if s.BackupDir == "" {
			return ReasonBackupNotAllowed
		}
		if len(s.ConfigGrantsUnder(params["root"])) == 0 {
			return ReasonConfigNotAllowed
		}
	case "config.apply":
		if s.BackupDir == "" {
			return ReasonBackupNotAllowed
		}
		grant, ok := s.ConfigGrantFor(params["root"], params["file"])
		if !ok || params["format"] != "" && grant.Format != params["format"] {
			return ReasonConfigNotAllowed
		}
		fields, err := ParseFields(params["fields"])
		if err != nil {
			return ReasonFieldNotAllowed
		}
		for field := range fields {
			if !grant.AllowsField(field) {
				return ReasonFieldNotAllowed
			}
		}
	}
	return ""
}
