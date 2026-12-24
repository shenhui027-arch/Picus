// Command picus-edge is the agent on a managed machine. It dials out to the platform; it listens on nothing.
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"picus/internal/actioncatalog"
	"picus/internal/edge"
	"picus/internal/edgeproto"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

const (
	exitFailure = 1
	exitUsage   = 2
	exitRevoked = 3 // the systemd unit sets RestartPreventExitStatus=3
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == edge.RootShellCommand {
		if len(os.Args) != 2 {
			fmt.Fprintln(os.Stderr, "root-shell 不接受参数")
			os.Exit(exitUsage)
		}
		os.Exit(edge.RunRootShell(os.Stdin))
	}
	// The file helper of a terminal window (started by the Edge itself, as the terminal user): it
	// reads its one request from stdin and must not parse flags or read the environment.
	if len(os.Args) > 1 && os.Args[1] == edge.FileHelperCommand {
		os.Exit(edge.RunFileHelper(os.Stdin, os.Stdout))
	}
	if len(os.Args) > 1 && os.Args[1] == edge.ToolExecCommand {
		if len(os.Args) < 5 || os.Args[2] != "--" {
			fmt.Fprintln(os.Stderr, "tool-exec: expected --, an absolute program path and an invocation name")
			os.Exit(126)
		}
		os.Exit(edge.RunToolExec(os.Args[3:]))
	}
	if len(os.Args) > 1 && os.Args[1] == edge.RestartHelperCommand {
		fs := flag.NewFlagSet(edge.RestartHelperCommand, flag.ContinueOnError)
		units := fs.String("action-units", "", "允许重启的服务单元，逗号分隔")
		if err := fs.Parse(os.Args[2:]); err != nil {
			os.Exit(exitUsage)
		}
		if fs.NArg() != 0 {
			fmt.Fprintln(os.Stderr, "restart-helper 只接受 --action-units <清单>")
			os.Exit(exitUsage)
		}
		scope, err := actioncatalog.ParseScope(true, *units, "", "")
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(exitUsage)
		}
		if err := syscall.SetNonblock(syscall.Stdin, true); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(exitFailure)
		}
		socket := os.NewFile(uintptr(syscall.Stdin), "socket")
		if err := socket.SetReadDeadline(time.Now().Add(edge.HelperRequestWait)); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(exitFailure)
		}
		os.Exit(edge.RunRestartHelper(socket, os.Stdout, scope))
	}
	// The change helper (change_helper.go), started as root by systemd per connection.
	if len(os.Args) > 1 && os.Args[1] == edge.ChangeHelperCommand {
		fs := flag.NewFlagSet(edge.ChangeHelperCommand, flag.ContinueOnError)
		units := fs.String("action-units", "", "允许重载的服务单元，逗号分隔")
		packages := fs.String("action-packages", "", "允许切换版本的系统包名，逗号分隔")
		packageDir := fs.String("action-package-dir", "", "预置安装包目录")
		configGrants := fs.String("action-config", "", "允许的配置文件与字段")
		backupDir := fs.String("action-backup-dir", "", "配置恢复点目录")
		backupMax := fs.Int("action-backup-max-mb", 512, "配置恢复点合计上限（MB）")
		if err := fs.Parse(os.Args[2:]); err != nil || fs.NArg() != 0 {
			os.Exit(exitUsage)
		}
		scope, err := actioncatalog.ParseScope(true, *units, "", "")
		if err == nil {
			err = actioncatalog.ParseChangeScope(&scope, *packages, *packageDir, *configGrants, *backupDir, *backupMax)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(exitUsage)
		}
		if err := syscall.SetNonblock(syscall.Stdin, true); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(exitFailure)
		}
		socket := os.NewFile(uintptr(syscall.Stdin), "socket")
		if err := socket.SetReadDeadline(time.Now().Add(edge.HelperRequestWait)); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(exitFailure)
		}
		os.Exit(edge.RunChangeHelper(socket, os.Stdout, scope))
	}
	// The restart hook a unit's ExecStartPost= / ExecStopPost= runs (install.sh --restart-hooks):
	// one line to standard output, nothing else.
	if len(os.Args) > 1 && os.Args[1] == edge.RestartHookCommand {
		os.Exit(edge.RunRestartHook(os.Args[2:], os.Getenv, os.Stdout))
	}
	// Run by the owner, as root, to register and test the components' connections.
	if len(os.Args) > 1 && os.Args[1] == edge.ConnectionsCommand {
		os.Exit(edge.RunConnections(os.Args[2:], envOr("PICUS_EDGE_SKILL_CONNECTIONS", "/etc/picus-edge/connections.yaml"), os.Stdin, os.Stdout, os.Stderr))
	}
	os.Exit(run(os.Args[1:]))
}

