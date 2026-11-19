package hostrules

import (
	"path"
	"strings"
	"time"

	"picus/internal/edgeproto"
)

// Security rule IDs.
const (
	SSHEmptyPasswords     = "ssh_empty_passwords"
	SSHRootLogin          = "ssh_root_login"
	SSHPasswordAuth       = "ssh_password_auth"
	SSHAuthorizedKeys     = "ssh_authorized_keys"
	SSHBruteForce         = "ssh_bruteforce"
	SSHLoginAfterFailures = "ssh_login_after_failures"

	AccountUID0                 = "account_uid0"
	AccountEmptyPassword        = "account_empty_password"
	AccountLoginNew             = "account_login_new"
	AccountPasswordNeverExpires = "account_password_never_expires"
	SudoersRules                = "sudoers_rules"
	SudoersNOPASSWD             = "sudoers_nopasswd"
	SensitiveFilePermissions    = "sensitive_file_permissions"
	WorldWritableSystemFiles    = "world_writable_system_files"
	SUIDFilesNew                = "suid_files_new"
	ListenPortsNew              = "listen_ports_new"
	TelnetListening             = "telnet_listening"
	RiskyServiceExposed         = "risky_service_exposed"
	DockerAPIExposed            = "docker_api_exposed"
	OSEndOfLife                 = "os_end_of_life"
	CronEntriesNew              = "cron_entries_new"
	SystemdUnitsNew             = "systemd_units_new"
	RCLocalChanged              = "rc_local_changed"
	SELinuxDisabled             = "selinux_disabled"
	ASLRDisabled                = "aslr_disabled"
	NFSExportInsecure           = "nfs_export_insecure"
	FTPAnonymous                = "ftp_anonymous"
)

