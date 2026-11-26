package actioncatalog

// The fixed actions of a change run (docs/设计/变更沉淀成技能.md §4, §5, PR 3): switching a system
// package between two versions, backing up / changing / restoring registered configuration files,
// and reloading a service. They are ChangeOnly: a change run files them step by step with an
// operation id (the Edge's one-time ledger) and expectations the Edge checks again (source version,
// configuration baseline, unit), through method change.run. Package actions and action.run never
// see them.
//
// There is still no way to run an arbitrary command: each is one Edge builtin with typed
// arguments. A package comes only from a file the machine's owner put into the package directory
// (Scope.PackageDir), matched by name, version and sha256; no repository URL, file path or option
// ever comes from the platform. A configuration change sets only fields the owner registered for
// that file (Scope.ConfigFiles) and refuses fields that load code, widen privileges or point
// outside the file's directory (DeniedConfigField).

import (
	"bytes"
	"encoding/json"
	"errors"
	"path"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Parameter kinds of the change actions.
const (
	KindPackage      = "package"       // a system package name (Debian/RPM syntax); Scope.Packages decides
	KindVersion      = "version"       // a full package version, epoch and release included ("1:1.26.3-1.el9")
	KindDigest       = "digest"        // lowercase sha256 hex, 64 characters
	KindRelFile      = "rel_file"      // a clean relative file path under the action's root ("nginx.conf", "conf.d/a.conf")
	KindFields       = "fields"        // canonical JSON object of field -> value (CanonicalFields), at most MaxConfigFields
	KindBackupID     = "backup_id"     // an Edge backup receipt id, BackupIDPattern
	KindConfigFormat = "config_format" // the reviewed parser for a configuration edit
)

// Approval classes (Action.Classes). A step with any of them is approved host by host and step by
// step, always: also in a run that has earned group approval (design §8 decision 2 and 4).
const (
	ClassRoot    = "root"    // runs with root privileges on the host (through the change helper)
	ClassRestart = "restart" // restarts or reloads a service
	ClassConfig  = "config"  // changes a configuration file
	ClassPackage = "package" // runs the system package manager
)

// Builtins of the change actions, implemented by the Edge (internal/edge/change*.go) and, for what
// needs root, by its change helper.
const (
	BuiltinPackageSwitch = "package.switch"
	BuiltinConfigBackup  = "config.backup"
	BuiltinConfigApply   = "config.apply"
	BuiltinConfigRestore = "config.restore"
)

// Configuration file formats a grant may name (ConfigGrant.Format); each has a fixed field editor
// on the Edge.
const (
	FormatProperties = "properties" // key=value lines (Java .properties: Kafka server.properties)
	FormatRedis      = "redis"      // "directive value..." lines (redis.conf)
	FormatNginx      = "nginx"      // a simple directive "name value...;" in the main context only
)

// Limits of the change parameters.
const (
	MaxConfigFields     = 16
	MaxConfigFieldValue = 256 // bytes
	MaxVersionBytes     = 128
	// changeTimeout bounds one change action on the Edge: a package transaction can take minutes.
	changeTimeout = 10 * time.Minute
)

// BackupIDPattern is the shape of an Edge backup receipt id.
var BackupIDPattern = regexp.MustCompile(`^bk-[0-9a-f]{32}$`)

// ErrNotChangeAction means ChangeSteps was asked for an action that does not support change runs.
var ErrNotChangeAction = errors.New("not a change action")

// Reasons Scope.Check gives for the change actions, besides ReasonActionsDisabled and ReasonUnitNotAllowed.
const (
	ReasonPackageNotAllowed = "package_not_allowed" // not in --action-packages, or no --action-package-dir
	ReasonConfigNotAllowed  = "config_not_allowed"  // no --action-config grant under that root / for that file
	ReasonFieldNotAllowed   = "field_not_allowed"   // a field the grant does not list, or a DeniedConfigField
	ReasonBackupNotAllowed  = "backup_not_allowed"  // no --action-backup-dir
)

var changeActions = []Action{
	{
		ID: "package.switch_version", Risk: RiskHigh, Timeout: changeTimeout, ChangeOnly: true,
		Classes: []string{ClassRoot, ClassPackage},
		Params: []Param{
			{Name: "package", Kind: KindPackage, Required: true},
			{Name: "from_version", Kind: KindVersion, Required: true},
			{Name: "to_version", Kind: KindVersion, Required: true},
			// The sha256 of the pre-placed package file the precheck found for to_version; the
			// approver sees it, the Edge refuses any other file.
			{Name: "artifact", Kind: KindDigest, Runtime: true},
		},
		build: func(v map[string]string) []Step {
			return []Step{{Builtin: BuiltinPackageSwitch, Args: map[string]string{
				"package": v["package"], "from_version": v["from_version"], "to_version": v["to_version"],
				"artifact": v["artifact"],
				// How the Edge always behaves, spelled out for the approver and the audit trail.
				"source": "package_dir", "gpgcheck": "on", "transaction": "single_package",
			}}}
		},
	},
	{
		ID: "service.reload", Risk: RiskMedium, Timeout: actionTimeout, ChangeOnly: true,
		Classes: []string{ClassRestart},
		Params:  []Param{{Name: "unit", Kind: KindUnit, Required: true}},
		build: func(v map[string]string) []Step {
			return []Step{
				{Exec: []string{"systemctl", "reload", "--", v["unit"]}},
				{Builtin: BuiltinWaitActive, Args: map[string]string{"unit": v["unit"], "timeout_seconds": waitActiveSeconds}},
			}
		},
	},
	{
		ID: "config.backup", Risk: RiskLow, Timeout: actionTimeout, ChangeOnly: true,
		Classes: []string{ClassRoot},
		Params:  []Param{{Name: "root", Kind: KindPath, Required: true}},
		build: func(v map[string]string) []Step {
			return []Step{{Builtin: BuiltinConfigBackup, Args: map[string]string{
				"root": v["root"], "files": "granted", "follow_links": "false",
			}}}
		},
	},
	{
		ID: "config.apply", Risk: RiskHigh, Timeout: actionTimeout, ChangeOnly: true,
		Classes: []string{ClassRoot, ClassConfig},
		Params: []Param{
			{Name: "root", Kind: KindPath, Required: true},
			{Name: "file", Kind: KindRelFile, Required: true},
			{Name: "format", Kind: KindConfigFormat},
			{Name: "fields", Kind: KindFields, Required: true},
			// The file's digest the run's precheck saw (configuration baseline) and the backup that
			// covers it; both bound when the step becomes ready.
			{Name: "baseline", Kind: KindDigest, Runtime: true},
			{Name: "backup_id", Kind: KindBackupID, Runtime: true},
		},
		build: func(v map[string]string) []Step {
			args := map[string]string{
				"root": v["root"], "file": v["file"], "fields": v["fields"],
				"baseline": v["baseline"], "backup_id": v["backup_id"],
				"atomic": "true", "keep_mode": "true",
			}
			if v["format"] != "" {
				args["format"] = v["format"]
			}
			return []Step{{Builtin: BuiltinConfigApply, Args: args}}
		},
	},
	{
		ID: "config.restore", Risk: RiskHigh, Timeout: actionTimeout, ChangeOnly: true,
		Classes: []string{ClassRoot, ClassConfig},
		Params: []Param{
			{Name: "root", Kind: KindPath, Required: true},
			// Only this restore point; the files it holds are restored only where the current
			// digest is still expect (what the run's apply left), anything else is an external change.
			{Name: "backup_id", Kind: KindBackupID, Runtime: true},
			{Name: "expect", Kind: KindDigest, Runtime: true},
		},
		build: func(v map[string]string) []Step {
			return []Step{{Builtin: BuiltinConfigRestore, Args: map[string]string{
				"root": v["root"], "backup_id": v["backup_id"], "expect": v["expect"], "atomic": "true",
			}}}
		},
	},
}

func init() { catalog = append(catalog, changeActions...) }

// SupportsChange reports whether the action can run through the change feature.
func (a Action) SupportsChange() bool { return a.ChangeOnly || a.changeShared }

// ChangeSteps is Steps for a change-capable action with every Runtime parameter required as well. The
// change run calls it when a step becomes ready (with the runtime values bound) and the Edge calls
// it on every change.run. Not a change action -> ErrNotChangeAction.
func ChangeSteps(id string, params map[string]string) ([]Step, error) {
	a, ok := Lookup(id)
	if !ok {
		return nil, ErrUnknownAction
	}
	if !a.SupportsChange() {
		return nil, ErrNotChangeAction
	}
	for _, p := range a.Params {
		if p.Runtime && params[p.Name] == "" {
			return nil, &ParamError{Param: p.Name, Reason: "required"}
		}
	}
	return Steps(id, params)
}

// PerHostAlways reports whether a step of the action must always be approved on its own, host by
// host: it has an approval class (root, restart, config, package).
func (a Action) PerHostAlways() bool { return len(a.Classes) > 0 }

var (
	packagePattern     = regexp.MustCompile(`^[a-z0-9][a-z0-9+._-]{0,99}$`)
	versionPattern     = regexp.MustCompile(`^[0-9][0-9A-Za-z.+~:_-]{0,127}$`)
	digestPattern      = regexp.MustCompile(`^[0-9a-f]{64}$`)
	filePartPattern    = regexp.MustCompile(`^[A-Za-z0-9._@+-]{1,128}$`)
	configFieldPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]{0,63}$`)
)

// checkChangeKind validates one value of a change parameter kind and returns it in the form the
// steps use, or why it is refused. Reasons never quote the value.
func checkChangeKind(p Param, raw string) (string, string) {
	switch p.Kind {
	case KindPackage:
		if !packagePattern.MatchString(raw) {
			return "", "invalid package name"
		}
	case KindVersion:
		if len(raw) > MaxVersionBytes || !versionPattern.MatchString(raw) || strings.Count(raw, ":") > 1 {
			return "", "invalid package version"
		}
	case KindDigest:
		if !digestPattern.MatchString(raw) {
			return "", "invalid sha256 digest"
		}
	case KindRelFile:
		if len(raw) > 255 || path.IsAbs(raw) || path.Clean(raw) != raw {
			return "", "must be a clean relative file path"
		}
		for part := range strings.SplitSeq(raw, "/") {
			if part == "." || part == ".." || !filePartPattern.MatchString(part) {
				return "", "must be a clean relative file path"
			}
		}
	case KindFields:
		fields, err := CanonicalFields(raw)
		if err != nil {
			return "", "invalid configuration fields"
		}
		return fields, ""
	case KindBackupID:
		if !BackupIDPattern.MatchString(raw) {
			return "", "invalid backup id"
		}
	case KindConfigFormat:
		if _, ok := deniedConfigNames[raw]; !ok {
			return "", "invalid configuration format"
		}
	default:
		return "", "unknown parameter kind"
	}
	return raw, ""
}

// CanonicalFields parses a KindFields value and returns it compact with keys sorted.
func CanonicalFields(raw string) (string, error) {
	fields, err := ParseFields(raw)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(fields); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}

// ParseFields is the field map of a canonical KindFields value.
func ParseFields(canonical string) (map[string]string, error) {
	var values map[string]*string
	if !utf8.ValidString(canonical) || json.Unmarshal([]byte(canonical), &values) != nil ||
		len(values) == 0 || len(values) > MaxConfigFields {
		return nil, errors.New("invalid configuration fields")
	}
	fields := make(map[string]string, len(values))
	for name, value := range values {
		if !configFieldPattern.MatchString(name) || value == nil || len(*value) > MaxConfigFieldValue ||
			strings.ContainsAny(*value, ";|&$<>`'\"\\#{}") || strings.ContainsFunc(*value, unicode.IsControl) {
			return nil, errors.New("invalid configuration field or value")
		}
		fields[name] = *value
	}
	return fields, nil
}

