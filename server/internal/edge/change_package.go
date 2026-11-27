package edge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"picus/internal/actioncatalog"
	"picus/internal/edgeproto"
)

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
//	apt:  apt-get -y --no-download --no-install-recommends -o Debug::NoLocking=0 install --allow-downgrades ./<file>
//	      (cwd = PackageDir) dry run: apt-get -s ...; parse "Inst"/"Remv" lines
//
// RPM managers enforce localpkg_gpgcheck. Local DEBs must pass debsig-verify with the host's
// installed policy and keyrings; apt's repository signature checks do not cover a local file.
//
// Each argv is fixed except the file name, which is a base name found by listing PackageDir; the
// file is opened with O_NOFOLLOW, must be a regular file owned by root and not group/world
// writable, and its sha256 must equal params["artifact"]. Metadata: rpm -qp --qf
// '%{NAME} %{EPOCH}:%{VERSION}-%{RELEASE}' <file> / dpkg-deb -f <file> Package Version must match
// package / to_version (see edgeproto.VersionMatches). Scriptlets: rpm -qp --scripts / dpkg-deb -I (preinst, postinst, prerm,
// postrm) - reported, not refused (the approver saw them in the precheck).
//
// The package manager runs in the change helper (root). Timeout: the action's (10 minutes).

// detectPackageManager returns "dnf", "yum", "apt" or "" (none in actionPath).
var detectPackageManager = sync.OnceValue(func() string {
	for _, name := range []string{"dnf", "yum"} {
		if _, err := lookProgram(name); err == nil {
			if _, err := lookProgram("rpm"); err == nil {
				return name
			}
		}
	}
	if _, err := lookProgram("apt-get"); err == nil {
		if _, err := lookProgram("dpkg-query"); err == nil {
			return "apt"
		}
	}
	return ""
})

// packageVersion is the installed version of name: "" when not installed. RPM versions are
// "EPOCH:VERSION-RELEASE" with EPOCH "0" written when absent; DEB versions as dpkg-query prints them.
func packageVersion(ctx context.Context, name string) (string, error) {
	return readPackageVersion(ctx, detectPackageManager(), name, runPackageProgram)
}

// findArtifact lists Scope.PackageDir for the file whose sha256 is digest and whose metadata is
// name/version; it returns the receipt (without Transaction) or a refusal: artifact_missing,
// artifact_mismatch (a file with that digest but other metadata), artifact_unsafe (owner/mode/link).
func (x *ChangeExecutor) findArtifact(ctx context.Context, name, version, digest string) (edgeproto.PackageReceipt, string) {
	ops := x.packageOperations()
	dir, err := openChangeDir(x.Scope.PackageDir, ops.trustedDir)
	if err != nil {
		return edgeproto.PackageReceipt{}, "artifact_unsafe"
	}
	defer dir.Close()
	names, err := dir.Readdirnames(257)
	if err != nil && !errors.Is(err, io.EOF) || len(names) > 256 {
		return edgeproto.PackageReceipt{}, "artifact_unsafe"
	}
	extension := ".rpm"
	if ops.manager == "apt" {
		extension = ".deb"
	}
	var found edgeproto.PackageReceipt
	unsafe, untrusted := false, false
	slices.Sort(names)
	for _, file := range names {
		if !strings.HasSuffix(file, extension) {
			continue
		}
		if !packageFileName.MatchString(file) {
			unsafe = true
			continue
		}
		if ctx.Err() != nil {
			return edgeproto.PackageReceipt{}, "timeout"
		}
		f, err := openChangeFile(dir, file)
		if err != nil {
			unsafe = true
			continue
		}
		uid, _, statErr := changeFileOwner(f)
		info, infoErr := f.Stat()
		if statErr != nil || infoErr != nil || ops.trustedDir && uid != 0 || info.Mode().Perm()&0022 != 0 {
			f.Close()
			unsafe = true
			continue
		}
		hash := sha256.New()
		_, err = io.Copy(hash, changeContextReader{ctx: ctx, r: f})
		f.Close()
		if err != nil {
			return edgeproto.PackageReceipt{}, "artifact_unsafe"
		}
		sha := hex.EncodeToString(hash.Sum(nil))
		if digest != "" && sha != digest {
			continue
		}
		fullPath := filepath.Join(x.Scope.PackageDir, file)
		if ops.manager == "apt" && !debianPackageSigned(ctx, ops, fullPath) {
			untrusted = true
			if digest != "" {
				return edgeproto.PackageReceipt{}, "artifact_untrusted"
			}
			continue
		}
		actualName, actualVersion, scripts, ok := packageMetadata(ctx, ops, fullPath)
		if !ok || actualName != name || !edgeproto.VersionMatches(actualVersion, version) {
			if digest != "" {
				return edgeproto.PackageReceipt{}, "artifact_mismatch"
			}
			continue
		}
		if found.File != "" {
			return edgeproto.PackageReceipt{}, "artifact_ambiguous"
		}
		found = edgeproto.PackageReceipt{Manager: ops.manager, File: file, SHA256: sha, Name: name, Version: actualVersion, Scriptlets: scripts}
		if digest != "" {
			return found, ""
		}
	}
	if found.File != "" {
		return found, ""
	}
	if unsafe {
		return edgeproto.PackageReceipt{}, "artifact_unsafe"
	}
	if untrusted {
		return edgeproto.PackageReceipt{}, "artifact_untrusted"
	}
	return edgeproto.PackageReceipt{}, "artifact_missing"
}

