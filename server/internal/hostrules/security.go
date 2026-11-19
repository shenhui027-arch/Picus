package hostrules

import "picus/internal/edgeproto"

// Security rule IDs.
const (
	SSHEmptyPasswords     = "ssh_empty_passwords"
	SSHRootLogin          = "ssh_root_login"
	SSHPasswordAuth       = "ssh_password_auth"
	SSHAuthorizedKeys     = "ssh_authorized_keys"
	SSHBruteForce         = "ssh_bruteforce"
	SSHLoginAfterFailures = "ssh_login_after_failures"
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
}
