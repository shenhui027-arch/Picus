package edge

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"picus/internal/actioncatalog"
	"picus/internal/edgeproto"
)

// config.backup / config.apply / config.restore: only files the owner granted (Scope.ConfigFiles),
// only fields the grant lists (ConfigGrant.AllowsField), restore points only in Scope.BackupDir.
//
// Restore point layout (written by the change helper as root, mode 0700 directories, 0600 files):
//
//	<BackupDir>/<backup id>/receipt.json     edgeproto.BackupReceipt (expires_at = created + retention days)
//	<BackupDir>/<backup id>/files/<n>        the saved content of receipt.Files[n]
//
// A backup id is "bk-" + 32 hex from crypto/rand. A backup larger than Scope.BackupMaxMB in total
// (with the ones kept) is refused (backup_space) before anything is copied. Expired restore points
// are deleted by sweepBackups (on Edge start and hourly), by the expiry in their own receipt: the
// Edge never needs the platform to clean them.
//
// Writing a file (apply and restore) is atomic and keeps owner, group and mode: write
// "<dir>/.picus-<random>" with O_EXCL|O_NOFOLLOW, fsync, chown/chmod to the original, rename over
// the target, fsync the directory. The target and every parent must not be a symlink (Lstat walk
// from "/"), the target must be a regular file. SELinux context: copy it (getxattr/setxattr
// security.selinux) when the file has one.
//
// Field editors (applyFields), one per ConfigGrant.Format, change only the lines of the granted
// fields and keep everything else byte for byte (comments, order, blank lines):
//
//	properties: "key=value" / "key: value" lines, first unescaped separator; set replaces the value of
//	            the last occurrence (Java semantics) or appends "key=value" at the end when absent.
//	redis:      "directive arg..." lines, directive case-insensitive; one occurrence: replace the
//	            arguments; several (e.g. save): refuse field_multi; absent: append.
//	nginx:      a simple directive in the main context only (brace depth 0, outside any block):
//	            "name value...;" on one line; absent: refuse field_absent (no insertion into nginx
//	            files); inside a block or spread over lines: refuse field_unsupported.
//
// Values are written as given (already validated: no control characters, quotes, ";", "#", braces).

func precheckConfig(ctx context.Context, x *ChangeExecutor, params map[string]string) edgeproto.ChangeActionFinding {
	action := actioncatalog.BuiltinConfigBackup
	if params["file"] != "" {
		action = actioncatalog.BuiltinConfigApply
	} else if params["backup_id"] != "" {
		action = actioncatalog.BuiltinConfigRestore
	}
	r, refusal := readConfigChange(ctx, x, action, params)
	return edgeproto.ChangeActionFinding{OK: refusal == "", Reason: refusal, Config: r.Config, AlreadyAt: r.AlreadyAt}
}

func checkConfigBackup(ctx context.Context, x *ChangeExecutor, params map[string]string, expect edgeproto.ChangeExpect) (edgeproto.ChangeState, string) {
	r, refusal := readConfigChange(ctx, x, actioncatalog.BuiltinConfigBackup, params)
	before := edgeproto.ChangeState{At: x.clock(), Config: r.Config}
	if refusal != "" {
		return before, refusal
	}
	if reason := checkExpect(before, expect); reason != "" {
		return before, "precondition:" + reason
	}
	if len(before.Config) != len(expect.Config) {
		return before, "precondition:" + edgeproto.ChangePreconditionBaseline
	}
	return before, ""
}

func runConfigBackup(ctx context.Context, x *ChangeExecutor, params map[string]string, opID string, retentionDays int, out io.Writer) (edgeproto.ActionResult, *edgeproto.BackupReceipt, *edgeproto.PackageReceipt) {
	args := maps.Clone(params)
	args["retention_days"] = strconv.Itoa(retentionDays)
	return runChangeConfig(ctx, x, actioncatalog.BuiltinConfigBackup, args, opID, out)
}

func checkConfigApply(ctx context.Context, x *ChangeExecutor, params map[string]string, expect edgeproto.ChangeExpect) (edgeproto.ChangeState, string) {
	r, refusal := readConfigChange(ctx, x, actioncatalog.BuiltinConfigApply, params)
	before := edgeproto.ChangeState{At: x.clock(), Config: r.Config}
	if reason := checkExpect(before, expect); reason != "" && refusal == "" {
		refusal = "precondition:" + reason
	}
	return before, refusal
}