// previewTransaction runs the manager's dry run of installing the receipt's file and fills
// Transaction; refusal transaction_scope when it would touch anything but the one package.
func (x *ChangeExecutor) previewTransaction(ctx context.Context, r *edgeproto.PackageReceipt) string {
	_, refusal := x.choosePackageTransaction(ctx, r)
	return refusal
}

func precheckPackage(ctx context.Context, x *ChangeExecutor, params map[string]string) edgeproto.ChangeActionFinding {
	f, refusal := x.packagePreview(ctx, params)
	f.Reason, f.OK = refusal, refusal == ""
	return f
}

func checkPackage(ctx context.Context, x *ChangeExecutor, params map[string]string, expect edgeproto.ChangeExpect) (edgeproto.ChangeState, string) {
	if expect.FromVersion != params["from_version"] || expect.Package != "" && expect.Package != params["package"] {
		return afterPackage(ctx, x, params), "precondition:" + edgeproto.ChangePreconditionVersion
	}
	f, refusal := x.packagePreview(ctx, params)
	before := edgeproto.ChangeState{At: x.clock(), InstalledVersion: f.InstalledVersion}
	if refusal != "" {
		return before, refusal
	}
	if f.AlreadyAt {
		// The source in the request is still bound to the approved source. A host already
		// at its target cannot start a transaction, even if another operator got there first.
		expect.FromVersion = ""
	}
	if reason := checkExpect(before, expect); reason != "" {
		return before, "precondition:" + reason
	}
	return before, ""
}

func runPackage(ctx context.Context, x *ChangeExecutor, params map[string]string, opID string, _ int, out io.Writer) (edgeproto.ActionResult, *edgeproto.BackupReceipt, *edgeproto.PackageReceipt) {
	response, err := callChangeHelper(ctx, x, changeHelperRequest{Op: actioncatalog.BuiltinPackageSwitch, OpID: opID, Args: params}, out)
	result := helperActionResult(response, err)
	var pkg edgeproto.PackageReceipt
	if len(response.Result) != 0 {
		if json.Unmarshal(response.Result, &pkg) != nil {
			result.ExitCode, result.Reason = exitCannotRun, "helper_result_unknown"
			return result, nil, nil
		}
		return result, nil, &pkg
	}
	if result.ExitCode == 0 {
		result.ExitCode, result.Reason = exitCannotRun, "helper_result_unknown"
	}
	return result, nil, nil
}

func afterPackage(ctx context.Context, x *ChangeExecutor, params map[string]string) edgeproto.ChangeState {
	installed, _ := x.readPackageVersion(ctx, params["package"])
	return edgeproto.ChangeState{At: x.clock(), InstalledVersion: installed}
}

type packageOps struct {
	manager    string
	trustedDir bool
	run        func(context.Context, string, []string, *cappedBuffer) (int, bool)
	busy       func(string) bool
}

func (x *ChangeExecutor) packageOperations() packageOps {
	if x.packageTest != nil {
		return *x.packageTest
	}
	return packageOps{manager: detectPackageManager(), trustedDir: true, run: runPackageProgram, busy: packageManagerBusy}
}

func (x *ChangeExecutor) readPackageVersion(ctx context.Context, name string) (string, error) {
	if x.packageTest == nil {
		return packageVersion(ctx, name)
	}
	return readPackageVersion(ctx, x.packageTest.manager, name, x.packageTest.run)
}