func envOr(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

// envInt is the integer in environment variable name, or fallback when it is unset; ok is false
// when it is set but not an integer.
func envInt(name string, fallback int64) (v int64, ok bool) {
	s := os.Getenv(name)
	if s == "" {
		return fallback, true
	}
	v, err := strconv.ParseInt(s, 10, 64)
	return v, err == nil
}

// maxMB bounds the size flags, so the byte counts cannot overflow.
const maxMB = 1 << 30

// skillToolFlags are the owner's switches for skill tools: on unless --no-skill-tools.
type skillToolFlags struct {
	off         *bool
	scripts     *bool
	connections *string
}

// addSkillToolFlags defines --no-skill-tools, --allow-skill-scripts and --skill-connections on fs.
func addSkillToolFlags(fs *flag.FlagSet) skillToolFlags {
	return skillToolFlags{
		off:         fs.Bool("no-skill-tools", os.Getenv("PICUS_EDGE_NO_SKILL_TOOLS") == "true", "关闭技能工具。默认开启，在主机上由 Edge 内置的原生客户端执行白名单内的只读命令模板和内置操作。组件只连本机连接文件中登记的地址，支持默认连接的组件未登记时按本机默认端口、不带口令连接（环境变量 PICUS_EDGE_NO_SKILL_TOOLS=true）"),
		scripts:     fs.Bool("allow-skill-scripts", os.Getenv("PICUS_EDGE_ALLOW_SKILL_SCRIPTS") == "true", "允许平台管理员启用的自定义 shell 脚本，不能与 --no-skill-tools 一起使用。哈希锁定的内置只读脚本默认放行。脚本以 nobody 身份限时、限输出运行。开启此选项后，平台失陷可用此身份执行任意脚本。默认关闭（环境变量 PICUS_EDGE_ALLOW_SKILL_SCRIPTS=true）"),
		connections: fs.String("skill-connections", envOr("PICUS_EDGE_SKILL_CONNECTIONS", "/etc/picus-edge/connections.yaml"), "组件连接配置文件，地址和凭据由本机提供，连接清单上报名称、组件和地址（环境变量 PICUS_EDGE_SKILL_CONNECTIONS）"),
	}
}

// config is the edge.SkillToolConfig the flags ask for; an error when --allow-skill-scripts comes with --no-skill-tools.
func (f skillToolFlags) config() (edge.SkillToolConfig, error) {
	if *f.scripts && *f.off {
		return edge.SkillToolConfig{}, errors.New("--allow-skill-scripts 不能与 --no-skill-tools 一起使用：脚本类工具建立在技能工具之上")
	}
	return edge.SkillToolConfig{Enabled: !*f.off, Scripts: *f.scripts, ConnectionsFile: *f.connections}, nil
}

// removedFlag reports a flag this build no longer has, with what replaces it; "" when args use none.
func removedFlag(args []string) string {
	for _, arg := range args {
		if arg == "--" {
			break
		}
		name, _, _ := strings.Cut(arg, "=")
		if name == "--allow-skill-tools" || name == "-allow-skill-tools" {
			return "--allow-skill-tools 已删除：技能工具已默认开启，如需关闭用 --no-skill-tools"
		}
	}
	return ""
}

func run(args []string) int {
	cmd := "run"
	if len(args) > 0 && args[0] != "" && args[0][0] != '-' {
		cmd, args = args[0], args[1:]
	}
	if message := removedFlag(args); message != "" {
		fmt.Fprintln(os.Stderr, message)
		return exitUsage
	}
	if cmd == "version" {
		fmt.Println(version)
		return 0
	}
	if cmd == "probe" {
		return runProbe(args)
	}
	if cmd != "run" && cmd != "enroll" && cmd != edge.CheckActionsCommand {
		fmt.Fprintf(os.Stderr, "未知命令：%s（可用：run、enroll、version、probe、connections）\n", cmd)
		return exitUsage
	}

	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	server := fs.String("server", os.Getenv("PICUS_EDGE_SERVER"), "平台地址，如 https://picus.example.com（环境变量 PICUS_EDGE_SERVER）")
	token := fs.String("token", os.Getenv("PICUS_EDGE_TOKEN"), "一次性注册令牌（环境变量 PICUS_EDGE_TOKEN）")
	stateDir := fs.String("state-dir", envOr("PICUS_EDGE_STATE_DIR", "/var/lib/picus-edge"), "保存凭据的目录（环境变量 PICUS_EDGE_STATE_DIR）")
	caFile := fs.String("ca-file", os.Getenv("PICUS_EDGE_CA_FILE"), "校验平台服务器 TLS 证书的私有 CA 文件（PEM），供内网/离线自签 CA 部署使用；为空时使用系统根证书（环境变量 PICUS_EDGE_CA_FILE）")
	insecure := fs.Bool("insecure", os.Getenv("PICUS_EDGE_INSECURE") == "true", "允许明文 http:// 平台地址，凭据会明文传输，仅限可信内网（环境变量 PICUS_EDGE_INSECURE=true）")
	allowActions := fs.Bool("allow-actions", os.Getenv("PICUS_EDGE_ALLOW_ACTIONS") == "true", "允许执行平台上经人审批的动作（只限内置目录里的动作，不接受任意命令）；默认不允许，只做只读采集（环境变量 PICUS_EDGE_ALLOW_ACTIONS=true）")
	units := fs.String("action-units", os.Getenv("PICUS_EDGE_ACTION_UNITS"), "允许重启的服务单元，逗号分隔，可在结尾用 * 通配；默认空（环境变量 PICUS_EDGE_ACTION_UNITS）")
	actionHelper := fs.String("action-helper", os.Getenv("PICUS_EDGE_ACTION_HELPER"), "重启服务辅助程序的套接字绝对路径；默认空（环境变量 PICUS_EDGE_ACTION_HELPER）")
	packages := fs.String("action-packages", os.Getenv("PICUS_EDGE_ACTION_PACKAGES"), "允许变更技能切换版本的系统包名，逗号分隔；需要 --action-package-dir 和变更辅助程序；默认空（环境变量 PICUS_EDGE_ACTION_PACKAGES）")
	packageDir := fs.String("action-package-dir", os.Getenv("PICUS_EDGE_ACTION_PACKAGE_DIR"), "预置安装包的目录，包版本切换只用这里、经摘要核对的文件，不访问任何仓库地址；默认空（环境变量 PICUS_EDGE_ACTION_PACKAGE_DIR）")
	configGrants := fs.String("action-config", os.Getenv("PICUS_EDGE_ACTION_CONFIG"), "允许变更技能备份、修改、恢复的配置文件及字段，格式 <格式>:<绝对路径>=<字段>|<字段>，逗号分隔；默认空（环境变量 PICUS_EDGE_ACTION_CONFIG）")
	backupDir := fs.String("action-backup-dir", os.Getenv("PICUS_EDGE_ACTION_BACKUP_DIR"), "配置恢复点的目录，到期由 Edge 按恢复点自己的到期时间清理；默认空（环境变量 PICUS_EDGE_ACTION_BACKUP_DIR）")
	backupMaxMB, ok3 := envInt("PICUS_EDGE_ACTION_BACKUP_MAX_MB", 512)
	backupMax := fs.Int64("action-backup-max-mb", backupMaxMB, "配置恢复点合计最多多少 MB（环境变量 PICUS_EDGE_ACTION_BACKUP_MAX_MB）")
	changeHelper := fs.String("change-helper", os.Getenv("PICUS_EDGE_CHANGE_HELPER"), "变更辅助程序的套接字绝对路径（以 root 执行包切换与配置读写，只认它自己单元里的授权）；默认空（环境变量 PICUS_EDGE_CHANGE_HELPER）")
	dirs := fs.String("action-clean-dirs", os.Getenv("PICUS_EDGE_ACTION_CLEAN_DIRS"), "允许清理的目录，逗号分隔；默认空（环境变量 PICUS_EDGE_ACTION_CLEAN_DIRS）")
	certs := fs.String("inspect-cert-targets", os.Getenv("PICUS_EDGE_INSPECT_CERT_TARGETS"), "允许检查证书的 host:port，逗号分隔；默认空（环境变量 PICUS_EDGE_INSPECT_CERT_TARGETS）")
	kubeAPI := fs.String("kube-api", os.Getenv("PICUS_EDGE_KUBE_API"), "代平台只读访问的 Kubernetes API 地址，如 https://10.0.0.1:6443（http:// 只限可信内网）；Edge 只把固定清单里的只读 GET 请求转发到这一个地址，转发前删掉 Pod 和工作负载里的环境变量；默认空，不转发（环境变量 PICUS_EDGE_KUBE_API）")
	kubeToken := fs.String("kube-token-file", envOr("PICUS_EDGE_KUBE_TOKEN_FILE", edge.DefaultKubeTokenFile), "访问 Kubernetes API 用的令牌文件，每次请求时读取，令牌只留在本机、不发给平台；对应账号建议只授予控制台「只读 RBAC 清单」里的权限；文件不存在则不带令牌（环境变量 PICUS_EDGE_KUBE_TOKEN_FILE）")
	kubeCA := fs.String("kube-ca-file", envOr("PICUS_EDGE_KUBE_CA_FILE", edge.DefaultKubeCAFile), "校验 Kubernetes API 证书的 CA 文件（PEM），只在本机使用；文件不存在则用系统根证书，证书校验从不关闭（环境变量 PICUS_EDGE_KUBE_CA_FILE）")
	allowTerminal := fs.Bool("allow-terminal", os.Getenv("PICUS_EDGE_ALLOW_TERMINAL") == "true", "允许平台上经人审批的交互终端：以 --terminal-user 指定的系统用户在这台机器上起 shell，可执行任意命令。审批由平台执行，Edge 无法核实：平台服务器一旦被攻破，就能在这台机器上以该用户开 shell。开启后 Edge 进程本身持有 CAP_SETUID、CAP_SETGID、CAP_KILL（起 shell 前交出，shell 不持有）。默认不允许（环境变量 PICUS_EDGE_ALLOW_TERMINAL=true）")
	terminalUser := fs.String("terminal-user", os.Getenv("PICUS_EDGE_TERMINAL_USER"), "终端里的 shell 以哪个系统用户运行，需要 --allow-terminal（环境变量 PICUS_EDGE_TERMINAL_USER）")
	terminalShell := fs.String("terminal-shell", os.Getenv("PICUS_EDGE_TERMINAL_SHELL"), "终端用的 shell，必须列在 /etc/shells 里；默认取该用户在 /etc/passwd 里的登录 shell（环境变量 PICUS_EDGE_TERMINAL_SHELL）")
	terminalRoot := fs.Bool("terminal-allow-root", os.Getenv("PICUS_EDGE_TERMINAL_ALLOW_ROOT") == "true", "允许审批人逐次授权以 root 打开终端（由安装脚本装的 root 会话助手起 root shell，Edge 本身仍以非 root 运行）；终端用户本身不能是 root。也允许 --terminal-user 属于等同 root 的组（gid 0、docker、lxd、incus-admin、disk、sudo、wheel、libvirt）。默认不允许（环境变量 PICUS_EDGE_TERMINAL_ALLOW_ROOT=true）")
	allowUpload := fs.Bool("terminal-allow-upload", os.Getenv("PICUS_EDGE_TERMINAL_ALLOW_UPLOAD") == "true", "允许在终端审批的时间窗内向这台机器上传文件，需要 --allow-terminal。文件以终端用户的身份写入，能写哪里由该用户的权限决定。开了终端不等于允许传文件：默认不允许（环境变量 PICUS_EDGE_TERMINAL_ALLOW_UPLOAD=true）")
	allowDownload := fs.Bool("terminal-allow-download", os.Getenv("PICUS_EDGE_TERMINAL_ALLOW_DOWNLOAD") == "true", "允许在终端审批的时间窗内从这台机器下载文件，需要 --allow-terminal。文件以终端用户的身份读取，能读哪些由该用户的权限决定。开了终端不等于允许传文件：默认不允许（环境变量 PICUS_EDGE_TERMINAL_ALLOW_DOWNLOAD=true）")
	collectContainers := fs.Bool("collect-containers", os.Getenv("PICUS_EDGE_COLLECT_CONTAINERS") == "true", "只读列出这台机器上的容器：名称、镜像、状态、启动时间、端口映射、所属 Pod；不启停容器，不读日志和环境变量。需要 Edge 能连容器运行时的本地套接字，而能连这个套接字的进程在多数运行时上等同于拥有该运行时的全部权限。默认不采集（环境变量 PICUS_EDGE_COLLECT_CONTAINERS=true）")
	skillFlags := addSkillToolFlags(fs)
	managedRulesDir := fs.String("managed-prometheus-rules-dir", os.Getenv("PICUS_EDGE_MANAGED_PROMETHEUS_RULES_DIR"), "Picus 专用的 Prometheus 规则子目录；平台经审批后可以覆盖其中的 picus-custom.yml，Edge 只写这一份规则文件。请把 <目录>/*.yml 加进 rule_files（环境变量 PICUS_EDGE_MANAGED_PROMETHEUS_RULES_DIR）")
	managedRulesReload := fs.String("managed-prometheus-reload", os.Getenv("PICUS_EDGE_MANAGED_PROMETHEUS_RELOAD"), "Prometheus 重载 URL，只允许本机回环地址；声明规则目录后默认用 http://127.0.0.1:9090/-/reload，Prometheus 需要开启 --web.enable-lifecycle（环境变量 PICUS_EDGE_MANAGED_PROMETHEUS_RELOAD）")
	managedAMFile := fs.String("managed-alertmanager-file", os.Getenv("PICUS_EDGE_MANAGED_ALERTMANAGER_FILE"), "接管本机的 Alertmanager 配置，平台经审批后可以整份覆盖，覆盖前保留 .picus-previous。请先在平台「通知策略」导入原文件；默认不接管（环境变量 PICUS_EDGE_MANAGED_ALERTMANAGER_FILE）")
	managedAMReload := fs.String("managed-alertmanager-reload", os.Getenv("PICUS_EDGE_MANAGED_ALERTMANAGER_RELOAD"), "Alertmanager 重载 URL，只允许本机回环地址；声明配置文件后默认用 http://127.0.0.1:9093/-/reload（环境变量 PICUS_EDGE_MANAGED_ALERTMANAGER_RELOAD）")
	containerSocket := fs.String("container-socket", os.Getenv("PICUS_EDGE_CONTAINER_SOCKET"), "容器运行时套接字的绝对路径，需要 --collect-containers；默认依次查找 Docker、Podman、containerd、k3s、CRI-O 的常见位置（环境变量 PICUS_EDGE_CONTAINER_SOCKET）")
	runAs := fs.String("run-as", "", "以 root 启动后立即切换到这个系统用户，只保留启动时被授予的能力（终端和技能工具都没开时，也交出 CAP_SETUID、CAP_SETGID）；供不支持 AmbientCapabilities 的 systemd（229 以前）使用，安装脚本会自动加上")
	maxFileDefault, ok1 := envInt("PICUS_EDGE_TERMINAL_MAX_FILE_MB", edgeproto.FileDefaultMaxFile>>20)
	maxWindowDefault, ok2 := envInt("PICUS_EDGE_TERMINAL_MAX_WINDOW_MB", edgeproto.FileDefaultMaxAll>>20)
	maxFileMB := fs.Int64("terminal-max-file-mb", maxFileDefault, "上传或下载的单个文件最大多少 MB（环境变量 PICUS_EDGE_TERMINAL_MAX_FILE_MB）")
	maxWindowMB := fs.Int64("terminal-max-window-mb", maxWindowDefault, "一个终端时间窗内上传和下载合计最多多少 MB（环境变量 PICUS_EDGE_TERMINAL_MAX_WINDOW_MB）")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	*token = strings.TrimSpace(*token)
	*caFile = strings.TrimSpace(*caFile)
	if err := validateCommonFlags(*caFile, ok1, ok2, ok3, *maxFileMB, *maxWindowMB, *backupMax, *collectContainers, *containerSocket, *changeHelper, *actionHelper); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitUsage
	}
	skillTools, err := skillFlags.config()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitUsage
	}
	var scope actioncatalog.Scope
	var kube *edge.KubeProxy
	var terminal edge.TerminalConfig
	if cmd == "run" {
		// First of all: nothing below may run as root.
		if *runAs != "" {
			if err := edge.RunAs(*runAs, *allowTerminal || skillTools.Enabled); err != nil {
				fmt.Fprintln(os.Stderr, err)
				return exitFailure
			}
		}
	}
	if cmd == "run" || cmd == edge.CheckActionsCommand {
		var err error
		scope, err = actioncatalog.ParseScope(*allowActions, *units, *dirs, *certs)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return exitUsage
		}
		if *packages != "" || *packageDir != "" || *configGrants != "" || *backupDir != "" {
			if err := actioncatalog.ParseChangeScope(&scope, *packages, *packageDir, *configGrants, *backupDir, int(*backupMax)); err != nil {
				fmt.Fprintln(os.Stderr, err)
				return exitUsage
			}
		}
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(log)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	containers := edge.ContainerConfig{Enabled: *collectContainers, Socket: *containerSocket}
	var managed edge.ManagedConfig
	if cmd == "run" {
		var err error
		if managed, err = edge.ResolveManaged(*managedRulesDir, *managedRulesReload, *managedAMFile, *managedAMReload); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return exitUsage
		}
		if kube, err = edge.NewKubeProxy(*kubeAPI, *kubeToken, *kubeCA); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return exitUsage
		}
		files := edge.TransferOptions{Upload: *allowUpload, Download: *allowDownload, MaxFileBytes: *maxFileMB << 20, MaxWindowBytes: *maxWindowMB << 20}
		if terminal, err = edge.ResolveTerminal(*allowTerminal, *terminalUser, *terminalShell, *terminalRoot, files); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return exitUsage
		}
		// Before anything is started: no child of the Edge may inherit its capabilities.
		if err := edge.ClearInheritableCaps(); err != nil {
			fmt.Fprintln(os.Stderr, "清除可继承的能力失败：", err)
			return exitFailure
		}
		if err := edge.SetNoNewPrivs(); err != nil {
			fmt.Fprintln(os.Stderr, "设置 no_new_privs 失败：", err)
			return exitFailure
		}
		h := edge.ProbeHost(ctx)
		missing := []string{}
		for _, name := range slices.Sorted(maps.Keys(h.Programs)) {
			if h.Programs[name] == "" {
				missing = append(missing, name)
			}
		}
		edge.UseHost(h)
		log.Info("host probed", "systemd_version", h.Init.Version, "cgroup_version", h.Cgroup.Version,
			"selinux", h.LSM.SELinux, "missing_programs", missing, "locale", h.Locale)
	}
	if cmd == edge.CheckActionsCommand {
		return edge.CheckActionUnits(ctx, scope, *actionHelper, os.Stdout)
	}
	var restartHelperCheckFailure string
	if cmd == "run" && *actionHelper != "" {
		var checks bytes.Buffer
		edge.CheckActionUnits(ctx, scope, *actionHelper, &checks)
		for _, line := range strings.Split(checks.String(), "\n") {
			if line != "" && !strings.HasPrefix(line, "ok ") {
				log.Warn("服务重启授权检查", "result", line)
				if restartHelperCheckFailure == "" && !strings.HasSuffix(line, "*: wildcard") {
					restartHelperCheckFailure = line
				}
			}
		}
	}

	var changeHelperCheckFailure string
	if cmd == "run" {
		changeHelperCheckFailure = edge.CheckChangeHelper(ctx, *changeHelper, scope)
		if changeHelperCheckFailure != "" {
			log.Warn("变更辅助程序检查失败", "reason", changeHelperCheckFailure)
		}
		// Persist the startup PTY check for the installer's output.
		if why, err := edge.RecordTerminalCheck(*stateDir, terminal); err != nil {
			log.Warn("保存终端自检结果失败", "error", err)
		} else if why != "" {
			log.Warn("终端不可用", "reason", why)
		}
	}

	cred, err := edge.LoadCredential(*stateDir)
	enrolled := err == nil
	if err != nil && !errors.Is(err, edge.ErrNoCredential) {
		log.Error("读取凭据失败", "error", err)
		return exitFailure
	}

	if cmd == "enroll" {
		if enrolled {
			log.Error("这台机器已经接入平台，无需再次注册；要重新接入，先删除凭据文件", "state_dir", *stateDir)
			return exitFailure
		}
		if *server == "" || *token == "" {
			fmt.Fprintln(os.Stderr, "用法：picus-edge enroll --server <平台地址> --token <一次性令牌> [--state-dir <目录>] [--ca-file <CA 文件>] [--insecure]")
			return exitUsage
		}
		if _, err := edge.NormalizeServer(*server, *insecure); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return exitUsage
		}
		if _, err := enroll(ctx, log, *server, *token, *stateDir, *insecure, *caFile); err != nil {
			log.Error("注册失败", "error", err)
			return exitFailure
		}
		return 0
	}

	if enrolled {
		if *server != "" {
			cred.Server = *server
		}
		if *insecure {
			cred.Insecure = true
		}
	} else {
		if *server == "" || *token == "" {
			fmt.Fprintln(os.Stderr, "这台机器还没有接入平台：请用 --server 和 --token 提供平台地址与一次性令牌（或先运行 picus-edge enroll）。")
			return exitUsage
		}
		if _, err := edge.NormalizeServer(*server, *insecure); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return exitUsage
		}
		if cred, err = enroll(ctx, log, *server, *token, *stateDir, *insecure, *caFile); err != nil {
			log.Error("注册失败", "error", err)
			return exitFailure
		}
	}

	if _, err := edge.NormalizeServer(cred.Server, cred.Insecure); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitUsage
	}

	agent := &edge.Agent{Server: cred.Server, Insecure: cred.Insecure, CAFile: *caFile, Credential: cred.Credential, Version: version, Log: log, Scope: scope, Kube: kube, Terminal: terminal,
		Containers: containers, RestartHelper: *actionHelper, RestartHelperCheckFailure: restartHelperCheckFailure,
		ChangeHelper: *changeHelper, ChangeHelperCheckFailure: changeHelperCheckFailure, StateDir: *stateDir,
		SkillTools: skillTools, Managed: managed}
	log.Info("picus-edge starting", "version", version, "server", cred.Server, "ca_file", *caFile, "device_id", cred.DeviceID, "scope", scope, "kube_api", kube.APIURL, "collect_containers", *collectContainers,
		"terminal", terminal.Enabled, "terminal_user", terminal.User, "terminal_shell", terminal.Shell, "terminal_privileged", terminal.Privileged(),
		"terminal_upload", terminal.AllowUpload, "terminal_download", terminal.AllowDownload,
		"terminal_max_file_bytes", terminal.MaxFileBytes, "terminal_max_window_bytes", terminal.MaxWindowBytes,
		"skill_tools", skillTools.Enabled, "skill_scripts", skillTools.Scripts,
		"managed_rules_dir", managed.RulesDir, "managed_alertmanager_file", managed.AMFile)
	err = agent.Run(ctx)
	code := exitCode(err)
	switch code {
	case exitRevoked:
		log.Error(err.Error())
	case exitFailure:
		log.Error("picus-edge stopped", "error", err)
	default:
		log.Info("picus-edge stopped")
	}
	return code
}

