package edge

import (
	"context"
	"io"

	"picus/internal/actioncatalog"
	"picus/internal/edgeproto"
)

var _ = actioncatalog.BuiltinPackageSwitch

// package.switch_version: switch one system package between two versions using only a file the
// machine's owner pre-placed in Scope.PackageDir (design §5 "预置包校验"). Never a repository URL,
// never a path or option from the platform. GPG checking stays on; the transaction must touch
// exactly that one package (dry run first), else transaction_scope.
//
// Managers, detected once (detectPackageManager), in this order: dnf, yum (RPM), apt-get (DEB).
//
//	dnf:  dnf -y --disablerepo='*' --setopt=install_weak_deps=False {install|downgrade} <file>
//	      dry run: same with --assumeno; parse "Installing/Upgrading/Downgrading" lines
//	yum:  yum -y --disablerepo='*' {localinstall|downgrade} <file>      dry run: --assumeno
//	apt:  apt-get -y --no-install-recommends -o Debug::NoLocking=0 install --allow-downgrades ./<file>
//	      (cwd = PackageDir) dry run: apt-get -s ...; parse "Inst"/"Remv" lines
//
// Each argv is fixed except the file name, which is a base name found by listing PackageDir; the
// file is opened with O_NOFOLLOW, must be a regular file owned by root and not group/world
// writable, and its sha256 must equal params["artifact"]. Metadata: rpm -qp --qf
// '%{NAME} %{EPOCH}:%{VERSION}-%{RELEASE}' <file> / dpkg-deb -f <file> Package Version must equal
// package / to_version. Scriptlets: rpm -qp --scripts / dpkg-deb -I (preinst, postinst, prerm,
// postrm) - reported, not refused (the approver saw them in the precheck).
//
// The package manager runs in the change helper (root). Timeout: the action's (10 minutes).

// detectPackageManager returns "dnf", "yum", "apt" or "" (none in actionPath).
func detectPackageManager() string {
	// TODO(codex): lookProgram("dnf"), then "yum", then "apt-get" (+ dpkg-query present). Cache with sync.OnceValue.
	return ""
}

// packageVersion is the installed version of name: "" when not installed. RPM versions are
// "EPOCH:VERSION-RELEASE" with EPOCH "0" written when absent (so they compare as strings with the
// plan's to_version written the same way); DEB versions as dpkg-query prints them.
func packageVersion(ctx context.Context, name string) (string, error) {
	// TODO(codex): rpm -q --qf '%{EPOCH}:%{VERSION}-%{RELEASE}' -- name ("(none)" epoch -> "0"),
	// "is not installed" -> ""; dpkg-query -W -f='${db:Status-Abbrev} ${Version}' -- name, "ii " only.
	// Run through runOne with a 10s timeout.
	return "", nil
}

// findArtifact lists Scope.PackageDir for the file whose sha256 is digest and whose metadata is
// name/version; it returns the receipt (without Transaction) or a refusal: artifact_missing,
// artifact_mismatch (a file with that digest but other metadata), artifact_unsafe (owner/mode/link).
func (x *ChangeExecutor) findArtifact(ctx context.Context, name, version, digest string) (edgeproto.PackageReceipt, string) {
	// TODO(codex): at most 256 directory entries, regular files only (Lstat), sha256 by streaming,
	// stop at the first digest match. With digest "" (precheck), pick the single file whose
	// metadata matches name/version (two such files -> artifact_ambiguous) and report its digest.
	return edgeproto.PackageReceipt{}, "artifact_missing"
}

// previewTransaction runs the manager's dry run of installing the receipt's file and fills
// Transaction; refusal transaction_scope when it would touch anything but the one package.
func (x *ChangeExecutor) previewTransaction(ctx context.Context, r *edgeproto.PackageReceipt) string {
	// TODO(codex): via the change helper (the dry run needs root for the rpm db lock on some systems).
	return "transaction_scope"
}

func precheckPackage(ctx context.Context, x *ChangeExecutor, params map[string]string) edgeproto.ChangeActionFinding {
	// TODO(codex): InstalledVersion = packageVersion(package). AlreadyAt when it equals to_version.
	// Otherwise refusal precondition:source_version when it is not from_version; findArtifact(package,
	// to_version, "") then previewTransaction; Artifact = the receipt (digest is what the run binds
	// as the runtime param "artifact").
	return edgeproto.ChangeActionFinding{Reason: "TODO(codex)"}
}

func checkPackage(ctx context.Context, x *ChangeExecutor, params map[string]string, expect edgeproto.ChangeExpect) (edgeproto.ChangeState, string) {
	// TODO(codex): before.InstalledVersion = packageVersion; checkExpect (expect.FromVersion must
	// equal params["from_version"], else precondition:source_version); no package manager or
	// another one running (lock files /var/lib/rpm/.rpm.lock, /var/lib/dpkg/lock-frontend held) ->
	// precondition:process_running; findArtifact(package, to_version, params["artifact"]) refusal;
	// previewTransaction refusal.
	return edgeproto.ChangeState{}, "TODO(codex)"
}

func runPackage(ctx context.Context, x *ChangeExecutor, params map[string]string, opID string, _ int, out io.Writer) (edgeproto.ActionResult, *edgeproto.BackupReceipt, *edgeproto.PackageReceipt) {
	// TODO(codex): callChangeHelper(ctx, x, changeHelperRequest{Op: actioncatalog.BuiltinPackageSwitch,
	// OpID: opID, Args: params}, out). The helper re-checks its own allowlist, the file's digest and
	// metadata and the installed version, then runs the fixed argv. RPM direction (install vs
	// downgrade): previewTransaction tries the "install" dry run first and the "downgrade" one when
	// the manager answers that a newer version is installed; the verb the preview chose is the one
	// run (kept in the receipt's Transaction). apt-get handles both with --allow-downgrades.
	// Return the receipt with Transaction and Scriptlets filled.
	return edgeproto.ActionResult{ExitCode: exitCannotRun, Reason: "TODO(codex)"}, nil, nil
}

func afterPackage(ctx context.Context, x *ChangeExecutor, params map[string]string) edgeproto.ChangeState {
	// TODO(codex): InstalledVersion = packageVersion(package), At = now.
	return edgeproto.ChangeState{}
}