func runConfigApply(ctx context.Context, x *ChangeExecutor, params map[string]string, opID string, _ int, out io.Writer) (edgeproto.ActionResult, *edgeproto.BackupReceipt, *edgeproto.PackageReceipt) {
	return runChangeConfig(ctx, x, actioncatalog.BuiltinConfigApply, params, opID, out)
}

func checkConfigRestore(ctx context.Context, x *ChangeExecutor, params map[string]string, expect edgeproto.ChangeExpect) (edgeproto.ChangeState, string) {
	r, refusal := readConfigChange(ctx, x, actioncatalog.BuiltinConfigRestore, configExpectedParams(params, expect.Config))
	before := edgeproto.ChangeState{At: x.clock(), Config: r.Config}
	if reason := checkExpect(before, expect); reason != "" && refusal == "" {
		refusal = "precondition:" + reason
	}
	return before, refusal
}

func runConfigRestore(ctx context.Context, x *ChangeExecutor, params map[string]string, opID string, _ int, out io.Writer) (edgeproto.ActionResult, *edgeproto.BackupReceipt, *edgeproto.PackageReceipt) {
	return runChangeConfig(ctx, x, actioncatalog.BuiltinConfigRestore, params, opID, out)
}

func afterConfig(ctx context.Context, x *ChangeExecutor, params map[string]string) edgeproto.ChangeState {
	r, _ := readConfigChange(ctx, x, actioncatalog.BuiltinConfigBackup, map[string]string{"root": params["root"], "check_space": "false"})
	return edgeproto.ChangeState{At: x.clock(), Config: r.Config}
}

// applyFields returns content with the fields set by the format's editor (comment above), or a
// refusal code.
func applyFields(format string, content []byte, fields map[string]string) ([]byte, string) {
	switch format {
	case actioncatalog.FormatProperties, actioncatalog.FormatRedis:
		return editConfigLines(format, content, fields)
	case actioncatalog.FormatNginx:
		return editNginxFields(content, fields)
	default:
		return nil, "field_unsupported"
	}
}

// sweepBackups deletes the restore points in dir whose receipt expired before now, and any
// directory without a readable receipt older than one day. It returns how many were deleted.
func sweepBackups(dir string, now time.Time) (int, error) {
	base, err := openBackupDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer base.Close()
	files, err := base.ReadDir(-1)
	if err != nil {
		return 0, err
	}
	count := 0
	var failed error
	for _, file := range files {
		id := file.Name()
		if !file.IsDir() || !actioncatalog.BackupIDPattern.MatchString(id) {
			continue
		}
		point, err := readBackupReceipt(dir, id)
		if err == nil {
			if point.ExpiresAt.After(now) {
				continue
			}
		} else if info, err := file.Info(); err != nil || !info.ModTime().Before(now.Add(-24*time.Hour)) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(dir, id)); err != nil {
			failed = errors.Join(failed, err)
			continue
		}
		count++
	}
	if count != 0 {
		failed = errors.Join(failed, base.Sync())
	}
	return count, failed
}

const (
	configFileLimit   = 8 << 20
	configGrantLimit  = 64
	defaultBackupDays = 7
)

type configDigestResult struct {
	Config    map[string]string `json:"config"`
	AlreadyAt bool              `json:"already_at,omitempty"`
}

type changeConfigFile struct {
	grant actioncatalog.ConfigGrant
	dir   *os.File
	file  *os.File
	info  edgeproto.BackupFile
}

func readConfigChange(ctx context.Context, x *ChangeExecutor, action string, params map[string]string) (configDigestResult, string) {
	args := maps.Clone(params)
	args["action"] = action
	response, err := callChangeHelper(ctx, x, changeHelperRequest{Op: "config.digest", Args: args}, nil)
	var result configDigestResult
	if len(response.Result) != 0 {
		if err := json.Unmarshal(response.Result, &result); err != nil {
			return configDigestResult{}, "helper_unavailable"
		}
	}
	if reason := helperReadRefusal(response, err); reason != "" {
		return result, reason
	}
	if result.Config == nil {
		return result, "helper_unavailable"
	}
	return result, ""
}

