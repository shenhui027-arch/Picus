package edge

import (
	"context"
	"io"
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
	// TODO(codex): Config = sha256 of every granted file under params["root"] (ConfigGrantsUnder),
	// read through the change helper (files may be root-only readable): op "config.digest".
	// config.apply: AlreadyAt when every field already has the value (parse with the editor, no write).
	// config.restore: params backup_id present -> load its receipt (backup_missing / backup_expired).
	return edgeproto.ChangeActionFinding{Reason: "TODO(codex)"}
}

func checkConfigBackup(ctx context.Context, x *ChangeExecutor, params map[string]string, expect edgeproto.ChangeExpect) (edgeproto.ChangeState, string) {
	// TODO(codex): before.Config = digests; checkExpect; room for the files in BackupMaxMB and on
	// the file system -> precondition:backup_space.
	return edgeproto.ChangeState{}, "TODO(codex)"
}

func runConfigBackup(ctx context.Context, x *ChangeExecutor, params map[string]string, opID string, retentionDays int, out io.Writer) (edgeproto.ActionResult, *edgeproto.BackupReceipt, *edgeproto.PackageReceipt) {
	// TODO(codex): helper op config.backup {root, retention_days}; the receipt it returns is the
	// BackupReceipt (one restore point per call, all granted files under root).
	return edgeproto.ActionResult{ExitCode: exitCannotRun, Reason: "TODO(codex)"}, nil, nil
}

func checkConfigApply(ctx context.Context, x *ChangeExecutor, params map[string]string, expect edgeproto.ChangeExpect) (edgeproto.ChangeState, string) {
	// TODO(codex): before.Config; checkExpect; the file's digest must equal params["baseline"]
	// (precondition:config_baseline); the backup params["backup_id"] must exist, be unexpired
	// (backup_missing / backup_expired) and hold this file with sha256 == baseline (backup_mismatch);
	// applyFields on the current content must succeed (field_absent / field_multi / field_unsupported).
	return edgeproto.ChangeState{}, "TODO(codex)"
}

func runConfigApply(ctx context.Context, x *ChangeExecutor, params map[string]string, opID string, _ int, out io.Writer) (edgeproto.ActionResult, *edgeproto.BackupReceipt, *edgeproto.PackageReceipt) {
	// TODO(codex): helper op config.apply {root, file, fields, baseline, backup_id}: the helper
	// re-checks grant, fields, baseline and backup, applies with applyFields, writes atomically. Output
	// lists the changed field names (never values). Validation of the result (nginx -t) is a verify
	// probe of the run, not part of the action.
	return edgeproto.ActionResult{ExitCode: exitCannotRun, Reason: "TODO(codex)"}, nil, nil
}

func checkConfigRestore(ctx context.Context, x *ChangeExecutor, params map[string]string, expect edgeproto.ChangeExpect) (edgeproto.ChangeState, string) {
	// TODO(codex): the backup params["backup_id"] exists, unexpired, under params["root"]; for each
	// of its files the current digest must equal params["expect"] when the backup holds one file, or
	// expect.Config[path] for each file (precondition:config_baseline: an external change since the
	// apply - the platform turns it into manual handling). "Only the specified point": nothing but
	// the files of that one backup id is written.
	return edgeproto.ChangeState{}, "TODO(codex)"
}

func runConfigRestore(ctx context.Context, x *ChangeExecutor, params map[string]string, opID string, _ int, out io.Writer) (edgeproto.ActionResult, *edgeproto.BackupReceipt, *edgeproto.PackageReceipt) {
	// TODO(codex): helper op config.restore {root, backup_id, expect}; atomic write per file, mode and
	// owner from the receipt. The restore point is kept (its own expiry still applies).
	return edgeproto.ActionResult{ExitCode: exitCannotRun, Reason: "TODO(codex)"}, nil, nil
}

func afterConfig(ctx context.Context, x *ChangeExecutor, params map[string]string) edgeproto.ChangeState {
	// TODO(codex): Config digests of the granted files under root, At = now.
	return edgeproto.ChangeState{}
}

// applyFields returns content with the fields set by the format's editor (comment above), or a
// refusal code.
func applyFields(format string, content []byte, fields map[string]string) ([]byte, string) {
	// TODO(codex): FormatProperties / FormatRedis / FormatNginx editors; unknown format -> "field_unsupported".
	return nil, "field_unsupported"
}

// sweepBackups deletes the restore points in dir whose receipt expired before now, and any
// directory without a readable receipt older than one day. It returns how many were deleted.
func sweepBackups(dir string, now time.Time) (int, error) {
	// TODO(codex): runs in the change helper (op config.sweep) since the points are root-owned.
	return 0, nil
}

var _ = actioncatalog.FormatNginx