func runProbe(args []string) int {
	fs := flag.NewFlagSet("probe", flag.ContinueOnError)
	socket := fs.String("container-socket", os.Getenv("PICUS_EDGE_CONTAINER_SOCKET"), "容器运行时套接字的绝对路径（环境变量 PICUS_EDGE_CONTAINER_SOCKET）")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "用法：picus-edge probe [--container-socket <绝对路径>]")
		fmt.Fprintln(fs.Output(), "探测结果反映调用者身份及其权限。")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() != 0 || (*socket != "" && !filepath.IsAbs(*socket)) {
		fs.Usage()
		return exitUsage
	}
	if err := edge.ClearInheritableCaps(); err != nil {
		fmt.Fprintln(os.Stderr, "清除可继承的能力失败：", err)
		return exitFailure
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	h := edge.ProbeHost(ctx)
	if ctx.Err() != nil {
		return exitFailure
	}
	journal := h.RefreshJournal(ctx)
	h.RefreshContainer(ctx, edge.ContainerConfig{Enabled: true, Socket: *socket}, 3*time.Second)
	if ctx.Err() != nil {
		return exitFailure
	}
	container := h.Container()
	containerError := ""
	if container.Err != nil {
		containerError = container.Err.Error()
	}
	systemd, apparmor := 0, 0
	if h.Init.Systemd {
		systemd = 1
	}
	if h.LSM.AppArmor {
		apparmor = 1
	}
	fmt.Printf("systemd=%d\nsystemd_version=%d\ncgroup=%d\nselinux=%s\napparmor=%d\ncontainer_socket=%s\n",
		systemd, h.Init.Version, h.Cgroup.Version, h.LSM.SELinux, apparmor, container.Socket)
	fmt.Printf("journal=%s\njournal_reason=%s\ncontainer_api=%s\ncontainer_runtime=%s\ncontainer_error=%s\n",
		journal.Mode, journal.Reason, container.API, container.Runtime, containerError)
	fmt.Printf("locale=%s\n", h.Locale)
	for _, name := range slices.Sorted(maps.Keys(h.Programs)) {
		fmt.Printf("program.%s=%s\n", name, h.Programs[name])
	}
	return 0
}