func runChangeConfig(ctx context.Context, x *ChangeExecutor, action string, params map[string]string, opID string, out io.Writer) (edgeproto.ActionResult, *edgeproto.BackupReceipt, *edgeproto.PackageReceipt) {
	response, err := callChangeHelper(ctx, x, changeHelperRequest{Op: action, OpID: opID, Args: params}, out)
	result := helperActionResult(response, err)
	if result.ExitCode != 0 {
		return result, nil, nil
	}
	var backup edgeproto.BackupReceipt
	if json.Unmarshal(response.Result, &backup) != nil || !actioncatalog.BackupIDPattern.MatchString(backup.ID) {
		result.ExitCode, result.Reason = exitCannotRun, "helper_result_unknown"
		return result, nil, nil
	}
	return result, &backup, nil
}

func configExpectedParams(params, expectations map[string]string) map[string]string {
	if len(expectations) == 0 {
		return params
	}
	args := maps.Clone(params)
	raw, _ := json.Marshal(expectations)
	args["config_expect"] = string(raw)
	return args
}

func changeBackupRetention(raw string) (int, error) {
	if raw == "" || raw == "0" {
		return defaultBackupDays, nil
	}
	days, err := strconv.Atoi(raw)
	if err != nil || days < 1 || days > 365 || strconv.Itoa(days) != raw {
		return 0, errors.New("invalid retention")
	}
	return days, nil
}

func executeConfigChange(ctx context.Context, scope actioncatalog.Scope, action string, params, expected map[string]string, write bool, retention int) changeHelperResponse {
	root := params["root"]
	files := scope.ConfigGrantsUnder(root)
	if len(files) == 0 || len(files) > configGrantLimit {
		return changeHelperDenied("config_not_allowed")
	}
	open := make(map[string]changeConfigFile, len(files))
	defer func() {
		for _, f := range open {
			f.file.Close()
			f.dir.Close()
		}
	}()
	state := configDigestResult{Config: make(map[string]string, len(files))}
	deny := func(reason string) changeHelperResponse {
		r := changeHelperValue(state)
		r.Denied, r.Reason, r.ExitCode = true, reason, changeExitRefused
		return r
	}
	digestOnly := !write && action == actioncatalog.BuiltinConfigBackup && params["check_space"] == "false"
	var base *os.File
	if !digestOnly {
		var err error
		base, err = openBackupDir(scope.BackupDir)
		if err != nil {
			// The root-owned state directory must be set up by the machine owner or installer.
			return deny("backup_unavailable")
		}
		defer base.Close()
	}
	for _, grant := range files {
		if ctx.Err() != nil {
			return deny("timeout")
		}
		f, err := loadChangeConfig(grant)
		if err != nil {
			return deny("config_unsafe")
		}
		open[grant.Path] = f
		state.Config[grant.Path] = f.info.SHA256
	}
	if digestOnly {
		return changeHelperValue(state)
	}
	if reason := checkExpect(edgeproto.ChangeState{Config: state.Config}, edgeproto.ChangeExpect{Config: expected}); reason != "" {
		return deny("precondition:" + reason)
	}
	now := time.Now().UTC()
	var point edgeproto.BackupReceipt
	var output string
	switch action {
	case actioncatalog.BuiltinConfigBackup:
		if write && expected != nil && len(state.Config) != len(expected) {
			return deny("precondition:" + edgeproto.ChangePreconditionBaseline)
		}
		var size int64
		for _, f := range open {
			size += f.info.Size
		}
		used, err := backupBytes(scope.BackupDir, base)
		limit := int64(scope.BackupMaxMB) << 20
		if limit == 0 {
			limit = 512 << 20
		}
		if err != nil || size > limit-used || size > changeDiskFree(scope.BackupDir) {
			return deny("precondition:" + edgeproto.ChangePreconditionSpace)
		}
		if !write {
			return changeHelperValue(state)
		}
		point, err = saveConfigBackup(ctx, scope.BackupDir, root, open, size, retention, now)
		if err != nil {
			return changeHelperResponse{ExitCode: exitCannotRun, Reason: "backup_write_failed"}
		}
		output = point.ID
	case actioncatalog.BuiltinConfigApply:
		grant, _ := scope.ConfigGrantFor(root, params["file"])
		f := open[grant.Path]
		before, err := readChangeConfig(f.file)
		if err != nil || digestChangeBytes(before) != f.info.SHA256 {
			return deny("precondition:" + edgeproto.ChangePreconditionBaseline)
		}
		baseline := params["baseline"]
		if baseline != "" {
			if f.info.SHA256 != baseline {
				return deny("precondition:" + edgeproto.ChangePreconditionBaseline)
			}
			var reason string
			point, reason = checkConfigBackupPoint(scope.BackupDir, params["backup_id"], root, now)
			if reason != "" {
				return deny(reason)
			}
			if !slices.ContainsFunc(point.Files, func(saved edgeproto.BackupFile) bool {
				return saved.Path == f.info.Path && saved.SHA256 == baseline
			}) {
				return deny("backup_mismatch")
			}
		}
		fields, _ := actioncatalog.ParseFields(params["fields"])
		content, reason := applyFields(f.grant.Format, before, fields)
		if reason != "" {
			return deny(reason)
		}
		state.AlreadyAt = bytes.Equal(before, content)
		if !write {
			return changeHelperValue(state)
		}
		if ctx.Err() != nil {
			return deny("timeout")
		}
		if !state.AlreadyAt {
			if err := replaceChangeFile(f.dir, f.file, content, f.info.SHA256, f.info.Mode, f.info.UID, f.info.GID); err != nil {
				return configWriteFailed(err)
			}
		}
		output = strings.Join(slices.Sorted(maps.Keys(fields)), ",")
	case actioncatalog.BuiltinConfigRestore:
		if params["backup_id"] == "" {
			return changeHelperValue(state)
		}
		var reason string
		point, reason = checkConfigBackupPoint(scope.BackupDir, params["backup_id"], root, now)
		if reason != "" {
			return deny(reason)
		}
		dataDir, err := openChangeDir(filepath.Join(scope.BackupDir, point.ID, "files"), false)
		if err != nil {
			return deny("backup_missing")
		}
		defer dataDir.Close()
		contents := make([][]byte, len(point.Files))
		for i, saved := range point.Files {
			h, permitted := state.Config[saved.Path]
			want := expected[saved.Path]
			if len(point.Files) == 1 {
				want = params["expect"]
			}
			if !permitted {
				return deny("config_not_allowed")
			}
			if (write || len(expected) > 0 || len(point.Files) == 1 && params["expect"] != "") && (want == "" || h != want) {
				return deny("precondition:" + edgeproto.ChangePreconditionBaseline)
			}
			f, err := openChangeFile(dataDir, strconv.Itoa(i))
			if err != nil {
				return deny("backup_missing")
			}
			content, err := readChangeConfig(f)
			f.Close()
			if err != nil || digestChangeBytes(content) != saved.SHA256 {
				return deny("backup_mismatch")
			}
			if write {
				contents[i] = content
			}
		}
		if !write {
			return changeHelperValue(state)
		}
		if ctx.Err() != nil {
			return deny("timeout")
		}
		for i, saved := range point.Files {
			f := open[saved.Path]
			if err := replaceChangeFile(f.dir, f.file, contents[i], f.info.SHA256, saved.Mode, saved.UID, saved.GID); err != nil {
				return configWriteFailed(err)
			}
		}
		output = point.ID
	}
	response := changeHelperValue(point)
	response.Output = output
	return response
}