var securityRules = []Rule{
	{
		ID: SSHEmptyPasswords, Category: Security, Kind: Detect, Level: High, Source: SourceFile, CostMS: 20,
		Requires: []string{NeedsLinux, NeedsSSHD},
		Title:    "SSH 允许空口令登录",
		Fix:      "在 sshd_config 中设置 PermitEmptyPasswords no，然后重新加载 sshd。",
	},
	{
		// Report Medium only when both PermitRootLogin and PasswordAuthentication are yes.
		ID: SSHRootLogin, Category: Security, Kind: Detect, Level: Medium, Source: SourceFile, CostMS: 20,
		Requires: []string{NeedsLinux, NeedsSSHD},
		Title:    "SSH 允许 root 直接登录",
		Fix:      "在 sshd_config 中设置 PermitRootLogin no（或 prohibit-password 只允许密钥），改用普通账户登录后再提权。",
		Judge: func(_ string, item edgeproto.SecurityItem) (string, bool) {
			if item.Attrs["value"] == "yes" && item.Attrs["password_auth"] == "yes" {
				return Medium, true
			}
			return Low, true
		},
	},
	{
		ID: SSHPasswordAuth, Category: Security, Kind: Detect, Level: Low, Source: SourceFile, CostMS: 20,
		Requires: []string{NeedsLinux, NeedsSSHD},
		Title:    "SSH 开启口令认证",
		Fix:      "确认所有账户都已配置密钥后，在 sshd_config 中设置 PasswordAuthentication no 和 KbdInteractiveAuthentication no。",
	},
	{
		ID: SSHAuthorizedKeys, Category: Security, Kind: Inventory, Level: High, Source: SourceFile, CostMS: 200,
		Requires: []string{NeedsLinux},
		Title:    "SSH 授权公钥变化",
		Fix:      "核对这把公钥属于谁、何时为何加入；不认识的立即从 authorized_keys 删除并排查该账户的登录记录。",
		Judge: func(change string, _ edgeproto.SecurityItem) (string, bool) {
			if change == ChangeNew {
				return High, true
			}
			return Medium, true
		},
	},
	{
		ID: SSHBruteForce, Category: Security, Kind: Detect, Level: Medium, Source: SourceLog, CostMS: 800,
		Requires: []string{NeedsLinux, NeedsAuthLog},
		Title:    "SSH 暴力破解",
		Fix:      "在防火墙或 fail2ban 中封禁来源地址，限制 SSH 只对可信网段开放，并关闭口令认证。",
		Judge: func(_ string, item edgeproto.SecurityItem) (string, bool) {
			switch failed := Attr(item, "failed"); {
			case failed >= 100:
				return High, true
			case failed >= 20:
				return Medium, true
			}
			return "", false
		},
	},
	{
		// A login after a run of failures from the same address: the guess may have worked.
		ID: SSHLoginAfterFailures, Category: Security, Kind: Detect, Level: Critical, Source: SourceLog, CostMS: 800,
		Requires: []string{NeedsLinux, NeedsAuthLog},
		Title:    "多次失败后 SSH 登录成功",
		Fix:      "立即核实这次登录是否本人所为；不是的话修改该账户口令、检查新增公钥与计划任务，并从这台主机排查横向移动。",
		Judge: func(_ string, item edgeproto.SecurityItem) (string, bool) {
			if Attr(item, "failed_before") >= 10 {
				return Critical, true
			}
			return "", false
		},
	},
	{
		ID: AccountUID0, Category: Security, Kind: Detect, Level: Critical, Source: SourceFile, CostMS: 20,
		Requires: []string{NeedsLinux},
		Title:    "非 root 账户 UID 0",
		Fix:      "核实账户用途，将其 UID 改为唯一的非零值，或停用不再需要的账户。",
	},
	{
		ID: AccountEmptyPassword, Category: Security, Kind: Detect, Level: High, Source: SourceFile, CostMS: 20,
		Requires: []string{NeedsLinux},
		Title:    "可登录账户口令为空",
		Fix:      "为账户设置强口令，或锁定口令并改用受控的密钥认证。",
	},
	{
		ID: AccountLoginNew, Category: Security, Kind: Inventory, Level: Medium, Source: SourceFile, CostMS: 20,
		Requires: []string{NeedsLinux},
		Title:    "可登录账户变化",
		Fix:      "核对账户及其变更记录，停用未经授权的账户并检查最近登录。",
	},
	{
		ID: AccountPasswordNeverExpires, Category: Security, Kind: Detect, Level: Low, Source: SourceFile, CostMS: 20,
		Requires: []string{NeedsLinux},
		Off:      true,
		Title:    "账户口令永不过期",
		Fix:      "为仍使用口令登录的账户设置合适的最长有效期，或锁定口令后改用密钥。",
	},
	{
		ID: SudoersRules, Category: Security, Kind: Inventory, Level: High, Source: SourceFile, CostMS: 100,
		Requires: []string{NeedsLinux},
		Title:    "sudo 授权规则变化",
		Fix:      "用 visudo 核对授权变更，撤销未经批准的规则并校验配置语法。",
	},
	{
		ID: SudoersNOPASSWD, Category: Security, Kind: Detect, Level: Medium, Source: SourceFile, CostMS: 100,
		Requires: []string{NeedsLinux},
		Title:    "sudo 可免密执行任意命令",
		Fix:      "用 visudo 将免密权限限制到确有需要的命令，其他提权操作恢复口令校验。",
	},
	{
		ID: SensitiveFilePermissions, Category: Security, Kind: Detect, Level: High, Source: SourceFile, CostMS: 20,
		Requires: []string{NeedsLinux},
		Title:    "敏感文件权限过宽",
		Fix:      "按发行版默认设置恢复 root 属主和最小权限，确认口令文件不对其他用户开放。",
	},
	{
		ID: WorldWritableSystemFiles, Category: Security, Kind: Detect, Level: High, Source: SourceFile, CostMS: 1500,
		Requires: []string{NeedsLinux},
		Title:    "系统文件允许任意用户写入",
		Fix:      "核对软件包和文件来源，撤销不必要的其他用户写权限，并排查异常修改。",
	},
	{
		ID: SUIDFilesNew, Category: Security, Kind: Inventory, Level: High, Source: SourceFile, CostMS: 5000,
		Requires: []string{NeedsLinux},
		Title:    "SUID 或 SGID 文件变化",
		Fix:      "核对文件来源和提权用途，撤销不需要的 setuid 或 setgid 位，并排查临时目录中的异常文件。",
		Judge: func(change string, item edgeproto.SecurityItem) (string, bool) {
			if change == ChangeNew {
				if item.Attrs["temp"] == "true" {
					return Critical, true
				}
				return High, true
			}
			return Medium, true
		},
	},
	{
		ID: ListenPortsNew, Category: Security, Kind: Inventory, Level: Medium, Source: SourceNetwork, CostMS: 100,
		Requires: []string{NeedsLinux},
		Title:    "非回环 TCP 监听变化",
		Fix:      "核实监听进程及用途，关闭无关服务，或将监听限制到所需地址和网段。",
		Judge: func(change string, _ edgeproto.SecurityItem) (string, bool) {
			if change == ChangeNew {
				return Medium, true
			}
			return Low, true
		},
	},
	{
		ID: TelnetListening, Category: Security, Kind: Detect, Level: High, Source: SourceNetwork, CostMS: 100,
		Requires: []string{NeedsLinux},
		Title:    "Telnet 服务开启",
		Fix:      "关闭 Telnet 服务与相关监听，改用 SSH，并限制远程管理入口。",
	},
	{
		ID: RiskyServiceExposed, Category: Security, Kind: Detect, Level: Medium, Source: SourceNetwork, CostMS: 100,
		Requires: []string{NeedsLinux},
		Title:    "敏感服务端口对外监听",
		Fix:      "核实实际监听服务，通过绑定专用地址和设置防火墙规则将访问限制在可信网段。",
	},
	{
		ID: DockerAPIExposed, Category: Security, Kind: Detect, Level: Critical, Source: SourceNetwork, CostMS: 100,
		Requires: []string{NeedsLinux},
		Title:    "Docker 缺少 TLS 验证",
		Fix:      "移除不必要的 Docker TCP 监听。确需远程使用时启用双向 TLS，并限制来源地址。",
	},
	{
		ID: OSEndOfLife, Category: Security, Kind: Detect, Level: Medium, Source: SourceFacts, CostMS: 1,
		Requires: []string{NeedsLinux},
		Title:    "操作系统已停止维护",
		Fix:      "备份业务数据并安排升级，迁移到仍受支持且可持续获取安全更新的版本。",
		Facts:    osEndOfLife,
	},
	{
		ID: CronEntriesNew, Category: Security, Kind: Inventory, Level: High, Source: SourceFile, CostMS: 1000,
		Requires: []string{NeedsLinux},
		Title:    "计划任务变化",
		Fix:      "核对任务的所有者、执行命令和变更记录，移除未经授权的条目或脚本。",
		Judge: func(change string, _ edgeproto.SecurityItem) (string, bool) {
			if change == ChangeNew {
				return High, true
			}
			return Medium, true
		},
	},
	{
		ID: SystemdUnitsNew, Category: Security, Kind: Inventory, Level: Medium, Source: SourceFile, CostMS: 1000,
		Requires: []string{NeedsLinux},
		Title:    "本地启动单元变化",
		Fix:      "核对单元或脚本的来源与执行路径，停用未经授权的条目，再重新加载服务管理器配置。",
		Judge: func(change string, item edgeproto.SecurityItem) (string, bool) {
			if change == ChangeNew {
				cmd := strings.TrimLeft(strings.TrimSpace(item.Attrs["exec"]), "-@:+!|\"' 	")
				if fields := strings.Fields(cmd); len(fields) != 0 {
					exe := path.Clean(strings.TrimRight(fields[0], "\"'"))
					if strings.HasPrefix(exe, "/tmp/") || strings.HasPrefix(exe, "/var/tmp/") || strings.HasPrefix(exe, "/dev/shm/") {
						return High, true
					}
				}
			}
			return Medium, true
		},
	},
	{
		ID: RCLocalChanged, Category: Security, Kind: Inventory, Level: High, Source: SourceFile, CostMS: 20,
		Requires: []string{NeedsLinux},
		Title:    "rc.local 启动脚本变化",
		Fix:      "核对新增的启动命令和变更记录，移除未经授权的内容并检查关联程序。",
	},
	{
		ID: SELinuxDisabled, Category: Security, Kind: Detect, Level: Low, Source: SourceFile, CostMS: 20,
		Requires: []string{NeedsLinux},
		Off:      true,
		Title:    "SELinux 未启用强制模式",
		Fix:      "核实业务的 SELinux 策略，修复拒绝项后启用 enforcing，并验证重启后状态。",
	},
	{
		ID: ASLRDisabled, Category: Security, Kind: Detect, Level: Low, Source: SourceProc, CostMS: 20,
		Requires: []string{NeedsLinux},
		Title:    "ASLR 未完全开启",
		Fix:      "确认应用兼容后，将 kernel.randomize_va_space 设为 2，并写入持久化 sysctl 配置。",
	},
	{
		ID: NFSExportInsecure, Category: Security, Kind: Detect, Level: High, Source: SourceFile, CostMS: 100,
		Requires: []string{NeedsLinux},
		Title:    "NFS 导出限制过宽",
		Fix:      "限定允许访问的客户端，并对适用的导出恢复 root_squash，随后重新加载导出配置。",
	},
	{
		ID: FTPAnonymous, Category: Security, Kind: Detect, Level: Medium, Source: SourceFile, CostMS: 20,
		Requires: []string{NeedsLinux},
		Title:    "FTP 允许匿名访问",
		Fix:      "关闭匿名登录并重新加载 FTP 服务。必须公开分发时，单独限制目录和写入权限。",
	},
}