var deniedConfigNames = map[string][]string{
	FormatNginx: {
		"include", "load_module", "user", "pid", "env", "working_directory", "daemon",
		"master_process", "error_log", "access_log", "root", "alias", "auth_basic_user_file",
	},
	FormatRedis: {
		"loadmodule", "rename-command", "dir", "dbfilename", "requirepass", "masterauth",
		"masteruser", "logfile", "pidfile", "include", "enable-debug-command",
		"enable-module-command", "enable-protected-configs", "aclfile",
	},
	FormatProperties: {
		"authorizer.class.name", "principal.builder.class", "listeners", "advertised.listeners",
		"sasl.jaas.config", "log.dirs",
	},
}

var deniedConfigPrefixes = map[string][]string{
	FormatNginx:      {"lua", "perl", "js_", "ssl_", "proxy_ssl_", "grpc_ssl_", "uwsgi_ssl_"},
	FormatRedis:      {"unixsocket", "tls-"},
	FormatProperties: {"authorizer", "plugin"},
}

// DeniedConfigField reports whether no grant may ever list this field of a format: it loads code
// or modules, runs commands, changes who the service runs as, or points the service at files or
// directories outside its configuration (design §5: "拒绝通过配置加载代码、扩大权限或跳出路径范围").
func DeniedConfigField(format, field string) bool {
	field = strings.ToLower(strings.TrimSpace(field))
	names, ok := deniedConfigNames[format]
	if !ok {
		return true
	}
	for _, name := range names {
		if field == name {
			return true
		}
	}
	for _, prefix := range deniedConfigPrefixes[format] {
		if strings.HasPrefix(field, prefix) {
			return true
		}
	}
	switch format {
	case FormatNginx:
		return strings.Contains(field, "_by_lua") || strings.HasSuffix(field, "_path") ||
			strings.HasSuffix(field, "_file") || strings.HasSuffix(field, "_key")
	case FormatProperties:
		for _, token := range []string{"sasl", "ssl", "password"} {
			if strings.Contains(field, token) {
				return true
			}
		}
		for _, suffix := range []string{".class", ".classes", ".class.name", ".path", ".dir", ".dirs", ".file", ".location", ".jaas.config"} {
			if strings.HasSuffix(field, suffix) {
				return true
			}
		}
	}
	return false
}