func loadChangeConfig(grant actioncatalog.ConfigGrant) (changeConfigFile, error) {
	var result changeConfigFile
	dir, err := openChangeDir(filepath.Dir(grant.Path), false)
	if err != nil {
		return result, err
	}
	f, err := openChangeFile(dir, filepath.Base(grant.Path))
	if err != nil {
		dir.Close()
		return result, err
	}
	info, statErr := f.Stat()
	uid, gid, ownerErr := changeFileOwner(f)
	content, readErr := readChangeConfig(f)
	if err := errors.Join(statErr, ownerErr, readErr); err != nil {
		f.Close()
		dir.Close()
		return result, err
	}
	mode := uint32(info.Mode().Perm())
	for flag, bit := range map[os.FileMode]uint32{os.ModeSetuid: 04000, os.ModeSetgid: 02000, os.ModeSticky: 01000} {
		if info.Mode()&flag != 0 {
			mode |= bit
		}
	}
	return changeConfigFile{grant: grant, dir: dir, file: f, info: edgeproto.BackupFile{
		Path: grant.Path, SHA256: digestChangeBytes(content), Mode: mode, UID: uid, GID: gid, Size: int64(len(content)),
	}}, nil
}

func readChangeConfig(f *os.File) ([]byte, error) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(f, configFileLimit+1))
	if len(data) > configFileLimit {
		return nil, errors.New("configuration file is too large")
	}
	return data, err
}