var osEndOfLifeDates = map[string]map[string]string{
	"centos": {"6": "2020-11-30", "7": "2024-06-30", "8": "2021-12-31"},
	"rhel":   {"6": "2020-11-30", "7": "2024-06-30"},
	"ubuntu": {"14.04": "2019-04-30", "16.04": "2021-04-30", "18.04": "2023-05-31", "20.04": "2025-05-31"},
	"debian": {"8": "2020-06-30", "9": "2022-06-30", "10": "2024-06-30", "11": "2026-08-31"},
}

func osEndOfLife(facts edgeproto.HostFacts, now time.Time) ([]edgeproto.SecurityItem, string) {
	if !strings.EqualFold(facts.OS, "linux") {
		return nil, edgeproto.SecurityNotApplicable
	}
	platform := strings.ToLower(facts.Platform)
	family := platform
	switch family {
	case "redhat", "oracle", "ol":
		family = "rhel"
	}
	version := facts.PlatformVersion
	today := now.UTC().Format(time.DateOnly)
	for prefix, eol := range osEndOfLifeDates[family] {
		if (version == prefix || strings.HasPrefix(version, prefix+".")) && today > eol {
			name := platform + " " + version
			return []edgeproto.SecurityItem{{
				Key: "os", Fingerprint: name, Summary: name + " (" + eol + ")",
				Attrs: map[string]string{"platform": platform, "version": version, "eol": eol},
			}}, edgeproto.SecurityOK
		}
	}
	return nil, edgeproto.SecurityOK
}
