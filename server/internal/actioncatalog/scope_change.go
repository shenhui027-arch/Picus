package actioncatalog

import "errors"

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
	// TODO(codex): splitList(packages), each through checkChangeKind(Param{Kind: KindPackage}) ->
	// error "package %q: ..." on refusal; packageDir and backupDir "" or checkDir()=="" (else error);
	// s.ConfigFiles = ParseConfigGrants(configFiles); BackupMaxMB default 512. Leave s.Packages,
	// s.ConfigFiles non-nil empty slices when nothing is granted (facts show [] not null).
	return errors.New("TODO(codex): ParseChangeScope")
}

// ParseConfigGrants parses the --action-config list (syntax on ConfigGrant).
func ParseConfigGrants(list string) ([]ConfigGrant, error) {
	// TODO(codex): splitList; per entry cut "<format>:" (FormatProperties, FormatRedis, FormatNginx
	// only), then cut the last "=" into path and fields. Path: checkDir rules (clean, absolute, no
	// control characters), not ending in "/". Fields: split on "|", 1..64 per file, each
	// ^[A-Za-z][A-Za-z0-9_.-]{0,63}\*?$ and !DeniedConfigField(format, name without "*"); a prefix
	// pattern must not match a denied field either (check DeniedConfigField(format, prefix+"x") is
	// not enough: refuse a prefix that is a prefix of any denied name of that format). The same path
	// twice -> error. Error messages name the entry, never secrets (there are none here).
	return nil, errors.New("TODO(codex): ParseConfigGrants")
}

// AllowsPackage says whether the owner lists the package and set a package directory.
func (s Scope) AllowsPackage(name string) bool {
	// TODO(codex): s.PackageDir != "" && exact match in s.Packages.
	return false
}

// ConfigGrantsUnder returns the grants whose file is root or below root (root is a directory).
func (s Scope) ConfigGrantsUnder(root string) []ConfigGrant {
	// TODO(codex): path prefix match on whole elements (root+"/"), like CleanRoot.
	return nil
}

// ConfigGrantFor returns the grant of root joined with file (KindRelFile), false when there is none.
func (s Scope) ConfigGrantFor(root, file string) (ConfigGrant, bool) {
	// TODO(codex): path.Join(root, file) must stay under root and equal a grant's Path exactly.
	return ConfigGrant{}, false
}

// AllowsField says whether the grant lets config.apply set field.
func (g ConfigGrant) AllowsField(field string) bool {
	// TODO(codex): exact or "*" prefix match, and never DeniedConfigField(g.Format, field).
	return false
}

// checkChange is Scope.Check for the change actions; "" when allowed or not a change action.
func (s Scope) checkChange(actionID string, params map[string]string) string {
	// TODO(codex): (s.Actions is already checked by Check.)
	//   service.reload:          NormalizeUnit + AllowsUnit, else ReasonUnitNotAllowed (same list as restart).
	//   package.switch_version:  AllowsPackage(params["package"]) else ReasonPackageNotAllowed.
	//   config.backup:           BackupDir == "" -> ReasonBackupNotAllowed; no ConfigGrantsUnder(root) -> ReasonConfigNotAllowed.
	//   config.apply:            BackupDir == "" -> ReasonBackupNotAllowed; ConfigGrantFor(root, file) else
	//                            ReasonConfigNotAllowed; every field of ParseFields(params["fields"]) AllowsField
	//                            else ReasonFieldNotAllowed (also when fields does not parse).
	//   config.restore:          BackupDir == "" -> ReasonBackupNotAllowed; no ConfigGrantsUnder(root) -> ReasonConfigNotAllowed.
	if a, ok := Lookup(actionID); ok && a.ChangeOnly {
		return ReasonConfigNotAllowed // deny until filled
	}
	return ""
}