func digestChangeBytes(data []byte) string {
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

func changeRandomID(prefix string) (string, error) {
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(random[:]), nil
}

func openBackupDir(path string) (*os.File, error) {
	d, err := openChangeDir(path, false)
	if err != nil {
		return nil, err
	}
	info, statErr := d.Stat()
	uid, _, ownerErr := changeFileOwner(d)
	if err := errors.Join(statErr, ownerErr); err != nil {
		d.Close()
		return nil, err
	}
	if uid != os.Geteuid() || info.Mode().Perm()&0077 != 0 {
		d.Close()
		return nil, errors.New("backup directory must be root-owned and private")
	}
	if err := lockChangeDir(d); err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

func readBackupReceipt(base, id string) (edgeproto.BackupReceipt, error) {
	var point edgeproto.BackupReceipt
	if !actioncatalog.BackupIDPattern.MatchString(id) {
		return point, errors.New("invalid backup id")
	}
	dir, err := openChangeDir(filepath.Join(base, id), false)
	if err != nil {
		return point, err
	}
	defer dir.Close()
	f, err := openChangeFile(dir, "receipt.json")
	if err != nil {
		return point, err
	}
	defer f.Close()
	body, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if err != nil || len(body) > 1<<20 || json.Unmarshal(body, &point) != nil || point.ID != id ||
		point.Root == "" || len(point.Files) == 0 || len(point.Files) > configGrantLimit || point.ExpiresAt.IsZero() {
		return edgeproto.BackupReceipt{}, errors.New("invalid backup receipt")
	}
	paths := make(map[string]bool, len(point.Files))
	var size int64
	for _, saved := range point.Files {
		if paths[saved.Path] || saved.Size < 0 || saved.Size > configFileLimit ||
			saved.Mode > 07777 || saved.UID < 0 || saved.GID < 0 {
			return edgeproto.BackupReceipt{}, errors.New("invalid backup file")
		}
		paths[saved.Path] = true
		size += saved.Size
	}
	if size != point.Bytes {
		return edgeproto.BackupReceipt{}, errors.New("invalid backup size")
	}
	return point, nil
}

func checkConfigBackupPoint(base, id, root string, now time.Time) (edgeproto.BackupReceipt, string) {
	point, err := readBackupReceipt(base, id)
	if err != nil {
		return point, "backup_missing"
	}
	if point.Root != root {
		return point, "backup_mismatch"
	}
	if !point.ExpiresAt.After(now) {
		return point, "backup_expired"
	}
	return point, ""
}

func backupBytes(base string, dir *os.File) (int64, error) {
	points, err := dir.ReadDir(-1)
	if err != nil {
		return 0, err
	}
	var used int64
	for _, point := range points {
		if !point.IsDir() || !actioncatalog.BackupIDPattern.MatchString(point.Name()) {
			continue
		}
		if receipt, err := readBackupReceipt(base, point.Name()); err == nil {
			used += receipt.Bytes
			continue
		}
		// An interrupted backup still occupies space until the hourly sweep.
		files, err := os.ReadDir(filepath.Join(base, point.Name(), "files"))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return 0, err
		}
		for _, entry := range files {
			info, err := entry.Info()
			if err != nil {
				return 0, err
			}
			used += info.Size()
		}
	}
	return used, nil
}

func saveConfigBackup(ctx context.Context, base, root string, files map[string]changeConfigFile, size int64, retention int, now time.Time) (edgeproto.BackupReceipt, error) {
	id, err := changeRandomID("bk-")
	if err != nil {
		return edgeproto.BackupReceipt{}, err
	}
	point := edgeproto.BackupReceipt{ID: id, Root: root, Bytes: size, CreatedAt: now, ExpiresAt: now.AddDate(0, 0, retention)}
	dir := filepath.Join(base, id)
	if err := os.Mkdir(dir, 0700); err != nil {
		return point, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.RemoveAll(dir)
		}
	}()
	payload := filepath.Join(dir, "files")
	if err := os.Mkdir(payload, 0700); err != nil {
		return point, err
	}
	for i, path := range slices.Sorted(maps.Keys(files)) {
		if err := ctx.Err(); err != nil {
			return point, err
		}
		f := files[path]
		content, err := readChangeConfig(f.file)
		if err != nil || digestChangeBytes(content) != f.info.SHA256 {
			return point, errors.New("configuration changed while backing up")
		}
		saved, err := os.OpenFile(filepath.Join(payload, strconv.Itoa(i)), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return point, err
		}
		if _, err := saved.Write(content); err != nil {
			saved.Close()
			return point, err
		}
		if err := errors.Join(saved.Sync(), saved.Close()); err != nil {
			return point, err
		}
		point.Files = append(point.Files, f.info)
	}
	if err := syncChangeDir(payload); err != nil {
		return point, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "receipt.json"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return point, err
	}
	if err := writeChangeJSON(f, point); err != nil {
		return point, err
	}
	if err := errors.Join(syncChangeDir(dir), syncChangeDir(base)); err != nil {
		return point, err
	}
	committed = true
	return point, nil
}