func readPackageVersion(ctx context.Context, manager, name string, run func(context.Context, string, []string, *cappedBuffer) (int, bool)) (string, error) {
	if manager == "" {
		return "", errors.New("unsupported_platform")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out := &cappedBuffer{limit: 4 << 10}
	argv := []string{"rpm", "-q", "--qf", "%{EPOCH}:%{VERSION}-%{RELEASE}\n", "--", name}
	if manager == "apt" {
		argv = []string{"dpkg-query", "-W", "-f=${db:Status-Abbrev} ${Version}", "--", name}
	}
	code, _ := run(ctx, "/", argv, out)
	raw, truncated := out.result()
	if truncated {
		return "", errors.New("package version output is too large")
	}
	if code != 0 {
		if code == 1 && (strings.Contains(raw, "is not installed") || strings.Contains(raw, "no packages found matching")) {
			return "", nil
		}
		return "", errors.New("cannot read package version")
	}
	if manager == "apt" {
		fields := strings.Fields(raw)
		if len(fields) == 2 && fields[0] == "ii" {
			return fields[1], nil
		}
		return "", nil
	}
	version := strings.TrimSpace(strings.Replace(raw, "(none):", "0:", 1))
	if strings.ContainsAny(version, "\n\r\t ") {
		return "", errors.New("ambiguous installed version")
	}
	return version, nil
}

func (x *ChangeExecutor) packagePreview(ctx context.Context, params map[string]string) (edgeproto.ChangeActionFinding, string) {
	if x.packageTest != nil {
		r := x.executePackage(ctx, params, false)
		var f edgeproto.ChangeActionFinding
		_ = json.Unmarshal(r.Result, &f)
		return f, r.Reason
	}
	response, err := callChangeHelper(ctx, x, changeHelperRequest{Op: "package.preview", Args: params}, nil)
	var f edgeproto.ChangeActionFinding
	if len(response.Result) != 0 {
		if json.Unmarshal(response.Result, &f) != nil {
			return f, "helper_unavailable"
		}
	}
	if reason := helperReadRefusal(response, err); reason != "" {
		return f, reason
	}
	if !f.AlreadyAt && f.Artifact == nil {
		return f, "helper_unavailable"
	}
	return f, ""
}

func executePackageChange(ctx context.Context, scope actioncatalog.Scope, params map[string]string, write bool) changeHelperResponse {
	if write {
		dir, err := openChangeDir(scope.PackageDir, true)
		if err != nil {
			return changeHelperDenied("artifact_unsafe")
		}
		defer dir.Close()
		if err := lockChangeDir(dir); err != nil {
			return changeHelperDenied("precondition:" + edgeproto.ChangePreconditionRunning)
		}
	}
	x := &ChangeExecutor{Executor: &Executor{Scope: scope}}
	return x.executePackage(ctx, params, write)
}

func (x *ChangeExecutor) executePackage(ctx context.Context, params map[string]string, write bool) changeHelperResponse {
	ops := x.packageOperations()
	finding := edgeproto.ChangeActionFinding{}
	deny := func(reason string) changeHelperResponse {
		r := changeHelperValue(finding)
		r.Denied, r.Reason, r.ExitCode = true, reason, changeExitRefused
		return r
	}
	if ops.manager == "" {
		return deny("unsupported_platform")
	}
	version, err := x.readPackageVersion(ctx, params["package"])
	finding.InstalledVersion = version
	if err != nil {
		return deny("precondition:" + edgeproto.ChangePreconditionVersion)
	}
	if edgeproto.VersionMatches(version, params["to_version"]) {
		if write {
			return deny("precondition:" + edgeproto.ChangePreconditionVersion)
		}
		finding.AlreadyAt = true
		return changeHelperValue(finding)
	}
	if !edgeproto.VersionMatches(version, params["from_version"]) {
		return deny("precondition:" + edgeproto.ChangePreconditionVersion)
	}
	if ops.busy(ops.manager) {
		return deny("precondition:" + edgeproto.ChangePreconditionRunning)
	}
	artifact, reason := x.findArtifact(ctx, params["package"], params["to_version"], params["artifact"])
	if reason != "" {
		return deny(reason)
	}
	if !write {
		if reason := x.previewTransaction(ctx, &artifact); reason != "" {
			return deny(reason)
		}
		finding.Artifact = &artifact
		return changeHelperValue(finding)
	}
	verb, reason := x.choosePackageTransaction(ctx, &artifact)
	if reason != "" {
		return deny(reason)
	}
	// Re-read both the source version and the trusted file after the dry run. The package
	// manager itself takes its native transaction lock when it opens the real transaction.
	version, err = x.readPackageVersion(ctx, params["package"])
	if err != nil || !edgeproto.VersionMatches(version, params["from_version"]) {
		return deny("precondition:" + edgeproto.ChangePreconditionVersion)
	}
	if ops.busy(ops.manager) {
		return deny("precondition:" + edgeproto.ChangePreconditionRunning)
	}
	verified, reason := x.findArtifact(ctx, artifact.Name, artifact.Version, artifact.SHA256)
	if reason != "" || verified.File != artifact.File || verified.Version != artifact.Version {
		if reason == "" {
			reason = "artifact_mismatch"
		}
		return deny(reason)
	}
	if ctx.Err() != nil {
		return deny("timeout")
	}
	out := newChangeOutput()
	argv := packageArgv(ops.manager, verb, x.Scope.PackageDir, artifact.File, false)
	code, timedOut := ops.run(ctx, x.Scope.PackageDir, argv, out)
	response := changeHelperValue(artifact)
	response.ExitCode, response.TimedOut = code, timedOut
	response.Output, response.Truncated = out.result()
	return response
}

func (x *ChangeExecutor) choosePackageTransaction(ctx context.Context, r *edgeproto.PackageReceipt) (string, string) {
	ops := x.packageOperations()
	for _, verb := range []string{"install", "downgrade"} {
		out := newChangeOutput()
		code, timedOut := ops.run(ctx, x.Scope.PackageDir, packageArgv(r.Manager, verb, x.Scope.PackageDir, r.File, true), out)
		summary, truncated := out.result()
		if timedOut || ctx.Err() != nil {
			return "", "timeout"
		}
		if !truncated && transactionIsSinglePackage(r.Manager, summary, r.Name, code) {
			r.Transaction = []string{r.Name}
			return verb, ""
		}
		lower := strings.ToLower(summary)
		newer := strings.Contains(lower, "newer version") || strings.Contains(lower, "does not update installed package") ||
			strings.Contains(lower, "already installed and latest version") || strings.Contains(lower, "higher version")
		if r.Manager == "apt" || truncated || !newer {
			break
		}
	}
	return "", "transaction_scope"
}

var packageFileName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.+_~%-]{0,254}$`)

func packageArgv(manager, verb, dir, file string, preview bool) []string {
	if manager == "apt" {
		args := []string{"apt-get", "-y", "--no-download", "--no-install-recommends", "-o", "Debug::NoLocking=0"}
		if preview {
			args = append(args, "-s")
		}
		return append(args, "install", "--allow-downgrades", "./"+file)
	}
	confirm := "-y"
	if preview {
		confirm = "--assumeno"
	}
	args := []string{manager, confirm, "--disablerepo=*", "--setopt=localpkg_gpgcheck=1"}
	if manager == "dnf" {
		args = append(args, "--setopt=install_weak_deps=False")
	} else if verb == "install" {
		verb = "localinstall"
	}
	return append(args, verb, filepath.Join(dir, file))
}

func transactionIsSinglePackage(manager, output, name string, code int) bool {
	seen, inTable, summary := 0, false, false
	for line := range strings.SplitSeq(output, "\n") {
		line = strings.TrimSpace(line)
		words := strings.Fields(line)
		if len(words) == 0 {
			continue
		}
		if manager == "apt" {
			switch words[0] {
			case "Remv", "Purg":
				return false
			case "Inst", "Conf":
				if len(words) < 2 {
					return false
				}
				pkg, _, _ := strings.Cut(words[1], ":")
				if pkg != name {
					return false
				}
				if words[0] == "Inst" {
					seen++
				}
			}
			continue
		}
		if line == "Transaction Summary" {
			summary = true
			inTable = false
			continue
		}
		if strings.HasSuffix(line, ":") {
			lower := strings.ToLower(line)
			switch {
			case strings.HasPrefix(lower, "removing"), strings.HasPrefix(lower, "replacing"), strings.HasPrefix(lower, "obsoleting"), strings.Contains(lower, "dependencies"), strings.Contains(lower, "weak"):
				if !summary {
					return false
				}
			case strings.HasPrefix(lower, "installing"), strings.HasPrefix(lower, "upgrading"), strings.HasPrefix(lower, "updating"), strings.HasPrefix(lower, "downgrading"), strings.HasPrefix(lower, "reinstalling"):
				inTable = !summary
				continue
			}
		}
		if !inTable || strings.Trim(line, "= -") == "" {
			continue
		}
		if len(words) < 2 || words[0] != name {
			return false
		}
		seen++
	}
	if manager == "apt" {
		return code == 0 && seen == 1
	}
	lower := strings.ToLower(output)
	return summary && seen == 1 && (code == 0 || code == 1 && (strings.Contains(lower, "abort") || strings.Contains(lower, "exiting on user command")))
}

func packageMetadata(ctx context.Context, ops packageOps, path string) (name, version string, scripts []string, ok bool) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	argv := []string{"rpm", "-qp", "--qf", "%{NAME} %{EPOCH}:%{VERSION}-%{RELEASE}\n", "--", path}
	scriptArgv := []string{"rpm", "-qp", "--scripts", "--", path}
	if ops.manager == "apt" {
		argv = []string{"dpkg-deb", "-f", path, "Package", "Version"}
		scriptArgv = []string{"dpkg-deb", "-I", path}
	}
	metadata := &cappedBuffer{limit: 4 << 10}
	if code, _ := ops.run(ctx, "/", argv, metadata); code != 0 {
		return "", "", nil, false
	}
	raw, truncated := metadata.result()
	if truncated {
		return "", "", nil, false
	}
	if ops.manager == "apt" {
		for line := range strings.SplitSeq(raw, "\n") {
			key, value, _ := strings.Cut(line, ":")
			switch key {
			case "Package":
				name = strings.TrimSpace(value)
			case "Version":
				version = strings.TrimSpace(value)
			}
		}
	} else if fields := strings.Fields(raw); len(fields) == 2 {
		name, version = fields[0], strings.Replace(fields[1], "(none):", "0:", 1)
	}
	if name == "" || version == "" {
		return "", "", nil, false
	}
	out := newChangeOutput()
	if code, _ := ops.run(ctx, "/", scriptArgv, out); code != 0 {
		return "", "", nil, false
	}
	raw, truncated = out.result()
	if truncated {
		return "", "", nil, false
	}
	if ops.manager == "apt" {
		for _, stage := range []string{"preinst", "postinst", "prerm", "postrm", "config", "triggers"} {
			for line := range strings.SplitSeq(raw, "\n") {
				fields := strings.Fields(line)
				if len(fields) >= 5 && fields[1] == "bytes," && fields[3] == "lines" && slices.Contains(fields[4:], stage) {
					scripts = append(scripts, stage)
					break
				}
			}
		}
	} else {
		for line := range strings.SplitSeq(raw, "\n") {
			label, _, _ := strings.Cut(line, " scriptlet (")
			switch label {
			case "preinstall", "postinstall", "preuninstall", "postuninstall", "pretrans", "posttrans", "verify":
				scripts = append(scripts, label)
			}
		}
	}
	return name, version, scripts, true
}

func debianPackageSigned(ctx context.Context, ops packageOps, path string) bool {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	code, _ := ops.run(ctx, "/", []string{"debsig-verify", path}, &cappedBuffer{limit: 4096})
	return code == 0
}

func runPackageProgram(ctx context.Context, dir string, argv []string, out *cappedBuffer) (int, bool) {
	if dir == "/" {
		return runOne(ctx, argv, out)
	}
	program, err := lookProgram(argv[0])
	if err != nil {
		fmt.Fprintf(out, "program not found: %s\n", argv[0])
		return exitNotFound, false
	}
	cmd := exec.CommandContext(ctx, program, argv[1:]...)
	cmd.Args[0] = argv[0]
	cmd.Dir, cmd.Env = dir, []string{"PATH=" + actionPath, "LANG=C", "DEBIAN_FRONTEND=noninteractive"}
	cmd.Stdout, cmd.Stderr, cmd.WaitDelay = out, out, actionWaitDelay
	killGroupOnCancel(cmd)
	err = cmd.Run()
	if ctx.Err() != nil {
		return -1, errors.Is(ctx.Err(), context.DeadlineExceeded)
	}
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		return 0, false
	case errors.As(err, &exitErr):
		return exitErr.ExitCode(), false
	default:
		fmt.Fprintf(out, "cannot run %s: %v\n", argv[0], err)
		return exitCannotRun, false
	}
}

type changeContextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r changeContextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}