func exitCode(err error) int {
	switch {
	case err == nil:
		return 0
	case errors.Is(err, edge.ErrRevoked):
		return exitRevoked
	default:
		return exitFailure
	}
}

// validateCommonFlags checks CLI flag ranges, paths and optional CA file before starting.
func validateCommonFlags(caFile string, ok1, ok2, ok3 bool, maxFileMB, maxWindowMB, backupMax int64, collectContainers bool, containerSocket, changeHelper, actionHelper string) error {
	if caFile != "" {
		if _, err := edge.PlatformHTTPClient(caFile); err != nil {
			return err
		}
	}
	if !ok1 || !ok2 {
		return errors.New("PICUS_EDGE_TERMINAL_MAX_FILE_MB 和 PICUS_EDGE_TERMINAL_MAX_WINDOW_MB 必须是整数")
	}
	if maxFileMB <= 0 || maxFileMB > maxMB || maxWindowMB <= 0 || maxWindowMB > maxMB {
		return fmt.Errorf("--terminal-max-file-mb 和 --terminal-max-window-mb 必须在 1 到 %d 之间", maxMB)
	}
	if containerSocket != "" && (!collectContainers || !filepath.IsAbs(containerSocket)) {
		return errors.New("--container-socket 必须是绝对路径，并且要同时给出 --collect-containers")
	}
	if !ok3 || backupMax < 0 || backupMax > 65536 {
		return errors.New("--action-backup-max-mb 必须是 0 到 65536 之间的整数，0 使用默认值 512")
	}
	if changeHelper != "" && !filepath.IsAbs(changeHelper) {
		return errors.New("--change-helper 必须是绝对路径")
	}
	if actionHelper != "" && !filepath.IsAbs(actionHelper) {
		return errors.New("--action-helper 必须是绝对路径")
	}
	return nil
}

// enroll collects facts, spends the token and stores the credential.
func enroll(ctx context.Context, log *slog.Logger, server, token, stateDir string, insecure bool, caFile string) (edge.Credential, error) {
	facts, err := edge.CollectFacts(ctx)
	if err != nil {
		return edge.Credential{}, err
	}
	cred, err := edge.EnrollWithCA(ctx, server, token, facts, insecure, caFile)
	if err != nil {
		return edge.Credential{}, err
	}
	if err := edge.SaveCredential(stateDir, cred); err != nil {
		return edge.Credential{}, err
	}
	log.Info("已注册到平台", "server", cred.Server, "device_id", cred.DeviceID)
	return cred, nil
}