type configLineEdit struct {
	index, start, end int
}

func editConfigLines(format string, content []byte, fields map[string]string) ([]byte, string) {
	lines := strings.SplitAfter(string(content), "\n")
	redis := format == actioncatalog.FormatRedis
	if redis {
		folded := make(map[string]string, len(fields))
		for field, value := range fields {
			key := strings.ToLower(field)
			if _, duplicate := folded[key]; duplicate {
				return nil, "field_multi"
			}
			if strings.TrimSpace(value) == "" {
				return nil, "field_unsupported"
			}
			folded[key] = strings.TrimSpace(value)
		}
		fields = folded
	}
	edits := make(map[string]configLineEdit, len(fields))
	continued := false
	var logical strings.Builder
	for i, line := range lines {
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		trimmed := strings.TrimLeft(line, " \t\f")
		if !redis {
			if !continued && (trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "!")) {
				continue
			}
			skip := continued
			slashes := len(line) - len(strings.TrimRight(line, "\\"))
			continued = slashes%2 != 0
			if skip || continued {
				segment := trimmed
				if continued {
					segment = strings.TrimSuffix(segment, "\\")
				}
				logical.WriteString(segment)
				if !continued {
					key, _ := propertyKey(logical.String())
					if _, set := fields[key]; set {
						return nil, "field_unsupported"
					}
					logical.Reset()
				}
				continue
			}
		} else if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		offset := len(line) - len(trimmed)
		var key string
		var from int
		if redis {
			end := strings.IndexAny(trimmed, " \t")
			if end < 0 {
				end = len(trimmed)
			}
			key = strings.ToLower(trimmed[:end])
			from = offset + end
		} else {
			key, from = propertyKey(trimmed)
			from += offset
		}
		if _, set := fields[key]; !set {
			continue
		}
		if _, seen := edits[key]; redis && seen {
			return nil, "field_multi"
		}
		edits[key] = configLineEdit{i, from, len(line)}
	}
	if continued && len(edits) != len(fields) {
		return nil, "field_unsupported"
	}

	ending := "\n"
	if bytes.Contains(content, []byte("\r\n")) {
		ending = "\r\n"
	}
	var appendLines []string
	for _, key := range slices.Sorted(maps.Keys(fields)) {
		value := fields[key]
		// Java ignores unescaped leading whitespace in a value.
		if !redis {
			trimmed := strings.TrimLeft(value, " ")
			value = strings.Repeat("\\ ", len(value)-len(trimmed)) + trimmed
		}
		edit, found := edits[key]
		if !found {
			separator := "="
			if redis {
				separator = " "
			}
			appendLines = append(appendLines, key+separator+value)
			continue
		}
		line := lines[edit.index]
		rest := line[edit.start:edit.end]
		if redis {
			start := edit.start + len(rest) - len(strings.TrimLeft(rest, " \t"))
			end := start + len(strings.TrimRight(line[start:edit.end], " \t"))
			if start == edit.end {
				value = " " + value
			}
			lines[edit.index] = line[:start] + value + line[end:]
		} else {
			prefix := line[:edit.start]
			// A bare key has the empty value; adding a value needs an explicit separator.
			if edit.start == edit.end && (edit.start == 0 || !strings.ContainsAny(line[edit.start-1:edit.start], "=: \t\f")) {
				prefix += "="
			}
			lines[edit.index] = prefix + value + line[edit.end:]
		}
	}
	result := strings.Join(lines, "")
	for _, line := range appendLines {
		if result != "" && !strings.HasSuffix(result, "\n") {
			result += ending
		}
		result += line + ending
	}
	return []byte(result), ""
}

func propertyKey(line string) (string, int) {
	var key strings.Builder
	i := 0
	for i < len(line) {
		switch c := line[i]; c {
		case '=', ':', ' ', '\t', '\f':
			i += len(line[i:]) - len(strings.TrimLeft(line[i:], " \t\f"))
			if i < len(line) && (line[i] == '=' || line[i] == ':') {
				i++
			}
			i += len(line[i:]) - len(strings.TrimLeft(line[i:], " \t\f"))
			return key.String(), i
		case '\\':
			i++
			if i == len(line) {
				return key.String(), i
			}
			switch line[i] {
			case 't':
				key.WriteByte('\t')
			case 'n':
				key.WriteByte('\n')
			case 'r':
				key.WriteByte('\r')
			case 'f':
				key.WriteByte('\f')
			case 'u':
				if i+4 < len(line) {
					if value, err := strconv.ParseUint(line[i+1:i+5], 16, 16); err == nil {
						key.WriteRune(rune(value))
						i += 4
						break
					}
				}
				key.WriteByte(line[i])
			default:
				key.WriteByte(line[i])
			}
		default:
			key.WriteByte(c)
		}
		i++
	}
	return key.String(), i
}

func editNginxFields(content []byte, fields map[string]string) ([]byte, string) {
	type span struct {
		start, end int
		value      string
	}
	edits := make(map[string]span, len(fields))
	begin, tokenEnd, lineStart := -1, -1, 0
	depth := 0
	var quote byte
	escaped, comment, multiline := false, false, false
	write := func(i int, c byte) string {
		if begin < 0 {
			return ""
		}
		nameEnd := tokenEnd
		if nameEnd < begin {
			nameEnd = i
		}
		name := string(content[begin:nameEnd])
		value, wanted := fields[name]
		if !wanted {
			return ""
		}
		if c != ';' || depth != 0 || multiline || begin < lineStart ||
			len(bytes.TrimSpace(content[lineStart:begin])) != 0 || strings.TrimSpace(value) == "" || nameEnd == i {
			return "field_unsupported"
		}
		next := bytes.TrimLeft(content[i+1:], " \t\r")
		if len(next) != 0 && next[0] != '\n' && next[0] != '#' {
			return "field_unsupported"
		}
		if _, found := edits[name]; found {
			return "field_multi"
		}
		original := content[nameEnd:i]
		start := i - len(bytes.TrimLeft(original, " \t"))
		end := start + len(bytes.TrimRight(content[start:i], " \t"))
		edits[name] = span{start, end, strings.TrimSpace(value)}
		return ""
	}
	for i, c := range content {
		if c == '\n' {
			lineStart = i + 1
			comment = false
			multiline = begin >= 0
		}
		if comment {
			continue
		}
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' {
			escaped = true
			continue
		}
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '#':
			comment = true
		case '"', '\'':
			quote = c
		case ' ', '\t', '\r', '\n':
			if begin >= 0 && tokenEnd < 0 {
				tokenEnd = i
			}
		case '{', '}', ';':
			if reason := write(i, c); reason != "" {
				return nil, reason
			}
			begin, tokenEnd, multiline = -1, -1, false
			if c == '{' {
				depth++
			} else if c == '}' {
				depth--
				if depth < 0 {
					return nil, "field_unsupported"
				}
			}
		default:
			if begin < 0 {
				begin = i
			}
		}
	}
	if depth != 0 || quote != 0 || escaped || begin >= 0 {
		return nil, "field_unsupported"
	}
	if len(edits) != len(fields) {
		return nil, "field_absent"
	}
	ordered := slices.Collect(maps.Values(edits))
	slices.SortFunc(ordered, func(a, b span) int { return a.start - b.start })
	var result bytes.Buffer
	tail := 0
	for _, edit := range ordered {
		result.Write(content[tail:edit.start])
		result.WriteString(edit.value)
		tail = edit.end
	}
	result.Write(content[tail:])
	return result.Bytes(), ""
}

// configWriteFailed reports a write that failed after every check passed; the output says which call
// failed, so the operator does not have to trace the helper to find out.
func configWriteFailed(err error) changeHelperResponse {
	return changeHelperResponse{ExitCode: exitCannotRun, Reason: "config_write_failed", Output: err.Error()}
}
